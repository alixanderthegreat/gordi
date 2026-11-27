package tui

// Tests for the TUI theme, styles, logo and input history.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestThemes(t *testing.T) {
	dark := []lipgloss.Color{"205", "62", "82", "214", "196", "240", "238", "33", "82", "214", "240", "196", "33", "170", "252"}
	light := []lipgloss.Color{"125", "61", "28", "130", "160", "246", "250", "25", "28", "130", "246", "160", "25", "125", "236"}
	fields := func(th Theme) []lipgloss.Color {
		return []lipgloss.Color{th.Primary, th.Secondary, th.Success, th.Warning, th.Error, th.Muted, th.Subtle, th.UserLabel,
			th.AssistantLabel, th.ToolRunning, th.ToolDone, th.ToolFailed, th.InputPrompt, th.SelectedItem, th.UnselectedItem}
	}
	if fmt.Sprint(fields(DarkTheme)) != fmt.Sprint(dark) || fmt.Sprint(fields(LightTheme)) != fmt.Sprint(light) {
		t.Errorf("theme colors\n%v\n%v", fields(DarkTheme), fields(LightTheme))
	}
	defer SetTheme(DarkTheme)
	if ApplyTheme("light") != "light" || currentTheme != LightTheme {
		t.Error("light")
	}
	if fmt.Sprint(errorStyle.GetForeground()) != fmt.Sprint(lipgloss.Color("160")) || fmt.Sprint(headerStyle.GetForeground()) != fmt.Sprint(lipgloss.Color("125")) {
		t.Errorf("styles not rebuilt: %v %v", errorStyle.GetForeground(), headerStyle.GetForeground())
	}
	if ApplyTheme("dark") != "dark" || currentTheme != DarkTheme {
		t.Error("dark")
	}
	if got := ApplyTheme("auto"); got != "dark (detected)" && got != "light (detected)" {
		t.Errorf("auto: %q", got)
	}
}

func TestStyles(t *testing.T) {
	SetTheme(DarkTheme)
	for name, c := range map[string]struct {
		s            lipgloss.Style
		fg           string
		bold, italic bool
	}{
		"header": {headerStyle, "205", true, false}, "modelTag": {modelTagStyle, "240", false, false}, "userLabel": {userLabelStyle, "33", true, false},
		"assistantLabel": {assistantLabelStyle, "82", true, false}, "toolRunning": {toolRunningStyle, "214", false, true}, "toolDone": {toolDoneStyle, "240", false, false},
		"toolFailed": {toolFailedStyle, "196", true, false}, "thinkingHeader": {thinkingHeaderStyle, "240", true, false}, "thinking": {thinkingStyle, "240", false, true},
		"status": {statusStyle, "240", false, false}, "warn": {warnStyle, "214", false, false}, "error": {errorStyle, "196", false, false},
		"divider": {dividerStyle, "238", false, false}, "inputPrompt": {inputPromptStyle, "33", true, false}, "pickerHeader": {pickerHeaderStyle, "205", true, false},
		"selected": {selectedModelStyle, "170", true, false}, "unselected": {unselectedModelStyle, "252", false, false},
	} {
		if fmt.Sprint(c.s.GetForeground()) != fmt.Sprint(lipgloss.Color(c.fg)) || c.s.GetBold() != c.bold || c.s.GetItalic() != c.italic {
			t.Errorf("%s: fg %v bold %v italic %v", name, c.s.GetForeground(), c.s.GetBold(), c.s.GetItalic())
		}
	}
	if top, right, bottom, left := helpBoxStyle.GetPadding(); top != 1 || right != 2 || bottom != 1 || left != 2 || !helpBoxStyle.GetBorderTop() {
		t.Error("help box")
	}
	if top, right, _, _ := permBoxStyle.GetPadding(); top != 0 || right != 1 || fmt.Sprint(permBoxStyle.GetBorderTopForeground()) != fmt.Sprint(lipgloss.Color("62")) {
		t.Error("perm box")
	}
	if _, right, _, _ := pickerHeaderStyle.GetPadding(); right != 1 {
		t.Error("picker header padding")
	}
	if got := ansi.Strip(renderBlock(statusStyle, "a\nb")); !strings.HasSuffix(got, "\n\n") || !strings.HasPrefix(got, "a") {
		t.Errorf("renderBlock %q", got)
	}
}

