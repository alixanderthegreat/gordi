package config

// Tests for the project settings.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func inDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(wd) }) //nolint:errcheck
	return dir
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return m
}

func TestWriteProject(t *testing.T) {
	dir := inDir(t)
	p := filepath.Join(dir, ".gordi", "settings.json")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(`{"rules":[{"tool":"bash"}],"mcpServers":{"a":1},"model":"old","theme":"dark"}`), 0o644)

	if err := WriteProject(&Settings{Model: "new", MaxTokens: 99, AllowedTools: []string{}}); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, p)
	if m["model"] != "new" || m["theme"] != "dark" || m["maxTokens"] != float64(99) || m["rules"] == nil || m["mcpServers"] == nil {
		t.Errorf("merged %v", m)
	}
	if v, ok := m["allowedTools"].([]any); !ok || len(v) != 0 {
		t.Errorf("an empty, non-nil list is written: %v", m["allowedTools"])
	}
	if _, ok := m["blockedTools"]; ok {
		t.Error("a nil list was written")
	}
	if b, _ := os.ReadFile(p); string(b[:4]) != "{\n  " {
		t.Errorf("two-space indent: %q", b[:6])
	}
	if fi, _ := os.Stat(p); !testenv.ModeIs(fi, 0o644) {
		t.Errorf("mode %v", fi.Mode().Perm())
	}

	os.WriteFile(p, []byte(`{broken`), 0o644)
	if err := WriteProject(&Settings{Theme: "light"}); err != nil {
		t.Fatal(err)
	}
	if m := readJSON(t, p); m["theme"] != "light" || len(m) != 1 {
		t.Errorf("unparsable file counts as empty: %v", m)
	}
}

func TestInitProject(t *testing.T) {
	dir := inDir(t)
	if err := InitProject(""); err != nil {
		t.Fatal(err)
	}
	m := readJSON(t, filepath.Join(dir, ".gordi", "settings.json"))
	if m["model"] != DefaultModel || m["permissionMode"] != "default" {
		t.Errorf("defaults %v", m)
	}
	for _, k := range []string{"allowedTools", "blockedTools"} {
		if v, ok := m[k].([]any); !ok || len(v) != 0 {
			t.Errorf("%s %v", k, m[k])
		}
	}
	if err := InitProject("m2"); !os.IsExist(err) {
		t.Errorf("second init: %v", err)
	}
	if m := readJSON(t, filepath.Join(dir, ".gordi", "settings.json")); m["model"] != DefaultModel {
		t.Error("second init changed the file")
	}

	b, _ := json.Marshal(Settings{})
	if string(b) != "{}" {
		t.Errorf("empty Settings marshals to %s", b)
	}
}
