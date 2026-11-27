package tools

// Tests for grep, glob, web_fetch, web_search, todo_write and ask_user.

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestToolDefinitions(t *testing.T) {
	for _, c := range []struct {
		name     string
		tool     func() (string, []string, []string)
		params   []string
		required []string
	}{
		{"grep", def(GrepTool), []string{"pattern", "path", "glob"}, []string{"pattern", "path"}},
		{"glob", def(GlobTool), []string{"pattern", "path"}, []string{"pattern"}},
		{"web_fetch", def(WebFetchTool), []string{"url", "max_bytes"}, []string{"url"}},
		{"web_search", def(WebSearchTool), []string{"query", "num_results"}, []string{"query"}},
		{"todo_write", def(TodoWriteTool), []string{"action", "todos"}, []string{"action"}},
		{"ask_user", def(AskUserQuestionTool), []string{"question"}, []string{"question"}},
	} {
		name, params, required := c.tool()
		if name != c.name {
			t.Errorf("%s: name %q", c.name, name)
		}
		if strings.Join(params, ",") != strings.Join(sorted(c.params), ",") {
			t.Errorf("%s: params %v, want %v", c.name, params, c.params)
		}
		if strings.Join(sorted(required), ",") != strings.Join(sorted(c.required), ",") {
			t.Errorf("%s: required %v, want %v", c.name, required, c.required)
		}
	}
	for _, tl := range []func() string{
		func() string { return GrepTool().Description }, func() string { return GlobTool().Description },
		func() string { return WebFetchTool().Description }, func() string { return WebSearchTool().Description },
		func() string { return TodoWriteTool().Description }, func() string { return AskUserQuestionTool().Description },
	} {
		if strings.TrimSpace(tl()) == "" {
			t.Error("a tool has no description")
		}
	}
	if p := WebFetchTool().InputSchema.Properties["max_bytes"]; p.Type != "integer" {
		t.Errorf("max_bytes type %q", p.Type)
	}
	if p := TodoWriteTool().InputSchema.Properties["todos"]; p.Type != "array" {
		t.Errorf("todos type %q", p.Type)
	}
}

func TestGrep(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.go"), "package a\nfunc Hello() {}\n")
	write(t, filepath.Join(dir, "b.txt"), "hello there\nnothing\n")
	write(t, filepath.Join(dir, ".hidden", "c.go"), "func Hello() {}\n")
	write(t, filepath.Join(dir, "bin.dat"), "Hello\x00\x01")

	out, err := ExecuteGrep(map[string]any{"pattern": "(?i)hello", "path": dir})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(dir, "a.go") + ":2:func Hello() {}",
		filepath.Join(dir, "b.txt") + ":1:hello there",
		"(1 binary files skipped)",
	}
	if got := strings.Split(out, "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("grep dir:\n%s\nwant\n%s", out, strings.Join(want, "\n"))
	}

	out, _ = ExecuteGrep(map[string]any{"pattern": "Hello", "path": dir, "glob": "*.txt"})
	if !strings.HasPrefix(out, "No matches found for pattern: Hello") {
		t.Errorf("glob filter: %q", out)
	}
	out, _ = ExecuteGrep(map[string]any{"pattern": "hello", "path": dir, "glob": "*.txt"})
	if out != filepath.Join(dir, "b.txt")+":1:hello there" {
		t.Errorf("glob filter match: %q", out)
	}

	// A single file; the hidden directory searched when it is the path itself.
	out, _ = ExecuteGrep(map[string]any{"pattern": "Hello", "path": filepath.Join(dir, ".hidden")})
	if out != filepath.Join(dir, ".hidden", "c.go")+":1:func Hello() {}" {
		t.Errorf("hidden as path: %q", out)
	}
	if _, err := ExecuteGrep(map[string]any{"pattern": "Hello", "path": filepath.Join(dir, "bin.dat")}); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Errorf("binary file directly: %v", err)
	}

	for _, in := range []map[string]any{
		{"path": dir}, {"pattern": "x"}, {"pattern": "(", "path": dir}, {"pattern": "x", "path": filepath.Join(dir, "nope")},
	} {
		if _, err := ExecuteGrep(in); err == nil || !strings.HasPrefix(err.Error(), "grep") {
			t.Errorf("%v: want a grep error, got %v", in, err)
		}
	}
}

