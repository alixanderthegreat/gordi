package tui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/shell"
)

// TestMain keeps the TUI's saved choices (tui.json) out of the tests: a panel the user put
// away mustn't change what a test sees, and a test's toggle mustn't land in their config.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "tui-prefs")
	if err != nil {
		panic(err)
	}
	prefsPath = func() string { return filepath.Join(dir, "tui.json") }
	shell.Current = func() shell.Shell { return shell.Shell{Name: "bash", Program: "bash"} } // whose commands the tests give
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
