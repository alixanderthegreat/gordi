package acp

// The tests are the program on the other end: they write lines to Serve and read what it sends. The model is a
// script of replies.

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/permissions"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/shell"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func TestMain(m *testing.M) {
	shell.Current = func() shell.Shell { return shell.Shell{Name: "bash", Program: "bash"} }
	os.Exit(m.Run())
}

// model answers each request with the next reply, and keeps what it was sent. A nil reply hangs until cancelled.
type model struct {
	mu      sync.Mutex
	replies [][]api.StreamEvent
	asked   []api.CreateMessageRequest
}

func (m *model) StreamResponse(ctx context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	req.Messages = append([]api.Message(nil), req.Messages...)
	m.asked = append(m.asked, req)
	if len(m.replies) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	reply := m.replies[0]
	m.replies = m.replies[1:]
	ch := make(chan api.StreamEvent, len(reply)+1)
	for _, ev := range reply {
		ch <- ev
	}
	if reply == nil {
		go func() {
			<-ctx.Done()
			ch <- api.StreamEvent{Type: api.EventError, ErrorMessage: "cancelled"}
			close(ch)
		}()
		return ch, nil
	}
	close(ch)
	return ch, nil
}

func (m *model) lastSent() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, _ := json.Marshal(m.asked[len(m.asked)-1].Messages)
	return string(data)
}

func says(text string) []api.StreamEvent {
	return []api.StreamEvent{
		{Type: api.EventMessageStart, InputTokens: 100, CachedTokens: 90},
		{Type: api.EventContentBlockStart, Index: -1, ContentBlock: api.ContentBlockInfo{Type: "thinking"}},
		{Type: api.EventContentBlockDelta, Index: -1, Delta: api.Delta{Type: "thinking_delta", Text: "hmm"}},
		{Type: api.EventContentBlockStop, Index: -1},
		{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}},
		{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: text}},
		{Type: api.EventContentBlockStop},
		{Type: api.EventMessageDelta, StopReason: "end_turn", Usage: api.UsageDelta{OutputTokens: 7}},
	}
}

func calls(tool string, args map[string]any) []api.StreamEvent {
	raw, _ := json.Marshal(args)
	return []api.StreamEvent{
		{Type: api.EventMessageStart, InputTokens: 100},
		{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "tool_use", ID: "c1", Name: tool}},
		{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "input_json_delta", PartialJSON: string(raw)}},
		{Type: api.EventContentBlockStop},
		{Type: api.EventMessageDelta, StopReason: "tool_use", Usage: api.UsageDelta{OutputTokens: 7}},
	}
}

type obj = map[string]any

type client struct {
	t     *testing.T
	in    *io.PipeWriter
	lines chan obj
	done  chan error
	dir   string
	model *model
	seen  []obj // session updates read so far
}

// connect starts Serve with a model that gives replies, in a home and a project folder of the test's own.
func connect(t *testing.T, rules []permissions.Rule, replies ...[]api.StreamEvent) *client {
	t.Helper()
	home := t.TempDir()
	testenv.SetHome(t, home)
	dir := t.TempDir()
	t.Chdir(dir) // so the test's own folder comes back when Serve has moved
	c := &client{t: t, lines: make(chan obj, 1000), done: make(chan error, 1), dir: dir, model: &model{replies: replies}}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c.in = inW
	go func() {
		c.done <- Serve(context.Background(), inR, outW, Options{NewLoop: func() (*runtime.ConversationLoop, error) {
			cfg := &runtime.Config{Model: "local/m", ContextWindow: 1000000, MaxTokens: 100, SessionDir: filepath.Join(home, "sessions")}
			loop := runtime.NewConversationLoop(cfg, c.model)
			loop.PermManager = permissions.NewManager(permissions.ModeDefault, &permissions.Ruleset{Rules: rules})
			return loop, nil
		}})
		outW.Close()
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(nil, 1<<22)
		for sc.Scan() {
			var m obj
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil || m["jsonrpc"] != "2.0" {
				t.Errorf("not JSON-RPC: %s", sc.Text())
				continue
			}
			c.lines <- m
		}
		close(c.lines)
	}()
	t.Cleanup(func() { c.hangUp() })
	return c
}

func (c *client) hangUp() {
	c.in.Close()
	select {
	case err := <-c.done:
		if err != nil {
			c.t.Errorf("Serve: %v", err)
		}
		c.done <- nil
	case <-time.After(10 * time.Second):
		c.t.Error("Serve goes on after its input ended")
	}
}

