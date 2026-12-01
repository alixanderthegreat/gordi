package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestExecuteReadFileLargeFileComesBackAsItsStart: without offset/limit, a file over
// maxReadBytes comes back as its first whole lines within the bound, with where to read on,
// rather than whole (greatproject #1316) or not at all.
func TestExecuteReadFileLargeFileComesBackAsItsStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.txt")
	var sb strings.Builder
	for i := 1; sb.Len() <= 3*maxReadBytes; i++ {
		fmt.Fprintf(&sb, "line %05d %s\n", i, strings.Repeat("x", 90))
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	out, err := ExecuteReadFile(map[string]any{"path": path})
	if err != nil {
		t.Fatalf("a large file should come back as its start, got: %v", err)
	}
	body, note, ok := strings.Cut(out, "\n... [read_file: ")
	if !ok || len(body) > maxReadBytes || !strings.HasPrefix(body, "line 00001 ") {
		t.Fatalf("want the first lines within %d bytes and a note, got %d bytes, note %v", maxReadBytes, len(body), ok)
	}
	last := body[strings.LastIndex(body, "\n")+1:]
	n := strings.Count(body, "\n") + 1
	if last != fmt.Sprintf("line %05d %s", n, strings.Repeat("x", 90)) || !strings.Contains(note, fmt.Sprintf("offset=%d", n+1)) {
		t.Fatalf("want whole lines and offset=%d to read on, got last %q, note %q", n+1, last, note)
	}
}

// TestExecuteReadFileLongLineIsCut: one line over the whole bound (minified code, a JSON dump)
// comes back cut on a rune boundary, and says so, even in a one-line range.
func TestExecuteReadFileLongLineIsCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "min.js")
	if err := os.WriteFile(path, []byte(strings.Repeat("é", maxReadBytes)+"\nnext\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	out, err := ExecuteReadFile(map[string]any{"path": path, "offset": float64(1), "limit": float64(1)})
	body, note, ok := strings.Cut(out, "\n... [read_file: ")
	if err != nil || !ok || len(body) > maxReadBytes || !utf8.ValidString(body) || !strings.Contains(note, "line 1 alone is over that") || !strings.Contains(note, "offset=2") {
		t.Fatalf("got %v, %d bytes, valid %v, note %q", err, len(body), utf8.ValidString(body), note)
	}
}

// TestExecuteReadFileBoundedRangeReadsALargeFile: offset/limit reads anywhere in a large file.
func TestExecuteReadFileBoundedRangeReadsALargeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.txt")
	var sb strings.Builder
	for i := 1; sb.Len() <= 3*maxReadBytes; i++ {
		sb.WriteString(strings.Repeat("x", 90))
		sb.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	out, err := ExecuteReadFile(map[string]any{"path": path, "offset": float64(1), "limit": float64(3)})
	if err != nil {
		t.Fatalf("bounded read should succeed on a large file, got: %v", err)
	}
	if got := strings.Count(out, "\n") + 1; got != 3 {
		t.Fatalf("expected 3 lines back, got %d", got)
	}
}

// TestExecuteReadFileSmallFileNeedsNoRange ensures the common case (small
// files) is unaffected: no offset/limit required, full content returned.
func TestExecuteReadFileSmallFileNeedsNoRange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "small.txt")
	if err := os.WriteFile(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("setup: %v", err)
	}

	out, err := ExecuteReadFile(map[string]any{"path": path})
	if err != nil {
		t.Fatalf("unexpected error reading a small file: %v", err)
	}
	if out != "hello\n" {
		t.Fatalf("expected full content back, got %q", out)
	}
}

// TestGrepSkipsBinaryFiles: grep over a folder with an MP3 in it finds the text matches and
// skips the MP3, as grep -I does, saying so; a long line comes back cut.
func TestGrepSkipsBinaryFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "notes.md"), []byte("price is 150 a month\n"+strings.Repeat("150 ", 300)+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "memo.MP3"), append([]byte("ID3\x00\x01150\x1b[2J"), make([]byte, 100)...), 0o644)
	os.WriteFile(filepath.Join(dir, "cp1252.txt"), []byte("caf\xe9 150"), 0o644)
	out, err := ExecuteGrep(map[string]any{"pattern": "150", "path": dir})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "notes.md:1:price is 150 a month") || strings.Contains(out, "memo.MP3") || strings.Contains(out, "\x1b") {
		t.Errorf("grep output:\n%s", out)
	}
	if !strings.Contains(out, "(2 binary files skipped)") || !strings.Contains(out, "more bytes]") {
		t.Errorf("want the skipped count and a cut long line:\n%s", out)
	}
	if _, err := ExecuteGrep(map[string]any{"pattern": "150", "path": filepath.Join(dir, "memo.MP3")}); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Errorf("grep on the MP3 itself: %v", err)
	}
}
