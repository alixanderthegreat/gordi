package tui

// Tests for the TUI's login, picker, help, ask_user and permission keys,
// and waitForStream.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/alixanderthegreat/gordi/internal/runtime"
)

func key(k tea.KeyType) tea.KeyMsg { return tea.KeyMsg{Type: k} }
func runeKey(r string) tea.KeyMsg  { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(r)} }

func isQuit(c tea.Cmd) bool {
	if c == nil {
		return false
	}
	_, ok := c().(tea.QuitMsg)
	return ok
}

// runBatch runs a batch's commands, returning their messages; a command that blocks (waitForStream
// on an open channel) is run last and only when wait is true.
func batchMsgs(t *testing.T, c tea.Cmd, n int) []tea.Msg {
	t.Helper()
	if c == nil {
		return nil
	}
	b, ok := c().(tea.BatchMsg)
	if !ok || len(b) != n {
		t.Fatalf("want a batch of %d, got %T", n, c())
	}
	var out []tea.Msg
	for _, cmd := range b {
		out = append(out, cmd())
	}
	return out
}

func TestPicker(t *testing.T) {
	m := cmdModel(t)
	m.cfg.ProviderName = "anthropic"
	if ids(m.activeModels()) != "claude-fable-5-2,claude-opus-5-5,claude-sonnet-5-5,claude-haiku-5-5" {
		t.Errorf("anthropic %s", ids(m.activeModels()))
	}
	m.cfg.ProviderName = "openai"
	base := m.cfg.BaseURL
	m.cfg.BaseURL = "http://127.0.0.1:8080/v1"
	if ids(m.activeModels()) != m.cfg.Model || !strings.Contains(ansi.Strip(m.viewPicker()), "Models come from the server at http://127.0.0.1:8080/v1") {
		t.Errorf("custom server %s", ids(m.activeModels()))
	}
	m.cfg.BaseURL = ""
	if ids(m.activeModels()) != "gpt-4o,gpt-4o-mini,o1-mini" {
		t.Errorf("openai %s", ids(m.activeModels()))
	}
	m.cfg.BaseURL = base
	m.state, m.pickerCursor = statePicker, 0
	mm, _ := m.handlePickerKey(key(tea.KeyUp))
	m = mm.(Model)
	for i := 0; i < 5; i++ {
		mm, _ = m.handlePickerKey(key(tea.KeyDown))
		m = mm.(Model)
	}
	if m.pickerCursor != 2 {
		t.Errorf("cursor %d", m.pickerCursor)
	}
	view := ansi.Strip(m.viewPicker())
	if !strings.HasPrefix(view, " Select Model \n") || !strings.Contains(view, "  ↑/↓ navigate  Enter select  Esc cancel\n\n") ||
		!strings.Contains(view, "▶ o1-mini\n    ") || !strings.Contains(view, "\n  gpt-4o\n    ") {
		t.Errorf("view:\n%q", view)
	}
	mm, _ = m.handlePickerKey(key(tea.KeyEnter))
	m = mm.(Model)
	if m.cfg.Model != "o1-mini" || m.loop.Config.Model != "o1-mini" || m.state != stateInput || !strings.Contains(ansi.Strip(m.viewBuf), "Model changed to o1-mini") {
		t.Errorf("enter: %q", m.cfg.Model)
	}
	m.state = statePicker
	mm, _ = m.handlePickerKey(key(tea.KeyEsc))
	if mm.(Model).state != stateInput {
		t.Error("esc")
	}
	if _, c := m.handlePickerKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
}

func ids(ms []modelEntry) string {
	var s []string
	for _, x := range ms {
		s = append(s, x.id)
		if x.desc == "" {
			s = append(s, "NO-DESC")
		}
	}
	return strings.Join(s, ",")
}

func TestHelp(t *testing.T) {
	m := cmdModel(t)
	for _, k := range []tea.KeyMsg{key(tea.KeyEsc), key(tea.KeyEnter), runeKey("q")} {
		m.state = stateHelp
		mm, _ := m.handleHelpKey(k)
		if mm.(Model).state != stateInput {
			t.Errorf("%v doesn't close help", k)
		}
	}
	m.state = stateHelp
	if mm, _ := m.handleHelpKey(runeKey("x")); mm.(Model).state != stateHelp {
		t.Error("x closed help")
	}
	if _, c := m.handleHelpKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
	view := ansi.Strip(m.viewHelp())
	for _, w := range []string{"Gordi — Commands", "/login", "/model", "/voice", "/config", "/init", "/theme", "/status", "/card", "/mcp", "/cost",
		"/clear", "/compact", "/session", "/help", "/exit", "/quit", "Alt+Enter", "Ctrl+U", "PgUp", "Ctrl+O", "Ctrl+R", "Shift+Tab", "!", "Ctrl+C"} {
		if !strings.Contains(view, w) {
			t.Errorf("help lacks %q", w)
		}
	}
}