func TestGrepLimits(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("é", 400) // 800 bytes, two per character
	write(t, filepath.Join(dir, "long.txt"), "x"+long+"\n")
	out, err := ExecuteGrep(map[string]any{"pattern": "x", "path": filepath.Join(dir, "long.txt")})
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimPrefix(out, filepath.Join(dir, "long.txt")+":1:")
	// 801 bytes cut at 500: 1 + 249 two-byte characters = 499 bytes kept, 302 more.
	if !strings.HasSuffix(line, "... [302 more bytes]") || !strings.HasPrefix(line, "x"+strings.Repeat("é", 249)+"...") {
		t.Errorf("long line: %q", line)
	}

	var sb strings.Builder
	for i := 0; i < 1200; i++ {
		sb.WriteString("match\n")
	}
	write(t, filepath.Join(dir, "many", "m.txt"), sb.String())
	out, _ = ExecuteGrep(map[string]any{"pattern": "match", "path": filepath.Join(dir, "many")})
	lines := strings.Split(out, "\n")
	if lines[len(lines)-1] != "... [truncated at 1000 results]" || len(lines) != 1001 {
		t.Errorf("truncation: %d lines, last %q", len(lines), lines[len(lines)-1])
	}
}

func TestGlob(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.go"), "")
	write(t, filepath.Join(dir, "b.txt"), "")
	write(t, filepath.Join(dir, "sub", "c.go"), "")
	write(t, filepath.Join(dir, "sub", "deep", "d.go"), "")

	out, err := ExecuteGlob(map[string]any{"pattern": "*.go", "path": dir})
	if err != nil || out != filepath.Join(dir, "a.go") {
		t.Errorf("flat: %q %v", out, err)
	}
	out, _ = ExecuteGlob(map[string]any{"pattern": "**/*.go", "path": dir})
	got := strings.Split(out, "\n")
	want := []string{filepath.Join(dir, "a.go"), filepath.Join(dir, "sub", "c.go"), filepath.Join(dir, "sub", "deep", "d.go")}
	if strings.Join(sorted(got), "\n") != strings.Join(sorted(want), "\n") {
		t.Errorf("recursive: %q", out)
	}
	out, _ = ExecuteGlob(map[string]any{"pattern": "sub/**", "path": dir})
	if len(strings.Split(out, "\n")) != 2 {
		t.Errorf("prefix, nothing after **: %q", out)
	}
	out, err = ExecuteGlob(map[string]any{"pattern": "*.rs", "path": dir})
	if err != nil || out != "No files found matching pattern: *.rs" {
		t.Errorf("none: %q %v", out, err)
	}
	if _, err := ExecuteGlob(map[string]any{}); err == nil || !strings.HasPrefix(err.Error(), "glob") {
		t.Errorf("missing pattern: %v", err)
	}
	if _, err := ExecuteGlob(map[string]any{"pattern": "[", "path": dir}); err == nil {
		t.Errorf("malformed pattern: no error")
	}
}

