package tools

// Tests for read_file, write_file, file_edit and bash.

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/shell"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	os.WriteFile(p, []byte("l1\nl2\nl3\nl4\n"), 0o644)
	cases := []struct {
		in   map[string]any
		want string
	}{
		{map[string]any{"path": p}, "l1\nl2\nl3\nl4\n"},
		{map[string]any{"path": p, "offset": float64(2), "limit": float64(2)}, "l2\nl3"},
		{map[string]any{"path": p, "offset": 3}, "l3\nl4\n"},
		{map[string]any{"path": p, "offset": float64(0), "limit": float64(1)}, "l1"},
		{map[string]any{"path": p, "limit": float64(9999)}, "l1\nl2\nl3\nl4\n"},
		{map[string]any{"path": p, "offset": float64(5)}, ""},
	}
	for _, c := range cases {
		if got, err := ExecuteReadFile(c.in); err != nil || got != c.want {
			t.Errorf("%v: %q %v", c.in, got, err)
		}
	}
	if _, err := ExecuteReadFile(map[string]any{"path": p, "offset": float64(7)}); err == nil || !strings.Contains(err.Error(), "7") {
		t.Errorf("past end: %v", err)
	}
	for _, in := range []map[string]any{{}, {"path": filepath.Join(dir, "nope")}} {
		if _, err := ExecuteReadFile(in); err == nil || !strings.HasPrefix(err.Error(), "read_file") {
			t.Errorf("%v: %v", in, err)
		}
	}
	big := filepath.Join(dir, "big.txt")
	os.WriteFile(big, []byte(strings.Repeat("0123456789abcde\n", 20000)), 0o644)
	// 16-byte lines: 1920 fit in 30 KB, so the 2000-line cap never bites before the byte bound.
	got, err := ExecuteReadFile(map[string]any{"path": big})
	if err != nil || !strings.Contains(got, "lines 1-1920 of 20000 shown, 30.0 KB of 312.5 KB") || !strings.Contains(got, "offset=1921") {
		t.Errorf("big: %v %q", err, got[max(len(got)-200, 0):])
	}
	if got, _ := ExecuteReadFile(map[string]any{"path": big, "offset": float64(1921), "limit": float64(3000)}); !strings.HasPrefix(got, "0123456789abcde\n") || !strings.Contains(got, "lines 1921-3840 of 20000") {
		t.Errorf("range past the bound: %q", got[max(len(got)-200, 0):])
	}
	short := filepath.Join(dir, "short.txt")
	os.WriteFile(short, []byte(strings.Repeat("0123456\n", 3000)), 0o644)
	if got, _ := ExecuteReadFile(map[string]any{"path": short, "limit": float64(3000)}); strings.Count(got, "\n") != 1999 || strings.Contains(got, "[read_file") {
		t.Errorf("2000-line cap: %d", strings.Count(got, "\n"))
	}
	if formatBytes(1023) != "1023 B" || formatBytes(1536) != "1.5 KB" || formatBytes(3<<20) != "3.0 MB" || maxReadBytes != 30*1024 || maxReadLines != 2000 {
		t.Error("formatBytes / constants")
	}
	if n, ok := intInput(map[string]any{"a": 2.0, "b": 3, "c": "4"}, "a"); n != 2 || !ok {
		t.Error("intInput float")
	}
	if _, ok := intInput(map[string]any{"c": "4"}, "c"); ok {
		t.Error("intInput string")
	}
	if !strings.Contains(ReadFileTool().Description, "30.0 KB") || ReadFileTool().Name != "read_file" || len(ReadFileTool().InputSchema.Properties) != 3 {
		t.Error("read_file tool")
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a", "b", "f.txt")
	got, err := ExecuteWriteFile(map[string]any{"path": p, "content": "hello"})
	if err != nil || got != "Successfully wrote 5 bytes to "+p {
		t.Fatalf("%q %v", got, err)
	}
	if fi, _ := os.Stat(p); !testenv.ModeIs(fi, 0o644) {
		t.Error("mode")
	}
	got, _ = ExecuteWriteFile(map[string]any{"path": p, "content": ""})
	if !strings.HasPrefix(got, "Successfully replaced "+p+" with 0 bytes.") || !strings.Contains(got, "file_edit") {
		t.Errorf("replace %q", got)
	}
	for _, in := range []map[string]any{{"content": "x"}, {"path": p}} {
		if _, err := ExecuteWriteFile(in); err == nil || !strings.HasPrefix(err.Error(), "write_file") {
			t.Errorf("%v: %v", in, err)
		}
	}
	if WriteFileTool().Name != "write_file" || strings.Join(sorted(WriteFileTool().InputSchema.Required), ",") != "content,path" {
		t.Error("write_file tool")
	}
}

