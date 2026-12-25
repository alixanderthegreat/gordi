package runtime

import (
	"fmt"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/atif"
	"github.com/alixanderthegreat/gordi/internal/version"
)

// trajectory.go: what the loop tells its trajectory (atif), when it keeps one.

// recordUserMessage records the message just added to the history, after the run's head when it is
// the first. earlier is how many messages the history held before it.
func (loop *ConversationLoop) recordUserMessage(earlier int) {
	if loop.Trajectory == nil {
		return
	}
	run := atif.Run{Version: version.String(), Model: loop.Config.Model, SessionID: loop.Session.ID,
		System: loop.systemPrompt(), Tools: loop.allTools()}
	if earlier > 0 {
		run.Notes = fmt.Sprintf("A resumed session: the %d messages before this run aren't here.", earlier)
	}
	loop.Trajectory.Begin(run)
	loop.Trajectory.User(loop.Session.Messages[len(loop.Session.Messages)-1].Content)
}

// recordReply records a response as it came. One stopped for looping is there too, as streamed,
// though the history doesn't keep it.
func (loop *ConversationLoop) recordReply(turn turnStream, asked time.Time) {
	reply := atif.Reply{At: asked, Content: turn.content, Reasoning: turn.thinking, Finish: turn.finish(),
		Input: turn.inputTokens, Output: turn.outputTokens, Cached: turn.cachedTokens, Reasoned: turn.usage.ReasoningTokens}
	if turn.looped {
		reply.Content, reply.Finish = []api.ContentBlock{{Type: "text", Text: turn.reply}}, "loop"
	}
	loop.Trajectory.Agent(reply)
}