func TestWebFetch(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/page":
			fmt.Fprint(w, "<html><head><STYLE>body{}</STYLE><script type=x>\nvar a=1;\n</script></head>"+
				"<body><h1>Title</h1><p>Fish &amp; chips   cost &lt;5&gt;</p>\n\n\n\n<div>a\t\tb</div>&quot;q&quot; &#39;s&#39;&nbsp;x</body></html>")
		case "/big":
			fmt.Fprint(w, strings.Repeat("y", 1000))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	out, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/page"})
	if err != nil {
		t.Fatal(err)
	}
	want := "URL: " + srv.URL + "/page\n\nTitle\nFish & chips cost <5>\n\na b\"q\" 's' x"
	if out != want {
		t.Errorf("page:\n%q\nwant\n%q", out, want)
	}
	if ua != "gordi-agent" {
		t.Errorf("User-Agent %q", ua)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": srv.URL + "/big", "max_bytes": float64(100)})
	if got := strings.TrimPrefix(out, "URL: "+srv.URL+"/big\n\n"); got != strings.Repeat("y", 100) {
		t.Errorf("max_bytes: %d bytes", len(got))
	}
	if _, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/missing"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404: %v", err)
	}
	if _, err := ExecuteWebFetch(map[string]any{}); err == nil || !strings.HasPrefix(err.Error(), "web_fetch") {
		t.Errorf("missing url: %v", err)
	}
}

func TestWebSearchDDG(t *testing.T) {
	t.Setenv("BRAVE_API_KEY", "")
	var form string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm() //nolint:errcheck
		form = r.Method + " " + r.PostForm.Get("q")
		fmt.Fprint(w, `<table>
<tr><td><a class="result-link" href="https://example.com/one">First <b>result</b></a></td></tr>
<tr><td class="result-snippet">The first result's snippet, long enough.</td></tr>
<tr><td><a href="https://duckduckgo.com/y.js">ad</a></td></tr>
<tr><td><a class="result-link" href="https://example.org/two">Second</a></td></tr>
<tr><td>short</td></tr>
<tr><td class="result-snippet">The second result's snippet, also long.</td></tr>
<tr><td><a class="result-link" href="https://example.net/three">Third</a></td></tr>
<tr><td class="result-snippet">A third snippet that is not wanted here.</td></tr>
</table>`)
	}))
	defer srv.Close()
	old := ddgLiteURL
	ddgLiteURL = srv.URL
	defer func() { ddgLiteURL = old }()

	out, err := ExecuteWebSearch(map[string]any{"query": "go tools", "num_results": float64(2)})
	if err != nil {
		t.Fatal(err)
	}
	want := "Search results for: go tools\n\n" +
		"1. First result\n   https://example.com/one\n   The first result's snippet, long enough.\n\n" +
		"2. Second\n   https://example.org/two\n   The second result's snippet, also long."
	if out != want {
		t.Errorf("ddg:\n%s\nwant\n%s", out, want)
	}
	if form != "POST go tools" {
		t.Errorf("request %q", form)
	}
}

func TestWebSearchBrave(t *testing.T) {
	t.Setenv("BRAVE_API_KEY", "k123")
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query().Get("q") + "|" + r.URL.Query().Get("count") + "|" + r.Header.Get("X-Subscription-Token")
		if r.URL.Query().Get("q") == "empty" {
			fmt.Fprint(w, `{"web":{"results":[]}}`)
			return
		}
		if r.URL.Query().Get("q") == "bad" {
			fmt.Fprint(w, `not json`)
			return
		}
		fmt.Fprint(w, `{"web":{"results":[{"title":"T","url":"https://t.example","description":"D"}]}}`)
	}))
	defer srv.Close()
	old := braveSearchURL
	braveSearchURL = srv.URL
	defer func() { braveSearchURL = old }()

	out, err := ExecuteWebSearch(map[string]any{"query": "q1", "num_results": float64(50)})
	if err != nil || out != "Search results for: q1\n\n1. T\n   https://t.example\n   D" {
		t.Errorf("brave: %q %v", out, err)
	}
	if got != "q1|20|k123" {
		t.Errorf("brave request %q (count clamps to 20)", got)
	}
	ExecuteWebSearch(map[string]any{"query": "q2", "num_results": float64(0)}) //nolint:errcheck
	if got != "q2|1|k123" {
		t.Errorf("brave request %q (count clamps to 1)", got)
	}
	if out, err := ExecuteWebSearch(map[string]any{"query": "empty"}); err != nil || out != "No results found." {
		t.Errorf("empty: %q %v", out, err)
	}
	if _, err := ExecuteWebSearch(map[string]any{"query": "bad"}); err == nil {
		t.Error("bad JSON: no error")
	}
	if _, err := ExecuteWebSearch(map[string]any{}); err == nil || !strings.HasPrefix(err.Error(), "web_search") {
		t.Errorf("missing query: %v", err)
	}
}