func TestFileEdit(t *testing.T) {
	path := writeTemp(t, "func a() {\n\tx := 1\n\ty := 1\n}\n")
	edit := func(old, new string, all bool) (string, error) {
		in := map[string]any{"file_path": path, "old_string": old, "new_string": new}
		if all {
			in["replace_all"] = true
		}
		return ExecuteFileEdit(in)
	}
	read := func() string { b, _ := os.ReadFile(path); return string(b) }

	if out, err := edit("\tx := 1", "\tx := 2", false); err != nil || out != "Successfully edited "+path {
		t.Fatalf("exact: %q %v", out, err)
	}
	if out, err := edit("    y := 1", "    y := 3", false); err != nil || !strings.Contains(out, "ignoring each line's leading and trailing whitespace") || !strings.Contains(read(), "\ty := 3") {
		t.Errorf("loose: %q %v\n%s", out, err, read())
	}
	if _, err := edit("\tx := 2", "\tx := 2", false); !errors.Is(err, errIdentical) {
		t.Errorf("identical: %v", err)
	}
	if _, err := edit("    x := 2", "    x := 2", false); !errors.Is(err, errIdentical) {
		t.Errorf("identical, loose: %v", err)
	}
	_, err := edit("\tx := 9", "\tx := 8", false)
	if err == nil || !strings.HasPrefix(err.Error(), "file_edit: old_string not found in "+path) || !strings.Contains(err.Error(), "line 2: x := 2") || !strings.HasSuffix(err.Error(), "read_file it again") {
		t.Errorf("not found: %v", err)
	}
	_, err = edit(":= 2  ", "z", false) // in the file, but not a whole line
	if err == nil || !strings.Contains(err.Error(), "different leading/trailing whitespace") {
		t.Errorf("whitespace hint: %v", err)
	}
	os.WriteFile(path, []byte("v\nv\nv\n"), 0o644)
	if _, err := edit("v", "w", false); err == nil || !strings.Contains(err.Error(), "3 locations") || !strings.Contains(err.Error(), "replace_all") {
		t.Errorf("ambiguous: %v", err)
	}
	if out, err := edit("v", "w", true); err != nil || out != "Successfully edited "+path+" (3 occurrences)" || read() != "w\nw\nw\n" {
		t.Errorf("replace_all: %q %v", out, err)
	}
	if out, _ := edit("w\nw\n", "", false); out != "Successfully edited "+path || read() != "w\n" {
		t.Errorf("deletion: %q %q", out, read())
	}
	for _, in := range []map[string]any{{"old_string": "a", "new_string": "b"}, {"file_path": path, "new_string": "b"}, {"file_path": path, "old_string": "a"}, {"file_path": path + "x", "old_string": "a", "new_string": "b"}} {
		if _, err := ExecuteFileEdit(in); err == nil || !strings.HasPrefix(err.Error(), "file_edit") {
			t.Errorf("%v: %v", in, err)
		}
	}
	if !strings.Contains(errIdentical.Error(), "identical") {
		t.Error("errIdentical text")
	}
	if n, line, ok := closestLine("alpha beta\ngamma\n", "alpha betx"); !ok || n != 1 || line != "alpha beta" {
		t.Errorf("closestLine %d %q %v", n, line, ok)
	}
	if _, _, ok := closestLine("short\n", "something else entirely different"); ok {
		t.Error("closestLine far")
	}
	if similarity("", "") != 1 || similarity("abc", "abc") != 1 || similarity("abcd", "abce") != 0.75 || similarity("é", "e") != 0 {
		t.Error("similarity")
	}
	if FileEditTool().Name != "file_edit" || FileEditTool().InputSchema.Properties["replace_all"].Type != "boolean" {
		t.Error("file_edit tool")
	}
}

func TestBash(t *testing.T) {
	if shell.Current().PowerShell {
		t.Skip("bash's own syntax; bash_windows_test.go has PowerShell's")
	}
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "echo out; echo err >&2"}, nil)
	if err != nil || out != "out\nerr\n" {
		t.Errorf("combined: %q %v", out, err)
	}
	out, err = ExecuteBash(t.Context(), map[string]any{"command": "echo partial; exit 3"}, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "command exited with error") || out != "partial\n" {
		t.Errorf("exit 3: %q %v", out, err)
	}
	out, _ = ExecuteBash(t.Context(), map[string]any{"command": "head -c 60000 /dev/zero | tr '\\0' x"}, nil)
	if !strings.HasPrefix(out, strings.Repeat("x", 50000)+"\n... [output truncated at 50000 characters") || !strings.Contains(out, "sed -n 1,200p") {
		t.Errorf("truncation: %q", out[50000:])
	}
	old := bashTimeout
	bashTimeout = 200 * time.Millisecond
	defer func() { bashTimeout = old }()
	_, err = ExecuteBash(t.Context(), map[string]any{"command": "sleep 5"}, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out after 200ms") || !strings.Contains(err.Error(), "10m0s") {
		t.Errorf("timeout: %v", err)
	}
	if _, err := ExecuteBash(t.Context(), map[string]any{}, nil); err == nil || !strings.HasPrefix(err.Error(), "bash") {
		t.Errorf("no command: %v", err)
	}
	for in, want := range map[any]time.Duration{float64(30): 30 * time.Second, 45: 45 * time.Second, int64(5): 5 * time.Second,
		float64(9999): maxBashTimeout, float64(0): bashTimeout, float64(-1): bashTimeout, "60": bashTimeout} {
		if got := commandTimeout(map[string]any{"timeout": in}); got != want {
			t.Errorf("timeout %v: %v", in, got)
		}
	}
	if commandTimeout(map[string]any{}) != bashTimeout || maxOutputSize != 50000 || maxBashTimeout != 10*time.Minute {
		t.Error("defaults")
	}
	env := noPromptEnv([]string{"A=1"})
	if strings.Join(env, " ") != "A=1 GIT_TERMINAL_PROMPT=0 SSH_ASKPASS_REQUIRE=never GIT_SSH_COMMAND=ssh -o BatchMode=yes" {
		t.Errorf("env %v", env)
	}
	env = noPromptEnv([]string{"GIT_SSH_COMMAND=mine"})
	if strings.Count(strings.Join(env, "\n"), "GIT_SSH_COMMAND") != 1 {
		t.Errorf("kept GIT_SSH_COMMAND: %v", env)
	}
	d := BashTool().Description
	for _, w := range []string{"timeout", "file_edit", "push --force", "reset --hard"} {
		if !strings.Contains(d, w) {
			t.Errorf("bash description lacks %q", w)
		}
	}
}