func (c *client) send(v obj) {
	c.t.Helper()
	v["jsonrpc"] = "2.0"
	data, _ := json.Marshal(v)
	if _, err := c.in.Write(append(data, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

// next is the next message that isn't a session update; those go in seen.
func (c *client) next() obj {
	c.t.Helper()
	for {
		select {
		case m, open := <-c.lines:
			if !open {
				c.t.Fatal("it hung up")
			}
			if m["method"] == "session/update" {
				c.seen = append(c.seen, m["params"].(obj)["update"].(obj))
				continue
			}
			return m
		case <-time.After(10 * time.Second):
			c.t.Fatal("no answer in 10 s")
		}
	}
}

func (c *client) ask(method string, params obj) (result obj, failure string) {
	c.t.Helper()
	c.send(obj{"id": method, "method": method, "params": params})
	return c.answerTo(method)
}

func (c *client) answerTo(id string) (result obj, failure string) {
	c.t.Helper()
	m := c.next()
	if m["id"] != id {
		c.t.Fatalf("want the answer to %s, got %v", id, m)
	}
	if e, ok := m["error"].(obj); ok {
		return nil, e["message"].(string)
	}
	return m["result"].(obj), ""
}

// open says hello and starts a conversation in the project's folder.
func (c *client) open(capabilities obj) string {
	c.t.Helper()
	if _, bad := c.ask("initialize", obj{"protocolVersion": 2, "clientCapabilities": capabilities}); bad != "" {
		c.t.Fatal(bad)
	}
	got, bad := c.ask("session/new", obj{"cwd": c.dir, "mcpServers": []any{}})
	if bad != "" {
		c.t.Fatal(bad)
	}
	return got["sessionId"].(string)
}

func (c *client) prompt(id, text string) {
	c.t.Helper()
	c.send(obj{"id": "turn", "method": "session/prompt", "params": obj{"sessionId": id, "prompt": []any{obj{"type": "text", "text": text}}}})
}

// updates are the ones seen of a kind.
func (c *client) updates(kind string) []obj {
	var out []obj
	for _, u := range c.seen {
		if u["sessionUpdate"] == kind {
			out = append(out, u)
		}
	}
	return out
}

func (c *client) said(kind string) string {
	var b strings.Builder
	for _, u := range c.updates(kind) {
		b.WriteString(u["content"].(obj)["text"].(string))
	}
	return b.String()
}

func TestConversation(t *testing.T) {
	c := connect(t, nil, says("Hello."), says("Again."))
	hello, _ := c.ask("initialize", obj{"protocolVersion": 2})
	if hello["protocolVersion"] != 1.0 || hello["agentInfo"].(obj)["name"] != "gordi" {
		t.Errorf("initialize: %v", hello)
	}
	opened, _ := c.ask("session/new", obj{"cwd": c.dir})
	id := opened["sessionId"].(string)
	if o := opened["configOptions"].([]any)[0].(obj); o["currentValue"] != "local/m" || o["category"] != "model" {
		t.Errorf("model: %v", o)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "sessions")); err == nil {
		t.Error("a session nobody spoke in was saved")
	}

	c.prompt(id, "hi")
	got, bad := c.answerTo("turn")
	if bad != "" || got["stopReason"] != "end_turn" {
		t.Fatalf("answer: %v %s", got, bad)
	}
	if u := got["usage"].(obj); u["inputTokens"] != 100.0 || u["outputTokens"] != 7.0 || u["totalTokens"] != 107.0 || u["cachedReadTokens"] != 90.0 {
		t.Errorf("usage: %v", u)
	}
	if text, thought := c.said("agent_message_chunk"), c.said("agent_thought_chunk"); text != "Hello." || !strings.HasPrefix(thought, "hmm") {
		t.Errorf("said %q, thought %q", text, thought)
	}
	if u := c.updates("usage_update"); len(u) == 0 || u[0]["used"] != 100.0 || u[0]["size"] != 1000000.0 {
		t.Errorf("context: %v", u)
	}

	// The next message goes on from it.
	c.prompt(id, "and now?")
	c.answerTo("turn")
	if sent := c.model.lastSent(); !strings.Contains(sent, "Hello.") || !strings.Contains(sent, "and now?") {
		t.Errorf("the model was sent %s", sent)
	}
}

func TestResume(t *testing.T) {
	c := connect(t, nil, says("The word is plum."), says("Back."))
	id := c.open(nil)
	c.prompt(id, "hi")
	c.answerTo("turn")
	if _, bad := c.ask("session/close", obj{"sessionId": id}); bad != "" {
		t.Fatal(bad)
	}
	if _, bad := c.ask("session/resume", obj{"sessionId": id, "cwd": c.dir}); bad != "" {
		t.Fatal(bad)
	}
	c.prompt(id, "what was it?")
	c.answerTo("turn")
	if sent := c.model.lastSent(); !strings.Contains(sent, "plum") {
		t.Errorf("the resumed model was sent %s", sent)
	}

	// An ID is part of a file's name, so one with a path in it could open a file that isn't a session of Gordi's.
	os.WriteFile(filepath.Join(os.Getenv("HOME"), "x.json"), []byte(`{"id":"session-5"}`), 0o600)
	for _, id := range []string{"session-1", "../x", "", "session-1/../../x"} {
		if _, bad := c.ask("session/resume", obj{"sessionId": id, "cwd": c.dir}); bad == "" {
			t.Errorf("resumed %q", id)
		}
	}
}

// answerAsk checks that a question came and picks option.
func (c *client) answerAsk(option string) obj {
	c.t.Helper()
	m := c.next()
	if m["method"] != "session/request_permission" {
		c.t.Fatalf("want a question, got %v", m)
	}
	outcome := obj{"outcome": "selected", "optionId": option}
	if option == "" {
		outcome = obj{"outcome": "cancelled"}
	}
	c.send(obj{"id": m["id"], "result": obj{"outcome": outcome}})
	return m["params"].(obj)
}

func TestPermission(t *testing.T) {
	testenv.Needs(t, "bash")
	touch := calls("bash", obj{"command": "echo ran >> out.txt"})
	for _, tt := range []struct {
		option, reason, model string
		ran                   bool
	}{
		{"once", "end_turn", "", true},
		{"always", "end_turn", "", true},
		{"no", "end_turn", "The user declined this call", false},
		{"", "cancelled", "", false},
		{"nonsense", "cancelled", "", false},
	} {
		t.Run("answer "+tt.option, func(t *testing.T) {
			c := connect(t, nil, touch, says("ok"))
			id := c.open(nil)
			c.prompt(id, "go")
			asked := c.answerAsk(tt.option)
			call := asked["toolCall"].(obj)
			if call["title"] != "echo ran >> out.txt" || call["kind"] != "execute" || asked["sessionId"] != id {
				t.Errorf("asked %v", asked)
			}
			got, bad := c.answerTo("turn")
			if bad != "" || got["stopReason"] != tt.reason {
				t.Errorf("ended %v %s, want %s", got, bad, tt.reason)
			}
			if _, err := os.Stat(filepath.Join(c.dir, "out.txt")); (err == nil) != tt.ran {
				t.Errorf("ran: %v, want %v", err == nil, tt.ran)
			}
			if tt.model != "" && !strings.Contains(c.model.lastSent(), tt.model) {
				t.Errorf("the model was sent %s", c.model.lastSent())
			}
			// One call, asked about and then finished, under one ID.
			ups := c.updates("tool_call_update")
			last := ups[len(ups)-1]
			want := "failed"
			if tt.ran {
				want = "completed"
			}
			if n := len(c.updates("tool_call")); n != 1 || last["toolCallId"] != call["toolCallId"] || last["status"] != want {
				t.Errorf("%d calls, the last update %v", n, last)
			}
		})
	}
}

// What the client is told about a call is what it decides on, and it lets some kinds through by itself.
func TestCallsAreDescribedAsTheyAre(t *testing.T) {
	ask := []permissions.Rule{{Tool: "read_file", Pattern: "secret", Decision: permissions.DecisionAsk}}

	// A read a rule asks about isn't called a read: clients allow those without a word.
	c := connect(t, ask, calls("read_file", obj{"path": "secret.txt"}), says("ok"))
	c.prompt(c.open(nil), "go")
	if call := c.answerAsk("no")["toolCall"].(obj); call["kind"] != "other" {
		t.Errorf("a read that asks is of kind %v", call["kind"])
	}
	c.answerTo("turn")

	// "~" is the home folder, not one of that name in the project, where edits may be let through.
	c = connect(t, nil, calls("write_file", obj{"path": "~/x.txt", "content": "new"}), says("ok"))
	c.prompt(c.open(nil), "go")
	call := c.answerAsk("no")["toolCall"].(obj)
	want := filepath.Join(os.Getenv("HOME"), "x.txt")
	if where := call["locations"].([]any)[0].(obj)["path"]; where != want {
		t.Errorf("~/x.txt is said to be %v, want %s", where, want)
	}
	if diff := call["content"].([]any)[0].(obj); diff["path"] != want || diff["newText"] != "new" {
		t.Errorf("diff: %v", diff)
	}
	c.answerTo("turn")

	// A relative path is in the project, and the old text goes along.
	c = connect(t, nil, calls("write_file", obj{"path": "a/../b.txt", "content": "new"}), says("ok"))
	os.WriteFile(filepath.Join(c.dir, "b.txt"), []byte("old"), 0o644)
	c.prompt(c.open(nil), "go")
	call = c.answerAsk("no")["toolCall"].(obj)
	diff := call["content"].([]any)[0].(obj)
	if got, _ := diff["path"].(string); !filepath.IsAbs(got) || filepath.Base(got) != "b.txt" || diff["oldText"] != "old" || call["kind"] != "edit" {
		t.Errorf("call: %v", call)
	}
	c.answerTo("turn")
}

// A deny rule holds, and nobody is asked.
func TestDenyRule(t *testing.T) {
	c := connect(t, []permissions.Rule{{Tool: "bash", Pattern: "git push", Decision: permissions.DecisionDeny}},
		calls("bash", obj{"command": "git push"}), says("ok"))
	c.prompt(c.open(nil), "go")
	if got, bad := c.answerTo("turn"); bad != "" || got["stopReason"] != "end_turn" {
		t.Errorf("%v %s", got, bad)
	}
	if !strings.Contains(c.model.lastSent(), "Refused by a permission rule") {
		t.Errorf("the model was sent %s", c.model.lastSent())
	}
}

func TestCancel(t *testing.T) {
	// While the model writes, right behind the prompt.
	c := connect(t, nil, nil, says("still here"))
	id := c.open(nil)
	c.prompt(id, "go")
	c.send(obj{"method": "session/cancel", "params": obj{"sessionId": id}})
	if got, bad := c.answerTo("turn"); bad != "" || got["stopReason"] != "cancelled" {
		t.Errorf("%v %s", got, bad)
	}
	c.prompt(id, "go on")
	if got, _ := c.answerTo("turn"); got["stopReason"] != "end_turn" {
		t.Errorf("after a cancel: %v", got)
	}

	// While a question waits.
	c = connect(t, nil, calls("bash", obj{"command": "true"}))
	id = c.open(nil)
	c.prompt(id, "go")
	if m := c.next(); m["method"] != "session/request_permission" {
		t.Fatalf("got %v", m)
	}
	c.send(obj{"method": "session/cancel", "params": obj{"sessionId": id}})
	if got, bad := c.answerTo("turn"); bad != "" || got["stopReason"] != "cancelled" {
		t.Errorf("%v %s", got, bad)
	}

	// While a command runs, which stops.
	testenv.Needs(t, "bash")
	c = connect(t, nil, calls("bash", obj{"command": "sleep 60"}))
	id = c.open(nil)
	c.prompt(id, "go")
	c.answerAsk("once")
	began := time.Now()
	c.send(obj{"method": "session/cancel", "params": obj{"sessionId": id}})
	if got, bad := c.answerTo("turn"); bad != "" || got["stopReason"] != "cancelled" || time.Since(began) > 9*time.Second {
		t.Errorf("%v %s after %v", got, bad, time.Since(began))
	}
}

func TestAskUser(t *testing.T) {
	question := calls("ask_user", obj{"question": "Which one?"})

	c := connect(t, nil, question, says("ok"))
	c.prompt(c.open(obj{"elicitation": obj{"form": obj{}}}), "go")
	m := c.next()
	if m["method"] != "elicitation/create" || m["params"].(obj)["message"] != "Which one?" {
		t.Fatalf("got %v", m)
	}
	c.send(obj{"id": m["id"], "result": obj{"action": "accept", "content": obj{"answer": "the blue one"}}})
	c.answerTo("turn")
	if !strings.Contains(c.model.lastSent(), "the blue one") {
		t.Errorf("the model was sent %s", c.model.lastSent())
	}

	// A client that shows no questions isn't sent one.
	c = connect(t, nil, question, says("ok"))
	c.prompt(c.open(nil), "go")
	if _, bad := c.answerTo("turn"); bad != "" || !strings.Contains(c.model.lastSent(), "ask_user is not available") {
		t.Errorf("%s; the model was sent %s", bad, c.model.lastSent())
	}
}

func TestPlan(t *testing.T) {
	c := connect(t, nil, calls("todo_write", obj{"action": "write", "todos": []any{
		obj{"id": "1", "content": "look", "status": "done", "priority": "high"},
		obj{"id": "2", "content": "fix", "status": "in_progress", "priority": "low"},
	}}), says("ok"))
	c.prompt(c.open(nil), "go")
	m := c.next()
	if m["method"] == "session/request_permission" {
		c.send(obj{"id": m["id"], "result": obj{"outcome": obj{"outcome": "selected", "optionId": "once"}}})
		m = c.next()
	}
	if m["id"] != "turn" {
		t.Fatalf("got %v", m)
	}
	plans := c.updates("plan")
	if len(plans) != 1 {
		t.Fatalf("plans: %v", plans)
	}
	first := plans[0]["entries"].([]any)[0].(obj)
	if first["status"] != "completed" || first["content"] != "look" || first["priority"] != "high" {
		t.Errorf("entry: %v", first)
	}
}

func TestPlanMode(t *testing.T) {
	c := connect(t, nil, calls("bash", obj{"command": "echo ran > out.txt"}), says("ok"))
	id := c.open(nil)
	if _, bad := c.ask("session/set_mode", obj{"sessionId": id, "modeId": "plan"}); bad != "" {
		t.Fatal(bad)
	}
	c.prompt(id, "go")
	c.answerTo("turn")
	if _, err := os.Stat(filepath.Join(c.dir, "out.txt")); err == nil {
		t.Error("a command ran in plan mode")
	}
	if _, bad := c.ask("session/set_mode", obj{"sessionId": id, "modeId": "bypass"}); bad == "" {
		t.Error("a client can turn the questions off")
	}
}

func TestRefusals(t *testing.T) {
	c := connect(t, nil, nil)
	id := c.open(nil)
	for _, tt := range []struct {
		method string
		params obj
		want   string
	}{
		{"session/nonsense", obj{}, "isn't something gordi does"},
		{"session/new", obj{"cwd": "relative"}, "absolute"},
		{"session/new", obj{"cwd": t.TempDir()}, "start another"},
		{"session/prompt", obj{"sessionId": "session-9", "prompt": []any{obj{"type": "text", "text": "hi"}}}, "no session"},
		{"session/prompt", obj{"sessionId": id, "prompt": []any{}}, "empty"},
		{"session/prompt", obj{"sessionId": id, "prompt": []any{obj{"type": "image", "data": ""}}}, "not image"},
		{"session/set_config_option", obj{"sessionId": id, "configId": "model", "value": "other"}, "set in gordi's config"},
	} {
		if _, bad := c.ask(tt.method, tt.params); !strings.Contains(bad, tt.want) {
			t.Errorf("%s %v: %q, want %q", tt.method, tt.params, bad, tt.want)
		}
	}

	if _, err := c.in.Write([]byte("{broken\n")); err != nil {
		t.Fatal(err)
	}
	if m := c.next(); m["error"].(obj)["code"] != -32700.0 {
		t.Errorf("a broken line: %v", m)
	}

	// A second message while the first is being answered; then the client goes away, and it all ends.
	c.prompt(id, "go")
	c.send(obj{"id": "second", "method": "session/prompt", "params": obj{"sessionId": id, "prompt": []any{obj{"type": "text", "text": "hi"}}}})
	if _, bad := c.answerTo("second"); !strings.Contains(bad, "still on its last message") {
		t.Errorf("a second message: %q", bad)
	}
}

// A turn the model's server fails is an error the client can show.
func TestModelFails(t *testing.T) {
	c := connect(t, nil)
	c.prompt(c.open(nil), "go")
	if _, bad := c.answerTo("turn"); !strings.Contains(bad, "unexpected EOF") {
		t.Errorf("got %q", bad)
	}
}

func TestPromptText(t *testing.T) {
	got, err := promptText([]contentBlock{{Type: "text", Text: "see"}, {Type: "resource_link", URI: "file:///a/b%20c.png"}, {Type: "resource_link", URI: "https://x.org/a"}})
	if err != nil || got != "see\n\"/a/b c.png\"\nhttps://x.org/a" {
		t.Errorf("%q %v", got, err)
	}
}

func TestStdioServers(t *testing.T) {
	var offered []mcpServer
	json.Unmarshal([]byte(`[{"name":"a","command":"x","args":["y"],"env":[{"name":"K","value":"V"}]},{"type":"http","name":"b","url":"http://x"}]`), &offered)
	got := stdioServers(offered)
	if len(got) != 1 || got[0].Name != "a" || got[0].Transport != "stdio" || got[0].Args[0] != "y" || got[0].Env["K"] != "V" {
		t.Errorf("%+v", got)
	}
}