func TestLogo(t *testing.T) {
	want := []string{"..BB............BB..", "..LL............LL..", ".BBBDBBBBBBBBBBDBBB.", ".BBBBBBBBBBBBBBBBBB.", ".BBBBDDBBBBBBDDBBBB.", ".BBBBDDBBBBBBDDBBBB.",
		".BBBBBBWWWWWWBBBBBB.", ".BBBBBBWWDDWWBBBBBB.", ".BBBBBBBBWWBBBBBBBB.", ".BBBBBBBBBBBBBBBBBB.", ".BBB..BBB..BBB..BBB."}
	if strings.Join(mascotGrid, "\n") != strings.Join(want, "\n") {
		t.Error("mascot grid")
	}
	if mascotColors['B'] != "39" || mascotColors['D'] != "24" || mascotColors['L'] != "117" || mascotColors['W'] != "255" || len(mascotColors) != 4 {
		t.Errorf("mascot colors %v", mascotColors)
	}
	got := ansi.Strip(RenderLogo("1.2"))
	if got != "\n  Gordi v1.2\n  A terminal coding assistant\n  "+strings.Repeat("─", 24)+"\n\n" {
		t.Errorf("logo %q", got)
	}
}

func TestHistory(t *testing.T) {
	h := newInputHistory()
	if h.Prev("typing") != "typing" || h.Navigating() || h.Next() != "" {
		t.Error("empty history")
	}
	for _, s := range []string{"one", "", "two", "two", "three"} {
		h.Push(s)
	}
	if got := []string{h.Prev("draft"), h.Prev(""), h.Prev(""), h.Prev("")}; strings.Join(got, ",") != "three,two,one,one" || !h.Navigating() {
		t.Errorf("prev %v", got)
	}
	if got := []string{h.Next(), h.Next(), h.Next()}; strings.Join(got, ",") != "two,three,draft" || h.Navigating() {
		t.Errorf("next %v", got)
	}
	h.Prev("x")
	h.Reset()
	if h.Navigating() || h.Next() != "" {
		t.Error("reset")
	}
	h.Prev("x")
	h.Push("four")
	if h.Navigating() {
		t.Error("push ends navigation")
	}
	for i := 0; i < 600; i++ {
		h.Push(fmt.Sprint(i))
	}
	if len(h.entries) != maxHistoryEntries || maxHistoryEntries != 500 || h.Prev("") != "599" {
		t.Errorf("cap: %d", len(h.entries))
	}

	dir := t.TempDir()
	if historyPath("") != "" || historyPath(filepath.Join(dir, "sessions")) != filepath.Join(dir, "input_history.jsonl") {
		t.Error("historyPath")
	}
	p := filepath.Join(dir, "deep", "input_history.jsonl")
	f := loadInputHistory(p)
	f.Push("multi\nline")
	f.Push("second")
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file %v", err)
	}
	if di, _ := os.Stat(filepath.Dir(p)); di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", di.Mode().Perm())
	}
	g := loadInputHistory(p)
	if g.Prev("") != "second" || g.Prev("") != "multi\nline" {
		t.Error("reload")
	}

	var lines []string
	for i := 0; i < 1100; i++ {
		b, _ := json.Marshal(fmt.Sprint("e", i))
		lines = append(lines, string(b))
	}
	lines = append(lines, `""`, "not json")
	os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	big := loadInputHistory(p)
	if len(big.entries) != 500 || big.entries[0] != "e600" || big.entries[499] != "e1099" {
		t.Errorf("load cap: %d %q", len(big.entries), big.entries[0])
	}
	raw, _ := os.ReadFile(p)
	if n := strings.Count(string(raw), "\n"); n != 500 {
		t.Errorf("rewritten file has %d lines", n)
	}
	if _, err := os.Stat(p + ".tmp"); err == nil {
		t.Error("tmp left")
	}
	if loadInputHistory(filepath.Join(dir, "missing")).Prev("x") != "x" {
		t.Error("missing file")
	}
}
