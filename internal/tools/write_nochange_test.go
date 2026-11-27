package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWriteFileSameContentIsNoChange: writing a file's exact content again writes nothing and says
// so plainly; "Successfully replaced" read as progress, and a model rewrote one file in a loop.
func TestWriteFileSameContentIsNoChange(t *testing.T) {
	p := filepath.Join(t.TempDir(), "reply.txt")
	if out, err := ExecuteWriteFile(map[string]any{"path": p, "content": "hello"}); err != nil || !strings.HasPrefix(out, "Successfully wrote") {
		t.Fatalf("first write: %q %v", out, err)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(p, old, old) //nolint:errcheck
	out, err := ExecuteWriteFile(map[string]any{"path": p, "content": "hello"})
	if err != nil || !strings.HasPrefix(out, WriteNoChangePrefix) || !strings.Contains(out, "you wrote it already") {
		t.Errorf("same content: %q %v", out, err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Error("an unchanged file was written")
	}
	if out, _ := ExecuteWriteFile(map[string]any{"path": p, "content": "hello!"}); !strings.HasPrefix(out, "Successfully replaced") {
		t.Errorf("changed content: %q", out)
	}
}