func TestTodoWrite(t *testing.T) {
	dir := t.TempDir()
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd) //nolint:errcheck

	if out, err := ExecuteTodoWrite(map[string]any{"action": "read"}); err != nil || out != "[]" {
		t.Errorf("read, no file: %q %v", out, err)
	}
	todos := []any{
		map[string]any{"id": "1", "content": "write spec", "status": "done", "priority": "high"},
		map[string]any{"id": "2", "content": "rebuild", "status": "in_progress", "priority": "medium"},
	}
	out, err := ExecuteTodoWrite(map[string]any{"action": "write", "todos": todos})
	if err != nil || out != "Wrote 2 todo item(s) to .gordi/todos.json" {
		t.Fatalf("write: %q %v", out, err)
	}
	out, err = ExecuteTodoWrite(map[string]any{"action": "read"})
	want := "[\n  {\n    \"id\": \"1\",\n    \"content\": \"write spec\",\n    \"status\": \"done\",\n    \"priority\": \"high\"\n  },\n" +
		"  {\n    \"id\": \"2\",\n    \"content\": \"rebuild\",\n    \"status\": \"in_progress\",\n    \"priority\": \"medium\"\n  }\n]"
	if err != nil || out != want {
		t.Errorf("read back:\n%s", out)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".gordi", "todos.json")); string(b) != want {
		t.Errorf("file:\n%s", b)
	}

	for _, c := range []struct {
		item map[string]any
		want string
	}{
		{map[string]any{"content": "c", "status": "done", "priority": "low"}, "item 1"},
		{map[string]any{"id": "x", "status": "done", "priority": "low"}, "item 1 (x)"},
		{map[string]any{"id": "x", "content": "c", "status": "finished", "priority": "low"}, "finished"},
		{map[string]any{"id": "x", "content": "c", "status": "done", "priority": "urgent"}, "urgent"},
	} {
		_, err := ExecuteTodoWrite(map[string]any{"action": "write", "todos": []any{todos[0], c.item}})
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "todo_write") {
			t.Errorf("%v: %v, want it to name %q", c.item, err, c.want)
		}
	}
	for _, in := range []map[string]any{{}, {"action": "delete"}, {"action": "write"}} {
		if _, err := ExecuteTodoWrite(in); err == nil {
			t.Errorf("%v: no error", in)
		}
	}
	write(t, filepath.Join(dir, ".gordi", "todos.json"), "{not json")
	if _, err := ExecuteTodoWrite(map[string]any{"action": "read"}); err == nil {
		t.Error("bad file: no error")
	}
}

func TestAskUser(t *testing.T) {
	if q, ok := AskUserInput(map[string]any{"question": "which one?"}); !ok || q != "which one?" {
		t.Errorf("input: %q %v", q, ok)
	}
	if _, ok := AskUserInput(map[string]any{"question": ""}); ok {
		t.Error("empty question accepted")
	}
	if _, ok := AskUserInput(map[string]any{}); ok {
		t.Error("missing question accepted")
	}
	b := AskUserFallback("which one?")
	if b.Type != "tool_result" || b.IsError || len(b.Content) != 1 ||
		b.Content[0].Text != "[ask_user is not available in non-interactive mode. Question was: which one?]" {
		t.Errorf("fallback: %+v", b)
	}
}

// def flattens a tool definition: its name, its parameters (sorted) and its required ones.
func def(f func() api.Tool) func() (string, []string, []string) {
	return func() (string, []string, []string) {
		tl := f()
		var params []string
		for p := range tl.InputSchema.Properties {
			params = append(params, p)
		}
		return tl.Name, sorted(params), tl.InputSchema.Required
	}
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
