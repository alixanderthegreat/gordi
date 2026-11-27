package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ProjectDir is the project's own folder for Gordi, relative to the working directory.
const ProjectDir = ".gordi"

// ProjectSettingsPath is the project's settings file, relative to the working directory.
var ProjectSettingsPath = filepath.Join(ProjectDir, "settings.json")

// Settings are the project settings this program writes in .gordi/settings.json.
type Settings struct {
	Model          string   `json:"model,omitempty"`
	PermissionMode string   `json:"permissionMode,omitempty"`
	AllowedTools   []string `json:"allowedTools,omitempty"`
	BlockedTools   []string `json:"blockedTools,omitempty"`
	MaxTokens      int      `json:"maxTokens,omitempty"`
	Theme          string   `json:"theme,omitempty"`
}

// WriteProject sets the fields s has in .gordi/settings.json and leaves every other key,
// known or not, as it was. A missing or unparsable file starts empty.
func WriteProject(s *Settings) error {
	if err := os.MkdirAll(filepath.Dir(ProjectSettingsPath), 0o755); err != nil {
		return err
	}
	doc := map[string]json.RawMessage{}
	if data, err := os.ReadFile(ProjectSettingsPath); err == nil {
		if json.Unmarshal(data, &doc) != nil || doc == nil {
			doc = map[string]json.RawMessage{}
		}
	}

	// Only the fields s has are set; the values are plain strings, ints and string lists, so
	// marshalling them can't fail.
	put := func(key string, v any, has bool) {
		if has {
			doc[key], _ = json.Marshal(v)
		}
	}
	put("model", s.Model, s.Model != "")
	put("permissionMode", s.PermissionMode, s.PermissionMode != "")
	put("allowedTools", s.AllowedTools, s.AllowedTools != nil)
	put("blockedTools", s.BlockedTools, s.BlockedTools != nil)
	put("maxTokens", s.MaxTokens, s.MaxTokens != 0)
	put("theme", s.Theme, s.Theme != "")

	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ProjectSettingsPath, append(out, '\n'), 0o644)
}

// InitProject writes a fresh .gordi/settings.json. If one exists it changes nothing and
// returns an error for which os.IsExist is true.
func InitProject(model string) error {
	if _, err := os.Stat(ProjectSettingsPath); err == nil {
		return &os.PathError{Op: "init", Path: ProjectSettingsPath, Err: os.ErrExist}
	}
	if model == "" {
		model = DefaultModel
	}
	return WriteProject(&Settings{
		Model:          model,
		PermissionMode: "default",
		AllowedTools:   []string{},
		BlockedTools:   []string{},
	})
}
