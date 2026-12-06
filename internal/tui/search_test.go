package tui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/recall"
	tea "github.com/charmbracelet/bubbletea"
)

func fakeLibrary(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch {
		case r.URL.Path == "/search" && body["in"] == "code":
			_ = json.NewEncoder(w).Encode([]recall.CodeHit{{BookID: "app/run.go", Line: 9, Name: "run", Text: "func run() retries twice"}})
		case r.URL.Path == "/search":
			_ = json.NewEncoder(w).Encode([]recall.ShelfHit{{BookID: "a-note", Text: "on retries", Kind: "note"}})
		default:
			_ = json.NewEncoder(w).Encode([]recall.SessionHit{})
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func pressKey(t *testing.T, m Model, k tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(k)
	return next.(Model), cmd
}

// TestSearchBox_sitsAboveTheChat: the search box is drawn above the chat box.
func TestSearchBox_sitsAboveTheChat(t *testing.T) {
	m := readyModel(t)
	v := plain(m.View())
	s, c := strings.Index(v, searchPrompt+searchPlaceholder), strings.Index(v, "> ")
	if s < 0 || c < 0 || s > c {
		t.Errorf("search at %d, chat at %d:\n%s", s, c, v)
	}
	if !m.avatarShown() && !strings.Contains(v, "Ctrl+F=search") {
		t.Error("the hint line doesn't name Ctrl+F")
	}
	m.state = stateHelp
	if !strings.Contains(plain(m.View()), "Ctrl+F") {
		t.Error("help doesn't name Ctrl+F")
	}
}

// TestSearchBox_ctrlFAndEsc: Ctrl+F moves the cursor to the search box and back; Esc goes back too;
// what's typed goes to the focused box.
func TestSearchBox_ctrlFAndEsc(t *testing.T) {
	m := readyModel(t)
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlF})
	if !m.searchFocus || !m.search.Focused() || m.textarea.Focused() {
		t.Fatal("Ctrl+F didn't move to the search box")
	}
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("retries")})
	if m.search.Value() != "retries" || m.textarea.Value() != "" {
		t.Errorf("typed into search %q, chat %q", m.search.Value(), m.textarea.Value())
	}
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.searchFocus || !m.textarea.Focused() || m.search.Value() != "retries" {
		t.Error("Esc should go back to the chat and keep the search's text")
	}
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlF})
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlF})
	if m.searchFocus || !m.textarea.Focused() {
		t.Error("Ctrl+F twice should come back to the chat")
	}
}

// TestSearchBox_enterShowsHitsThenTheChat: Enter searches; the hits show under the query, and the
// cursor goes back to the chat box for the question.
func TestSearchBox_enterShowsHitsThenTheChat(t *testing.T) {
	m := readyModel(t)
	m.loop.Searcher = recall.New(fakeLibrary(t), "")
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlF})
	m.search.SetValue("why does run retry")
	m, cmd := pressKey(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil || !m.searching || m.search.Value() != "" || !strings.Contains(plain(m.viewBuf), searchPrompt+"why does run retry") {
		t.Fatalf("Enter: searching %v, box %q, view %q", m.searching, m.search.Value(), plain(m.viewBuf))
	}
	done, ok := cmd().(searchDoneMsg)
	if !ok {
		t.Fatal("the search's command didn't finish with a searchDoneMsg")
	}
	next, _ := m.Update(done)
	m = next.(Model)
	view := plain(m.md.expand(m.viewBuf, 120))
	if m.searching || m.searchFocus || !m.textarea.Focused() {
		t.Error("after the search the cursor should be back in the chat")
	}
	for _, want := range []string{"app/run.go:9 run", "note a-note", "These go with your next message."} {
		if !strings.Contains(view, want) {
			t.Errorf("view lacks %q:\n%s", want, view)
		}
	}
}

// TestSearchBox_nothingFoundAndMidTurn: an empty result says so; Enter mid-turn leaves the query
// in the box.
func TestSearchBox_nothingFoundAndMidTurn(t *testing.T) {
	m := readyModel(t)
	next, _ := m.Update(searchDoneMsg{query: "x"})
	if !strings.Contains(plain(next.(Model).viewBuf), "Nothing found.") {
		t.Error("an empty search should say nothing was found")
	}
	m.state = stateBusy
	m, _ = pressKey(t, m, tea.KeyMsg{Type: tea.KeyCtrlF})
	m.search.SetValue("later")
	m, cmd := pressKey(t, m, tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil || m.searching || m.search.Value() != "later" {
		t.Errorf("mid-turn Enter: cmd %v, searching %v, box %q", cmd != nil, m.searching, m.search.Value())
	}
}