func TestLogin(t *testing.T) {
	m := cmdModel(t)
	if len(loginProviders) != 2 || loginProviders[0].id != "anthropic" || loginProviders[0].name != "Anthropic" || loginProviders[1].id != "openai" || loginProviders[1].name != "OpenAI" {
		t.Errorf("providers %+v", loginProviders)
	}
	m.state = stateLoginProvider
	mm, _ := m.handleLoginProviderKey(key(tea.KeyDown))
	m = mm.(Model)
	mm, _ = m.handleLoginProviderKey(key(tea.KeyDown))
	m = mm.(Model)
	if m.loginCursor != 1 {
		t.Errorf("cursor %d", m.loginCursor)
	}
	view := ansi.Strip(m.viewLoginProvider())
	if !strings.Contains(view, "Login — Choose Provider") || !strings.Contains(view, "▶ OpenAI") || !strings.Contains(view, "  Anthropic") {
		t.Errorf("provider view:\n%s", view)
	}
	mm, _ = m.handleLoginProviderKey(key(tea.KeyEnter))
	m = mm.(Model)
	if m.loginProvider != "openai" || m.state != stateLoginAPIKey || m.loginCursor != 0 || m.loginKeyInput.Placeholder != "Paste API key and press Enter..." ||
		m.loginKeyInput.CharLimit != 512 || !m.loginKeyInput.Focused() {
		t.Errorf("key input %+v", m.loginKeyInput)
	}
	if v := ansi.Strip(m.viewLoginAPIKey()); !strings.Contains(v, "Login — Openai API Key") || !strings.Contains(v, "Paste your API key below (input is masked):") || !strings.Contains(v, "Enter to confirm  •  Esc to cancel") {
		t.Errorf("key view:\n%s", v)
	}
	m.loginProvider = ""
	if v := ansi.Strip(m.viewLoginAPIKey()); !strings.Contains(v, "Login — Provider API Key") {
		t.Errorf("no provider: %s", v)
	}
	m.loginProvider = "openai"

	mm, _ = m.handleLoginAPIKeyKey(key(tea.KeyEnter))
	if mm.(Model).state != stateInput || !strings.Contains(ansi.Strip(mm.(Model).viewBuf), "API key cannot be empty.") {
		t.Error("empty key")
	}
	m.state = stateLoginAPIKey
	m.loginKeyInput.SetValue("  sk-test  ")
	mm, _ = m.handleLoginAPIKeyKey(key(tea.KeyEnter))
	m = mm.(Model)
	if m.cfg.ProviderName != "openai" || m.cfg.APIKey != "sk-test" || m.cfg.AuthMethod != "api_key" || m.cfg.Model != "gpt-4o" || m.loop.Config.Model != "gpt-4o" ||
		!strings.Contains(ansi.Strip(m.viewBuf), "Logged in to openai via api_key. Model set to gpt-4o. Ready!") {
		t.Errorf("login: %+v", m.cfg)
	}
	if b, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".local", "share", "gordi", "credentials.json")); !strings.Contains(string(b), "sk-test") {
		t.Error("key not stored")
	}
	mm, _ = m.handleLoginComplete(loginCompleteMsg{err: errors.New("nope")})
	if !strings.Contains(ansi.Strip(mm.(Model).viewBuf), "Login failed: nope") {
		t.Error("failure")
	}
	mm, _ = m.handleLoginComplete(loginCompleteMsg{provider: "anthropic", token: "k", method: "api_key"})
	if mm.(Model).cfg.Model != runtime.DefaultModel {
		t.Error("anthropic default model")
	}
	m.state = stateLoginAPIKey
	if mm, _ := m.handleLoginAPIKeyKey(key(tea.KeyEsc)); mm.(Model).state != stateInput {
		t.Error("esc")
	}
	if _, c := m.handleLoginAPIKeyKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
	if mm, _ := m.handleLoginProviderKey(key(tea.KeyEsc)); mm.(Model).state != stateInput {
		t.Error("provider esc")
	}
}

