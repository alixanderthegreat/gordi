package runtime

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// talkingVideo makes one with a sound at 1 s and at 7 s.
func talkingVideo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "talk.mkv")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=red:s=64x64:d=10", "-f", "lavfi",
		"-i", "aevalsrc='0.3*sin(2000*t)*(between(t,1,3)+between(t,7,9))':d=10", "-c:v", "mjpeg", "-c:a", "pcm_s16le", path).CombinedOutput(); err != nil {
		t.Skipf("no ffmpeg to make a video with: %v %s", err, out)
	}
	return path
}

func TestHearVideo(t *testing.T) {
	path := talkingVideo(t)
	asked, failFrom := 0, 99
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if asked >= failFrom {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path != "/v1/audio/transcriptions" || r.FormValue("model") != "ear" {
			t.Errorf("asked %s for %q", r.URL.Path, r.FormValue("model"))
		}
		fmt.Fprintf(w, `{"text":" part %d\n"}`, asked)
	}))
	defer srv.Close()
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Config.BaseURL, loop.Config.STTModel = srv.URL, "ear"

	w := loop.hearVideo(context.Background(), path)
	if len(w.lines) != 2 || w.lines[0] != "<0.8 seconds> part 1" || w.lines[1] != "<6.8 seconds> part 2" || w.why != "" {
		t.Fatalf("heard %+v", w)
	}
	if got := w.forModel("talk.mkv"); !strings.Contains(got, "What is said in talk.mkv") || !strings.HasSuffix(got, "\n<6.8 seconds> part 2") {
		t.Errorf("for the model: %q", got)
	}
	if got := w.forUser(); got != "speech in 2 parts" {
		t.Errorf("for the user: %q", got)
	}

	// The service fails half way: what was heard stays, and both are told what is missing.
	asked, failFrom = 0, 2
	w = loop.hearVideo(context.Background(), path)
	if len(w.lines) != 1 || !strings.Contains(w.forModel("talk.mkv"), "from 6.8 seconds on") || !strings.Contains(w.forUser(), "busy") {
		t.Errorf("heard %+v", w)
	}

	// Nobody chose a service: none is asked.
	asked, loop.Config.STTModel = 0, ""
	if w = loop.hearVideo(context.Background(), path); asked != 0 || !strings.Contains(w.why, "no stt_model") {
		t.Errorf("asked %d times, %+v", asked, w)
	}
}

// TestHearVideoWithNoWords: a service that hears nothing is said to have heard nothing.
func TestHearVideoWithNoWords(t *testing.T) {
	path := talkingVideo(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"text":"[BLANK_AUDIO]"}`) }))
	defer srv.Close()
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Config.BaseURL, loop.Config.STTModel = srv.URL, "ear"
	if w := loop.hearVideo(context.Background(), path); w.forUser() != "no speech was heard in it" {
		t.Errorf("heard %+v", w)
	}
}
