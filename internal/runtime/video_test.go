package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// TestMessageAttachesTheVideoInIt: the message carries the clip, the user is told, and it is counted.
func TestMessageAttachesTheVideoInIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mkv")
	if err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=red:s=320x180:d=3", "-c:v", "mjpeg", path).Run(); err != nil {
		t.Skip("no ffmpeg to make a video with")
	}
	loop := newScriptedLoop(&scriptedClient{}, nil)
	events := loop.appendUserMessage(context.Background(), "what happens in "+path+"?")
	msg := loop.Session.Messages[len(loop.Session.Messages)-1]
	if len(msg.Content) != 3 || msg.Content[1].Type != "video" || len(msg.Content[1].Video.Frames) != 6 {
		t.Fatalf("the message has %d blocks", len(msg.Content))
	}
	if len(events) != 1 || events[0].Type != TurnEventNote || !strings.Contains(events[0].Text, "clip.mkv: 3.0 s as 6 frames") || !strings.Contains(events[0].Text, "it has no sound") {
		t.Errorf("events = %+v", events)
	}
	if !strings.Contains(msg.Content[2].Text, "it has no sound") {
		t.Errorf("the model is told %q", msg.Content[2].Text)
	}
	if est := EstimateTokens(loop.Session.Messages); est < msg.Content[1].Video.Tokens {
		t.Errorf("EstimateTokens = %d, want the video counted", est)
	}
	got := loop.dispatchTool(context.Background(), "read_file", map[string]any{"path": path})
	if got.IsError || len(got.Content) != 2 || got.Content[1].Type != "video" {
		t.Errorf("read_file = %+v", got)
	}
}

// TestAVideoThatWontLoadIsSaid: to the user and to the model, and the message still goes.
func TestAVideoThatWontLoadIsSaid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "clip.mp4")
	os.WriteFile(path, []byte("junk"), 0o644)
	loop := newScriptedLoop(&scriptedClient{}, nil)
	events := loop.appendUserMessage(context.Background(), "what happens in "+path+"?")
	msg := loop.Session.Messages[len(loop.Session.Messages)-1]
	if len(msg.Content) != 2 || !strings.Contains(msg.Content[1].Text, "clip.mp4 wasn't attached") {
		t.Errorf("the message: %+v", msg.Content)
	}
	if len(events) != 1 || events[0].Type != TurnEventWarning {
		t.Errorf("events = %+v", events)
	}
	if got := loop.dispatchTool(context.Background(), "read_file", map[string]any{"path": path}); !got.IsError {
		t.Errorf("read_file = %+v", got)
	}
}

func TestVideoIsNamedInASummary(t *testing.T) {
	msgs := []api.Message{{Role: "user", Content: []api.ContentBlock{{Type: "video", Video: &api.VideoSource{Tokens: 900}}}}}
	if n := EstimateTokens(msgs); n != 900 {
		t.Errorf("EstimateTokens = %d", n)
	}
	if d := mediaDetail(countBlocks(msgs, "video"), "video"); d != ", 1 video" {
		t.Errorf("detail = %q", d)
	}
}
