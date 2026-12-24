package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/tools"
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
		blocks = append(blocks, block)
		loop.emitVideo("message", path, info)
		said = append(said, TurnEvent{Type: TurnEventNote, Text: "attached " + base + ": " + describeVideo(info)})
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
	loop.emitVideo("read_file", path, info)
	return api.ContentBlock{
		Type: "tool_result",
		Content: []api.ContentBlock{
			{Type: "text", Text: fmt.Sprintf("%s is a video (%s, no sound); here it is.", path, describeVideo(info))},
			block,
		},
	}
}

func describeVideo(v tools.VideoInfo) string {
	return fmt.Sprintf("%.1f s as %d frames, about %d tokens", v.Seconds, v.Frames, v.Tokens)
}

func (loop *ConversationLoop) emitVideo(source, path string, v tools.VideoInfo) {
	loop.Telemetry.Send("gordi_video", map[string]any{
		"session": loop.Session.ID,
		"source":  source,
		"type":    strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."),
		"seconds": v.Seconds,
		"frames":  v.Frames,
		"bytes":   v.Bytes,
		"tokens":  v.Tokens,
	})
}
