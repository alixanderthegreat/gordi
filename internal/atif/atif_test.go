package atif

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func text(s string) []api.ContentBlock { return []api.ContentBlock{{Type: "text", Text: s}} }

func call(id string, input map[string]any) api.ContentBlock {
	return api.ContentBlock{Type: "tool_use", ID: id, Name: "bash", Input: input}
}

func answer(id string, isError bool, content ...api.ContentBlock) api.ContentBlock {
	return api.ContentBlock{Type: "tool_result", ToolUseID: id, Content: content, IsError: isError}
}

func recorder(t *testing.T) (*Recorder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "logs", "trajectory.json")
	r, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	return r, path
}

// read is the file as a reader of the format sees it.
func read(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func steps(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, s := range m["steps"].([]any) {
		out = append(out, s.(map[string]any))
	}
	return out
}

func TestRun(t *testing.T) {
	r, path := recorder(t)
	r.User(text("before the head: dropped"))
	r.Begin(Run{Version: "v1", Model: "m", SessionID: "s", System: "be good", Tools: []api.Tool{{Name: "bash", InputSchema: api.InputSchema{Type: "object"}}}})
	r.Begin(Run{Version: "v2"})
	r.User(text("fix it"))
	asked := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	r.Agent(Reply{At: asked, Reasoning: "hmm", Content: append(text("Looking."), call("c1", map[string]any{"command": "ls"}), call("c2", nil)),
		Input: 100, Output: 7, Cached: 90, Reasoned: 3, Finish: "tool_calls"})

	// Killed while the tool runs: the file already holds the call.
	if s := steps(read(t, path)); len(s) != 3 || s[2]["observation"] != nil || len(s[2]["tool_calls"].([]any)) != 2 {
		t.Fatalf("mid-tool: %v", s)
	}

	r.Results([]api.ContentBlock{answer("c1", false, text("a.go")...), answer("c2", true, text("no command")...), answer("other", false), {Type: "text", Text: "also this"}})
	r.Agent(Reply{Content: text("Done."), Input: 120, Output: 2, Cached: 100})

	m := read(t, path)
	head := m["agent"].(map[string]any)
	if m["schema_version"] != SchemaVersion || m["session_id"] != "s" || head["name"] != "gordi" || head["version"] != "v1" || head["model_name"] != "m" {
		t.Errorf("head %v", m)
	}
	if fn := head["tool_definitions"].([]any)[0].(map[string]any)["function"].(map[string]any); fn["name"] != "bash" {
		t.Errorf("tools %v", fn)
	}
	s := steps(m)
	var sources []string
	for i, st := range s {
		sources = append(sources, st["source"].(string))
		if st["step_id"] != float64(i+1) {
			t.Errorf("step %d has id %v", i+1, st["step_id"])
		}
	}
	if got := strings.Join(sources, " "); got != "system user agent user agent" {
		t.Fatalf("sources %s", got)
	}
	a := s[2]
	if a["message"] != "Looking." || a["reasoning_content"] != "hmm" || a["timestamp"] != "2026-12-25T14:00:00.000Z" {
		t.Errorf("reply %v", a)
	}
	if args, ok := a["tool_calls"].([]any)[1].(map[string]any)["arguments"].(map[string]any); !ok || len(args) != 0 {
		t.Error("a call with no arguments needs {}")
	}
	res := a["observation"].(map[string]any)["results"].([]any)
	if len(res) != 2 || res[0].(map[string]any)["content"] != "a.go" || res[1].(map[string]any)["extra"].(map[string]any)["is_error"] != true {
		t.Errorf("results %v", res)
	}
	if s[3]["message"] != "also this" {
		t.Errorf("sent with the results: %v", s[3])
	}
	f := m["final_metrics"].(map[string]any)
	if f["total_prompt_tokens"] != 220.0 || f["total_completion_tokens"] != 9.0 || f["total_cached_tokens"] != 190.0 || f["total_steps"] != 5.0 {
		t.Errorf("totals %v", f)
	}
	left, _ := os.ReadDir(filepath.Dir(path))
	if len(left) != 1 || r.Err() != nil {
		t.Errorf("left behind %v, err %v", left, r.Err())
	}
}

func TestImages(t *testing.T) {
	r, path := recorder(t)
	r.Begin(Run{})
	png := api.ContentBlock{Type: "image", Source: &api.ImageSource{MediaType: "image/png", Data: base64.StdEncoding.EncodeToString([]byte("PNG"))}}
	bmp := api.ContentBlock{Type: "image", Source: &api.ImageSource{MediaType: "image/bmp"}}
	r.User([]api.ContentBlock{{Type: "text", Text: "see"}, png, bmp})
	parts := steps(read(t, path))[1]["message"].([]any)
	if len(parts) != 3 || parts[0].(map[string]any)["text"] != "see" || !strings.Contains(parts[2].(map[string]any)["text"].(string), "image/bmp") {
		t.Fatalf("parts %v", parts)
	}
	rel := parts[1].(map[string]any)["source"].(map[string]any)["path"].(string)
	if got, err := os.ReadFile(filepath.Join(filepath.Dir(path), rel)); err != nil || string(got) != "PNG" {
		t.Errorf("%s: %q %v", rel, got, err)
	}
}

func TestCannotWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	if _, err := New(filepath.Join(file, "t.json")); err == nil {
		t.Error("New took a path it can't write to")
	}

	r, path := recorder(t)
	os.RemoveAll(filepath.Dir(path))
	r.Begin(Run{})
	if r.Err() == nil {
		t.Error("a failed write wasn't kept")
	}

	var none *Recorder
	none.Begin(Run{})
	none.User(nil)
	none.System("", "")
	none.Agent(Reply{})
	none.Results(nil)
	none.Compacted("", 0, 0, 0)
	if none.Err() != nil {
		t.Error("nil recorder")
	}
}