func TestAskUserKeys(t *testing.T) {
	m := cmdModel(t)
	for _, c := range []struct {
		k    tea.KeyMsg
		want string
	}{{key(tea.KeyEnter), "blue"}, {key(tea.KeyEsc), ""}} {
		reply := make(chan string, 1)
		stream := make(chan runtime.TurnEvent)
		close(stream)
		m.askUserReplyCh, m.askUserQuestion, m.streamChan, m.state = reply, "which?", stream, stateAskUser
		m.askUserInput.SetValue("  blue ")
		mm, cmd := m.handleAskUserKey(c.k)
		m2 := mm.(Model)
		if m2.state != stateBusy || m2.askUserReplyCh != nil || m2.askUserQuestion != "" {
			t.Errorf("%v: state", c.k)
		}
		msgs := batchMsgs(t, cmd, 2)
		if got := <-reply; got != c.want {
			t.Errorf("%v: answer %q", c.k, got)
		}
		if _, ok := msgs[1].(streamDoneMsg); !ok && msgs[0] != nil {
			t.Errorf("%v: msgs %v", c.k, msgs)
		}
	}
	if _, c := m.handleAskUserKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
	m.askUserQuestion = strings.Repeat("word ", 400)
	m.height = 20
	v := ansi.Strip(m.viewAskUser())
	if !strings.Contains(v, "Agent Question") || !strings.Contains(v, "… the whole question is in the chat above") || !strings.Contains(v, "Enter to answer  •  Esc to skip  •  Ctrl+C to quit") {
		t.Errorf("ask view:\n%s", v)
	}
}

func TestPermissionKeys(t *testing.T) {
	m := cmdModel(t)
	for _, c := range []struct {
		k    string
		want runtime.PermDecision
	}{{"y", runtime.PermDecisionAllowOnce}, {"N", runtime.PermDecisionDenyAndStop}, {"esc", runtime.PermDecisionDenyAndStop}} {
		reply := make(chan runtime.PermDecision, 1)
		stream := make(chan runtime.TurnEvent)
		close(stream)
		m.permReplyCh, m.permToolName, m.permToolInput, m.permArgs, m.permScroll, m.streamChan, m.state = reply, "bash", "ls", map[string]any{"command": "ls"}, 3, stream, statePermission
		k := runeKey(c.k)
		if c.k == "esc" {
			k = key(tea.KeyEsc)
		}
		mm, cmd := m.handlePermissionKey(k)
		m2 := mm.(Model)
		if m2.state != stateBusy || m2.permReplyCh != nil || m2.permToolName != "" || m2.permToolInput != "" || m2.permArgs != nil || m2.permScroll != 0 {
			t.Errorf("%s: fields not cleared", c.k)
		}
		batchMsgs(t, cmd, 2)
		if got := <-reply; got != c.want {
			t.Errorf("%s: %v", c.k, got)
		}
	}
	m.state = statePermission
	if mm, cmd := m.handlePermissionKey(runeKey("z")); cmd != nil || mm.(Model).state != statePermission {
		t.Error("z")
	}
	if _, c := m.handlePermissionKey(key(tea.KeyCtrlC)); !isQuit(c) {
		t.Error("ctrl+c")
	}
}

