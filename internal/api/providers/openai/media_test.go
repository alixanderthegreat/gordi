package openai

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

func said(text string) api.ContentBlock { return api.ContentBlock{Type: "text", Text: text} }

func clip(frames ...string) api.ContentBlock {
	return api.ContentBlock{Type: "video", Video: &api.VideoSource{MediaType: "image/jpeg", Frames: frames, FPS: 2}}
}

func picture(data string) api.ContentBlock {
	return api.ContentBlock{Type: "image", Source: &api.ImageSource{MediaType: "image/png", Data: data}}
}

// TestAVideoGoesAsItsFrames: from the user beside the text, from a tool as a user message after it.
func TestAVideoGoesAsItsFrames(t *testing.T) {
	got, _ := json.Marshal(convertMessages("", []api.Message{
		{Role: "user", Content: []api.ContentBlock{said("what happens?"), clip("QQ", "Qg")}},
		{Role: "user", Content: []api.ContentBlock{{Type: "tool_result", ToolUseID: "c", Content: []api.ContentBlock{said("a.mp4 is a video"), clip("Qw", "RA")}}}},
	}))
	want := `[{"role":"user","content":[{"type":"text","text":"what happens?"},` +
		`{"type":"video","video":["data:image/jpeg;base64,QQ","data:image/jpeg;base64,Qg"],"fps":2}]},` +
		`{"role":"tool","content":"a.mp4 is a video","tool_call_id":"c"},` +
		`{"role":"user","content":[{"type":"text","text":"[The video the tool call above returned]"},` +
		`{"type":"video","video":["data:image/jpeg;base64,Qw","data:image/jpeg;base64,RA"],"fps":2}]}]`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestWithinBytes: the newest that fit are sent, and the newest always; nothing older than one left out is.
func TestWithinBytes(t *testing.T) {
	msgs := convertMessages("", []api.Message{
		{Role: "user", Content: []api.ContentBlock{said("one"), picture("A")}},
		{Role: "user", Content: []api.ContentBlock{said("two"), clip(strings.Repeat("B", 200))}},
		{Role: "user", Content: []api.ContentBlock{said("three"), picture("C")}},
	})
	for _, tc := range []struct{ most, kept int }{{1000, 3}, {100, 1}, {1, 1}} {
		out := withinBytes(msgs, tc.most)
		kept := 0
		for _, m := range out {
			for _, p := range m.Parts {
				if p.isMedia() {
					kept++
				}
			}
		}
		if kept != tc.kept || len(out[2].Parts) != 2 {
			t.Errorf("most %d: kept %d, want %d: %+v", tc.most, kept, tc.kept, out)
		}
	}
	if out := withinBytes(msgs, 1); *out[0].Content != "one\n"+olderMediaNote {
		t.Errorf("the oldest = %q", *out[0].Content)
	}
	if len(msgs[0].Parts) != 2 || !msgs[0].Parts[1].isMedia() {
		t.Error("the conversation itself was changed")
	}
}

// TestARefusedOneGoesAsANote: a server that won't take an image or a video gets the request again
// without that one, and every later request without it from the start.
func TestARefusedOneGoesAsANote(t *testing.T) {
	for _, tc := range []struct {
		name, refuses, reply, stays string
	}{
		{"video", `"type":"video"`, `Invalid value: 'video'. Supported values are: 'text', 'image_url'`, "image_url"},
		{"one image", "V0VCUA", "a picture: unknown format", `"type":"video"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(b))
				if strings.Contains(string(b), tc.refuses) {
					http.Error(w, tc.reply, http.StatusBadRequest)
					return
				}
				io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()
			c := &Client{BaseURL: srv.URL, Model: "m"}
			req := api.CreateMessageRequest{Messages: []api.Message{{Role: "user", Content: []api.ContentBlock{
				said("look"), clip("QQ", "Qg"), picture("V0VCUA")}}}}
			for i, want := range []int{2, 3} {
				if errMsg, text := run(t, c, req); errMsg != "" || text != "ok" {
					t.Fatalf("run %d: %q, %q", i, errMsg, text)
				}
				if len(bodies) != want {
					t.Fatalf("run %d: %d requests, want %d", i, len(bodies), want)
				}
			}
			if last := bodies[2]; !strings.Contains(last, "the server refused it") || !strings.Contains(last, tc.stays) {
				t.Errorf("the last request = %s", last)
			}
		})
	}
}

// TestAnotherErrorBlamesNothing: a refusal that isn't about an image or a video is an error, as before.
func TestAnotherErrorBlamesNothing(t *testing.T) {
	c := &Client{}
	msgs := convertMessages("", imageRequest.Messages)
	if c.refuse(msgs, 400, "the prompt is too long, on revision 3") || c.refuse(msgs, 500, "image") || c.refuse(nil, 400, "image") {
		t.Error("something was blamed")
	}
}
