// Package paths says where Gordi keeps its files, and how it names itself.
//
//   - ~/.config/gordi: settings (config.json, settings.json, tui.json), GORDI.md and skills.
//   - ~/.local/share/gordi: state - sessions, memory, saved API keys, suggestions, logs.
//
// Both are per user and outside any project, so nothing in them is committed by accident.
package paths

import (
	"os"
	"path/filepath"
)

// Name is the program's name, as its folders use it.
const Name = "gordi"

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// ConfigDir is ~/.config/gordi, or "" without a home folder.
func ConfigDir() string {
	h := home()
	if h == "" {
		return ""
	}
	return filepath.Join(h, ".config", Name)
}

// StateDir is ~/.local/share/gordi, or "" without a home folder.
func StateDir() string {
	h := home()
	if h == "" {
		return ""
	}
	return filepath.Join(h, ".local", "share", Name)
}

// Env reads the setting GORDI_<name>.
func Env(name string) string {
	return os.Getenv("GORDI_" + name)
}
