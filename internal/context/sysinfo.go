package context

import (
	"cmp"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/alixanderthegreat/gordi/internal/shell"
)

// SystemInfo is the working directory, made absolute, and the local time.
func SystemInfo(workDir string) string {
	dir := workDir
	if abs, err := filepath.Abs(workDir); err == nil {
		dir = abs
	}
	return "cwd: " + dir + " | " + time.Now().Format("2006-01-02 15:04:05 MST")
}

// Platform is the OS, architecture and shell. It sits in the cached system prompt, so it holds
// nothing that changes during a run.
func Platform() string {
	name := os.Getenv("SHELL")
	if sh := shell.Current(); sh.PowerShell {
		name = sh.Name
	}
	return "OS: " + runtime.GOOS + "/" + runtime.GOARCH + " | shell: " + cmp.Or(name, "unknown")
}
