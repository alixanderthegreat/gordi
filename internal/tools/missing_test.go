package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMissing_namesTheBase: a relative path that isn't there names the working directory it was taken
// from and the nearest folder that exists, in every tool that reads a path, and glob no longer answers
// a missing folder with "No files found" (a small model then made the same call until the repeat guard
// stopped it).
func TestMissing_namesTheBase(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "dev", "play"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	wd, _ := os.Getwd()
	rel := "./dev/play/context/cmd/foreman/main.go"
	calls := map[string]func() (string, error){
		"read_file": func() (string, error) { return ExecuteReadFile(map[string]any{"path": rel}) },
		"file_edit": func() (string, error) {
			return ExecuteFileEdit(map[string]any{"file_path": rel, "old_string": "a", "new_string": "b"})
		},
		"grep": func() (string, error) {
			return ExecuteGrep(map[string]any{"pattern": "x", "path": "./dev/play/context"})
		},
		"glob": func() (string, error) {
			return ExecuteGlob(map[string]any{"pattern": "*", "path": "./dev/play/context/cmd/foreman"})
		},
	}
	for tool, call := range calls {
		out, err := call()
		if err == nil {
			t.Errorf("%s: no error for a missing path, got %q", tool, out)
			continue
		}
		msg := err.Error()
		for _, want := range []string{tool + ": ", "does not exist", "working directory, " + wd, "nearest folder that exists is " + filepath.Join(wd, "dev", "play")} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: %q lacks %q", tool, msg, want)
			}
		}
	}
}

// TestMissing_absolute: an absolute path has no working directory to name, only the nearest folder.
func TestMissing_absolute(t *testing.T) {
	dir := t.TempDir()
	_, err := ExecuteReadFile(map[string]any{"path": filepath.Join(dir, "no", "such.go")})
	if err == nil {
		t.Fatal("no error for a missing file")
	}
	if msg := err.Error(); strings.Contains(msg, "working directory") || !strings.Contains(msg, "nearest folder that exists is "+dir) {
		t.Errorf("absolute: %q", msg)
	}
}

// TestGlob_emptyFolderStillNoFiles: a folder that exists but matches nothing keeps its plain answer.
func TestGlob_emptyFolderStillNoFiles(t *testing.T) {
	out, err := ExecuteGlob(map[string]any{"pattern": "*.rs", "path": t.TempDir()})
	if err != nil || out != "No files found matching pattern: *.rs" {
		t.Errorf("empty folder: %q %v", out, err)
	}
}
