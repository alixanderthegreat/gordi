package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/version"
)

// agent.go: what a client may ask for, and the conversations it has open.

// Options is what a caller gives Serve.
type Options struct {
	// NewLoop builds the loop for one conversation. The working directory is the conversation's by then.
	NewLoop func() (*runtime.ConversationLoop, error)
	// ClientMCP connects the MCP servers the client offers. Off, they're left alone: each tool's description is
	// in every prompt, and a client may bring dozens.
	ClientMCP bool
}

// session is one open conversation.
type session struct {
	id   string
	loop *runtime.ConversationLoop

	mu     sync.Mutex
	cancel context.CancelFunc // stops the turn under way; nil when there is none
	mcp    bool               // the MCP servers have been connected
}

type agent struct {
	opts Options
	conn *conn
	ctx  context.Context // ends when the client is gone

	asksForms bool   // the client can show a question
	dir       string // the folder every conversation here works in; "" until the first

	mu       sync.Mutex
	sessions map[string]*session
	turns    sync.WaitGroup
}

// Serve speaks ACP until in ends or ctx does, then stops what is running and closes the MCP servers. Each turn has
// been saved by the time it returns.
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	a := &agent{opts: opts, conn: newConn(out), ctx: ctx, sessions: map[string]*session{}}

	ended := make(chan error, 1)
	go func() { ended <- a.conn.read(in, a.handle) }()
	var err error
	select {
	case err = <-ended:
	case <-ctx.Done():
	}

	stop()
	a.turns.Wait()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, s := range a.sessions {
		s.close()
	}
	return err
}

// close disconnects the conversation's MCP servers, whose processes would outlive it.
func (s *session) close() {
	if s.loop.MCPRegistry == nil {
		return
	}
	for _, name := range s.loop.MCPRegistry.ServerNames() {
		s.loop.MCPRegistry.Disconnect(name) //nolint:errcheck // on the way out
	}
}

// handle answers one request. Only a prompt takes long, and it has a goroutine of its own.
func (a *agent) handle(m message) {
	if len(m.ID) == 0 {
		if m.Method == "session/cancel" {
			var p struct{ SessionID string }
			if json.Unmarshal(m.Params, &p) == nil {
				a.cancel(p.SessionID)
			}
		}
		return
	}
	if m.Method == "session/prompt" {
		if err := a.startPrompt(m); err != nil {
			a.conn.reply(m.ID, nil, err)
		}
		return
	}
	result, err := a.answer(m)
	a.conn.reply(m.ID, result, err)
}

func (a *agent) answer(m message) (any, error) {
	switch m.Method {
	case "initialize":
		return a.initialize(m.Params)
	case "authenticate":
		return struct{}{}, nil // nothing to sign in to: the endpoint and its key are in Gordi's config
	case "session/new", "session/resume":
		return a.open(m)
	case "session/close":
		return a.closeSession(m.Params)
	case "session/set_mode":
		return a.setMode(m.Params)
	case "session/set_config_option":
		return a.setOption(m.Params)
	}
	return nil, errorf(codeNoMethod, "%s isn't something gordi does", m.Method)
}

func decode(raw json.RawMessage, into any) error {
	if err := json.Unmarshal(raw, into); err != nil {
		return errorf(codeInvalidParams, "params: %v", err)
	}
	return nil
}