func TestWaitForStream(t *testing.T) {
	ch := make(chan runtime.TurnEvent, 20)
	reply := make(chan runtime.PermDecision)
	ask := make(chan string)
	ch <- runtime.TurnEvent{Type: runtime.TurnEventType(99)}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventTextDelta, Text: "hi\x1b[31m"}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventThinkingDelta, Text: "hm"}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventToolStart, ToolName: "bash", ToolInput: "ls", ToolArgs: map[string]any{"command": "ls"}}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventToolDraft, ToolName: "write_file", ToolInput: "a.go", DraftBytes: 2048}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventToolProgress, ToolName: "review", ToolInput: "step 2"}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventToolDone, ToolName: "bash", ToolResult: "out", ToolFailed: true}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventUsage, InputTokens: 1, OutputTokens: 2, CachedTokens: 3, Calls: 4, LastInputTokens: 5, LastCachedTokens: 6}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventError, Err: errors.New("x")}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventPermissionAsk, ToolName: "bash", ToolInput: "rm", PermReply: reply}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventAskUser, ToolInput: "which?", AskUserReply: ask}
	ch <- runtime.TurnEvent{Type: runtime.TurnEventDone}
	close(ch)
	next := func() tea.Msg { return waitForStream(ch)() }
	if m, ok := next().(streamDeltaMsg); !ok || m.text != printable("hi\x1b[31m") {
		t.Errorf("delta %#v", m)
	}
	if m, ok := next().(streamThinkingMsg); !ok || m.text != "hm" {
		t.Error("thinking")
	}
	if m, ok := next().(streamToolMsg); !ok || m.name != "bash" || m.input != "ls" || m.args["command"] != "ls" {
		t.Error("tool start")
	}
	if m, ok := next().(streamToolDraftMsg); !ok || m.key != "draft write_file" || m.text != draftLine("write_file", "a.go", 2048) {
		t.Errorf("draft %#v", m)
	}
	if m, ok := next().(streamToolDraftMsg); !ok || m.key != "progress review" || m.text != progressLine("review", "step 2") {
		t.Errorf("progress %#v", m)
	}
	if m, ok := next().(streamToolDoneMsg); !ok || m.name != "bash" || m.result != "out" || !m.failed {
		t.Error("tool done")
	}
	if m, ok := next().(streamUsageMsg); !ok || m.inputTokens != 1 || m.outputTokens != 2 || m.cachedTokens != 3 || m.calls != 4 || m.lastIn != 5 || m.lastCached != 6 {
		t.Error("usage")
	}
	if m, ok := next().(streamErrMsg); !ok || m.err.Error() != "x" {
		t.Error("error")
	}
	if m, ok := next().(streamPermAskMsg); !ok || m.name != "bash" || m.input != "rm" || m.reply != reply {
		t.Error("perm ask")
	}
	if m, ok := next().(streamAskUserMsg); !ok || m.question != "which?" || m.reply != ask {
		t.Error("ask user")
	}
	if _, ok := next().(streamDoneMsg); !ok {
		t.Error("done")
	}
	if _, ok := next().(streamDoneMsg); !ok {
		t.Error("closed")
	}
}

// TestHelpFitsTheScreen: the help panel is never taller or wider than the terminal; when its
// entries don't fit it scrolls, and every entry can be reached.
func TestHelpFitsTheScreen(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {100, 30}, {130, 40}, {200, 60}, {60, 15}} {
		m := cmdModel(t)
		mm, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		m = mm.(Model).openHelp()
		seen := ""
		for range 40 {
			view := ansi.Strip(m.viewHelp())
			lines := strings.Split(view, "\n")
			if len(lines) > size[1] {
				t.Errorf("%dx%d: help is %d rows", size[0], size[1], len(lines))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > size[0] {
					t.Errorf("%dx%d: a help row is %d wide", size[0], size[1], ansi.StringWidth(l))
					break
				}
			}
			seen += view
			mm, _ = m.handleHelpKey(key(tea.KeyPgDown))
			m = mm.(Model)
		}
		for _, w := range []string{"/login", "/mcp", "/session", "/exit", "Ctrl+C", "Shift+right-click"} {
			if !strings.Contains(seen, w) {
				t.Errorf("%dx%d: %q never shows, scrolling", size[0], size[1], w)
			}
		}
	}
}

// TestQuestionMarkOpensHelp: ? on an empty input opens help, and is an ordinary character in a
// message or mid-turn.
func TestQuestionMarkOpensHelp(t *testing.T) {
	m := readyModel(t)
	mm, _ := m.handleKey(runeKey("?"))
	if mm.(Model).state != stateHelp {
		t.Fatalf("? on an empty input: state %v", mm.(Model).state)
	}
	if mm, _ = mm.(Model).handleKey(runeKey("?")); mm.(Model).state != stateInput {
		t.Errorf("? didn't close help")
	}
	m.textarea.SetValue("why")
	mm, _ = m.handleKey(runeKey("?"))
	if mm.(Model).state != stateInput || mm.(Model).textarea.Value() != "why?" {
		t.Errorf("? in a message: state %v, input %q", mm.(Model).state, mm.(Model).textarea.Value())
	}
	m.textarea.SetValue("")
	m.state = stateBusy
	if mm, _ = m.handleKey(runeKey("?")); mm.(Model).state == stateHelp {
		t.Errorf("? mid-turn opened help")
	}
}
