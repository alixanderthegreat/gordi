package runtime

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/voice"
)

// video.go: giving the model video (internal/tools/video.go), the ways images.go gives it images.

// attachVideos loads the videos whose paths are in text, as blocks for the message, and tells the
// user what went. For one that can't be loaded the model gets the reason, so it doesn't guess at
// what it never saw.
func (loop *ConversationLoop) attachVideos(ctx context.Context, text string) (blocks []api.ContentBlock, said []TurnEvent) {
	for _, path := range tools.VideoPathsIn(text) {
		base := filepath.Base(path)
		block, info, err := tools.LoadVideo(ctx, path)
		if err != nil {
			blocks = append(blocks, api.ContentBlock{Type: "text", Text: fmt.Sprintf("[%s wasn't attached: %v]", base, err)})
			said = append(said, TurnEvent{Type: TurnEventWarning, Text: "not attached: " + err.Error()})
			continue
		}
		words := loop.hearVideo(ctx, path)
		blocks = append(blocks, block, api.ContentBlock{Type: "text", Text: words.forModel(base)})
		loop.emitVideo("message", path, info, words)
		said = append(said, TurnEvent{Type: TurnEventNote, Text: "attached " + base + ": " + describeVideo(info) + "; " + words.forUser()})
	}
	return blocks, said
}

// readVideo is read_file's result for a video: a line saying what it is, and the video.
func (loop *ConversationLoop) readVideo(ctx context.Context, path string) api.ContentBlock {
	block, info, err := tools.LoadVideo(ctx, path)
	if err != nil {
		return textResult("Error: read_file: "+err.Error(), true)
	}
	loop.markRead(path)
	words := loop.hearVideo(ctx, path)
	loop.emitVideo("read_file", path, info, words)
	return api.ContentBlock{
		Type: "tool_result",
		Content: []api.ContentBlock{
			{Type: "text", Text: fmt.Sprintf("%s is a video (%s); here it is.\n%s", path, describeVideo(info), words.forModel(filepath.Base(path)))},
			block,
		},
	}
}

func describeVideo(v tools.VideoInfo) string {
	return fmt.Sprintf("%.1f s as %d frames, about %d tokens", v.Seconds, v.Frames, v.Tokens)
}

// spoken is what was said in a video, or why there are no words.
type spoken struct {
	lines []string // each with the second it starts
	why   string   // why there are none, or why there are no more
}

// hearVideo has the voice input's transcription service hear the video. It asks only a service the
// config names: a video's sound isn't sent to one nobody chose.
func (loop *ConversationLoop) hearVideo(ctx context.Context, path string) (w spoken) {
	stretches, ok, err := tools.LoadSound(ctx, path)
	switch {
	case err != nil:
		w.why = "its sound couldn't be read: " + err.Error()
		return w
	case !ok:
		w.why = "it has no sound"
		return w
	case loop.Config == nil || loop.Config.STTModel == "" || loop.Config.BaseURL == "":
		w.why = "its sound wasn't transcribed: no stt_model is set"
		return w
	}
	c := voice.NewClient(loop.Config.BaseURL, loop.Config.APIKey, loop.Config.STTModel)
	for _, s := range stretches {
		text, err := c.TranscribeWAV(ctx, "video.wav", bytes.NewReader(s.WAV))
		if err != nil {
			w.why = fmt.Sprintf("its sound wasn't transcribed from %.1f seconds on: %v", s.Start, err)
			return w
		}
		if text = strings.Join(strings.Fields(text), " "); text != "" {
			w.lines = append(w.lines, fmt.Sprintf("<%.1f seconds> %s", s.Start, text))
		}
	}
	if len(w.lines) == 0 {
		w.why = "no speech was heard in it"
	}
	return w
}

// forModel gives the words with their times written as a video's frames have theirs.
func (w spoken) forModel(name string) string {
	if len(w.lines) == 0 {
		return "[" + name + ": " + w.why + "]"
	}
	text := "[What is said in " + name + ", by speech recognition, and when each part starts:]\n" + strings.Join(w.lines, "\n")
	if w.why != "" {
		text += "\n[" + w.why + "]"
	}
	return text
}

func (w spoken) forUser() string {
	if len(w.lines) == 0 {
		return w.why
	}
	text := "speech in " + plural(len(w.lines), "part")
	if w.why != "" {
		text += "; " + w.why
	}
	return text
}

func (loop *ConversationLoop) emitVideo(source, path string, v tools.VideoInfo, w spoken) {
	loop.Telemetry.Send("gordi_video", map[string]any{
		"session": loop.Session.ID,
		"source":  source,
		"type":    strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."),
		"seconds": v.Seconds,
		"frames":  v.Frames,
		"bytes":   v.Bytes,
		"tokens":  v.Tokens,
		"spoken":  len(w.lines),
	})
}
