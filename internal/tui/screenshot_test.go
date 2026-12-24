package tui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestScreenshotCommand(t *testing.T) {
	was := takeScreenshot
	defer func() { takeScreenshot = was }()
	picture := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(picture, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked := ""
	takeScreenshot = func(window string) tea.Msg {
		asked = window
		if window == "none" {
			return clipboardMsg{err: errors.New("no such window"), doing: "take the screenshot"}
		}
		return clipboardMsg{picture: picture}
	}
	run := func(line string) Model {
		m := readyModel(t)
		next, cmd := m.handleSlashCommand(line)
		if cmd == nil {
			t.Fatalf("%s did nothing", line)
		}
		next, _ = next.(Model).Update(cmd())
		return next.(Model)
	}
	if m := run("/screenshot March invoices"); asked != "March invoices" || !strings.Contains(m.input(), picture) {
		t.Errorf("asked for %q, box %q", asked, m.input())
	}
	if run("/screenshot"); asked != "" {
		t.Errorf("no window: asked for %q", asked)
	}
	if m := run("/screenshot none"); !strings.Contains(plain(m.viewBuf), "Couldn't take the screenshot: no such window") {
		t.Errorf("an error shows as:\n%s", plain(m.viewBuf))
	}
}

func TestScreenshotCallSaysWhatItTakes(t *testing.T) {
	if got := plain(toolStart("screenshot", nil, "")); !strings.Contains(got, "screenshot: the whole screen") {
		t.Errorf("%q", got)
	}
	if got := plain(toolStart("screenshot", nil, "firefox")); !strings.Contains(got, "screenshot: firefox") {
		t.Errorf("%q", got)
	}
}
