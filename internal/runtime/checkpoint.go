package runtime

import (
	"context"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/api"
)

// ManualCompact runs the same compaction runOneTurnStreaming triggers automatically once
// ShouldCompact's threshold is crossed, but on demand: /compact, for a user who wants headroom
// back now rather than waiting for the next turn to cross it.
func (loop *ConversationLoop) ManualCompact(ctx context.Context) (string, error) {
	if len(loop.Session.Messages) == 0 {
		return "", fmt.Errorf("nothing to compact: no messages in this session yet")
	}
	summary, run, err := compactSessionRun(ctx, loop.Client, loop.Config, loop.Session, loop.systemPrompt(), loop.allTools())
	loop.emitCompact(run, "manual", err != nil)
	if err != nil {
		return "", err
	}
	loop.Compaction.CompactionCount++
	contMsg := GetContinuationMessage(summary)
	loop.Session.Messages = append([]api.Message{contMsg}, loop.Session.Messages...)
	loop.ledgerShift(run.Cut)
	loop.Compaction.LastInputTokens = 0
	return summary, nil
}

// checkpoint saves the session as the conversation goes: after the user's
// message and after every step, so a crash - the terminal gone with the X server, a kill - loses at
// most the step in progress. Only a loop with a session directory saves. A failed save is said
// once, in the turn's own output, and the conversation goes on.
func (loop *ConversationLoop) checkpoint(events chan<- TurnEvent) {
	if loop.Config == nil || loop.Config.SessionDir == "" || loop.Session == nil {
		return
	}
	err := loop.SaveCurrentSession()
	if err != nil && !loop.saveFailed {
		loop.saveFailed = true
		events <- TurnEvent{Type: TurnEventWarning, Text: fmt.Sprintf("session not saved: %v - it's still in memory; /session save to try again", err)}
	}
	if err == nil {
		loop.saveFailed = false
	}
}