func (a *agent) initialize(raw json.RawMessage) (any, error) {
	var p struct {
		ClientCapabilities struct {
			Elicitation *struct {
				Form *struct{} `json:"form"`
			} `json:"elicitation"`
		} `json:"clientCapabilities"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	e := p.ClientCapabilities.Elicitation
	a.asksForms = e != nil && e.Form != nil
	return map[string]any{
		"protocolVersion": 1, // the one spoken here, whichever the client asked for
		"agentInfo":       map[string]any{"name": "gordi", "title": "Gordi", "version": version.String()},
		"agentCapabilities": map[string]any{
			"loadSession":         false,
			"promptCapabilities":  map[string]any{"image": false, "audio": false, "embeddedContext": false},
			"mcpCapabilities":     map[string]any{"http": false, "sse": false},
			"sessionCapabilities": map[string]any{"resume": struct{}{}, "close": struct{}{}},
		},
		"authMethods": []any{},
	}, nil
}

// sessionIDs is the form of Gordi's own IDs. A session is a file named by its ID, so one from a client that
// isn't in this form could name a file somewhere else.
var sessionIDs = regexp.MustCompile(`^session-[0-9]+$`)

// open starts a conversation, or takes up a saved one.
func (a *agent) open(m message) (any, error) {
	var p struct {
		SessionID  string      `json:"sessionId"`
		Cwd        string      `json:"cwd"`
		MCPServers []mcpServer `json:"mcpServers"`
	}
	if err := decode(m.Params, &p); err != nil {
		return nil, err
	}
	resume := m.Method == "session/resume"
	if resume && !sessionIDs.MatchString(p.SessionID) {
		return nil, errorf(codeInvalidParams, "no session named %q", p.SessionID)
	}
	if resume && a.find(p.SessionID) != nil {
		return a.state(a.find(p.SessionID), false), nil
	}
	if err := a.enter(p.Cwd); err != nil {
		return nil, err
	}
	loop, err := a.opts.NewLoop()
	if err != nil {
		return nil, err
	}
	if resume {
		if err := loop.LoadNamedSession(p.SessionID); err != nil {
			return nil, errorf(codeInvalidParams, "%v", err)
		}
	}
	if a.opts.ClientMCP {
		loop.Config.MCPServers = append(loop.Config.MCPServers, stdioServers(p.MCPServers)...)
	}
	s := &session{id: loop.Session.ID, loop: loop}
	a.mu.Lock()
	a.sessions[s.id] = s
	a.mu.Unlock()
	return a.state(s, !resume), nil
}

// enter makes dir the working directory. The tools, the rules and the project's instructions all go by the
// process's own, so one process works in one folder, and a second folder needs a gordi of its own.
func (a *agent) enter(dir string) error {
	if !filepath.IsAbs(dir) {
		return errorf(codeInvalidParams, "cwd must be an absolute path, not %q", dir)
	}
	dir = filepath.Clean(dir)
	if a.dir != "" && a.dir != dir {
		return errorf(codeInvalidParams, "this gordi works in %s: start another for %s", a.dir, dir)
	}
	if err := os.Chdir(dir); err != nil {
		return errorf(codeInvalidParams, "cwd: %v", err)
	}
	a.dir = dir
	return nil
}

func (a *agent) find(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

// The modes a client can pick. The rest of Gordi's are the client's own business here: every call that needs a
// yes is put to it, and it says yes by itself when it is set to.
var modes = map[string]permissions.PermissionMode{"default": permissions.ModeDefault, "plan": permissions.ModePlan}

// state is what a client is told of a conversation it opened: its ID when that is news, the mode and the model.
func (a *agent) state(s *session, named bool) map[string]any {
	current := "default"
	if s.loop.PermManager != nil && s.loop.PermManager.Mode == permissions.ModePlan {
		current = "plan"
	}
	out := map[string]any{
		"modes": map[string]any{"currentModeId": current, "availableModes": []any{
			map[string]any{"id": "default", "name": "Default"},
			map[string]any{"id": "plan", "name": "Plan", "description": "No tool runs"},
		}},
		"configOptions": configOptions(s),
	}
	if named {
		out["sessionId"] = s.id
	}
	return out
}

// configOptions names the model. There is one to choose: the context window in the config is that model's.
func configOptions(s *session) []any {
	model := s.loop.Config.Model
	return []any{map[string]any{
		"id": "model", "name": "Model", "category": "model", "type": "select", "currentValue": model,
		"options": []any{map[string]any{"value": model, "name": model}},
	}}
}

func (a *agent) setOption(raw json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     any    `json:"value"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	s := a.find(p.SessionID)
	if s == nil {
		return nil, errorf(codeInvalidParams, "no session named %q", p.SessionID)
	}
	if p.ConfigID != "model" || p.Value != s.loop.Config.Model {
		return nil, errorf(codeInvalidParams, "%s can't be %v: the model is set in gordi's config", p.ConfigID, p.Value)
	}
	return map[string]any{"configOptions": configOptions(s)}, nil
}

func (a *agent) setMode(raw json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
		ModeID    string `json:"modeId"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	s := a.find(p.SessionID)
	mode, known := modes[p.ModeID]
	if s == nil || !known {
		return nil, errorf(codeInvalidParams, "no mode %q for session %q", p.ModeID, p.SessionID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil { // the turn reads the mode as it goes
		return nil, errorf(codeInvalidRequest, "the mode can change once this turn ends")
	}
	if s.loop.PermManager != nil {
		s.loop.PermManager.Mode = mode
	}
	return struct{}{}, nil
}

func (a *agent) cancel(id string) {
	s := a.find(id)
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
}

// closeSession forgets a conversation, which stays saved. A turn under way is stopped, and its MCP servers are
// closed once it has ended.
func (a *agent) closeSession(raw json.RawMessage) (any, error) {
	var p struct {
		SessionID string `json:"sessionId"`
	}
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	a.mu.Lock()
	s := a.sessions[p.SessionID]
	delete(a.sessions, p.SessionID)
	a.mu.Unlock()
	if s == nil {
		return struct{}{}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	} else {
		s.close()
	}
	return struct{}{}, nil
}

// mcpServer is an MCP server as a client describes it. One with no type is started as a command.
type mcpServer struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
}

func stdioServers(offered []mcpServer) []runtime.MCPServerConfig {
	var out []runtime.MCPServerConfig
	for _, s := range offered {
		if s.Command == "" || s.Type != "" && s.Type != "stdio" {
			continue
		}
		env := map[string]string{}
		for _, e := range s.Env {
			env[e.Name] = e.Value
		}
		out = append(out, runtime.MCPServerConfig{Name: s.Name, Transport: "stdio", Command: s.Command, Args: s.Args, Env: env})
	}
	return out
}

// contentBlock is a piece of a client's message.
type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// promptText is a client's message as one text. A linked file goes in as its path, which is how Gordi is given
// files and pictures anywhere else.
func promptText(blocks []contentBlock) (string, error) {
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "resource_link":
			where := b.URI
			if u, err := url.Parse(b.URI); err == nil && u.Scheme == "file" {
				where = u.Path
				if strings.ContainsAny(where, " \t") {
					where = fmt.Sprintf("%q", where)
				}
			}
			parts = append(parts, where)
		default:
			return "", errorf(codeInvalidParams, "gordi takes text and links to files, not %s", b.Type)
		}
	}
	text := strings.Join(parts, "\n")
	if strings.TrimSpace(text) == "" {
		return "", errorf(codeInvalidParams, "the message is empty")
	}
	return text, nil
}

// startPrompt begins a turn. It is marked as under way before the next message is read, so a cancel that comes
// right behind the prompt finds it.
func (a *agent) startPrompt(m message) error {
	var p struct {
		SessionID string         `json:"sessionId"`
		Prompt    []contentBlock `json:"prompt"`
	}
	if err := decode(m.Params, &p); err != nil {
		return err
	}
	s := a.find(p.SessionID)
	if s == nil {
		return errorf(codeInvalidParams, "no session named %q", p.SessionID)
	}
	text, err := promptText(p.Prompt)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return errorf(codeInvalidRequest, "this session is still on its last message")
	}
	ctx, cancel := context.WithCancel(a.ctx)
	s.cancel = cancel
	a.turns.Add(1)
	go func() {
		defer a.turns.Done()
		defer cancel()
		result, err := a.runTurn(ctx, s, text)
		s.mu.Lock()
		s.cancel = nil
		if a.find(s.id) != s { // closed while it ran
			s.close()
		}
		s.mu.Unlock()
		a.conn.reply(m.ID, result, err)
	}()
	return nil
}
