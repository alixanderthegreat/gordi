package runtime

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/paths"
	"github.com/alixanderthegreat/gordi/internal/recall"
)

// recall.go: the recall part of the cue card (#32). With recall on, each message you send is
// first looked up in the library - code in the repositories it indexes, what was said in other
// sessions - and the hits go ahead of it, after the per-turn context. A short message is looked
// up with the end of the reply it answers; one with nothing to look up gets no card. They sit at the end of the prompt, so the
// cached prefix (system prompt, history) is unchanged: only the card and the message are new.
// Off, nothing is asked and nothing is added.

// newRecaller is the loop's Recaller, or nil when recall is off ("recall" in config.json, or
// GORDI_RECALL) or no library address can be worked out (library_url or GORDI_LIBRARY_URL, else
// base_url's host with /library).
func newRecaller(cfg *Config, workDir string) *recall.Recaller {
	if cfg == nil || !cfg.Recall {
		return nil
	}
	url := recall.LibraryURL(cfg.LibraryURL, cfg.BaseURL)
	if url == "" {
		return nil
	}
	return recall.New(url, workDir)
}

// recallLedger is where each lookup is written down (recall.LedgerName in the state directory), or
// "" when there's no home to put it in.
func recallLedger() string {
	dir := paths.StateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, recall.LedgerName)
}

// prepareRecall looks userText up, keeping the result for appendUserMessage and the cue card.
func (loop *ConversationLoop) prepareRecall(ctx context.Context, userText string) {
	loop.recalled = recall.Result{}
	if loop.Recall == nil {
		return
	}
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
		loop.Recall.Exclude = LibrarySessionID(session) // this session is in the history already
	}
	loop.recalled = loop.Recall.Card(ctx, userText, loop.lastReplyText())
	_ = recall.Append(loop.RecallLedger, recall.EntryOf(time.Now(), session, loop.Recall.Repo, userText, loop.recalled)) // a ledger that can't be written never holds a turn up
	loop.lastRecall = recallStats{loop.recalled.CodeHits, loop.recalled.SessionHits, len(loop.recalled.Text) / charsPerToken, loop.recalled.Elapsed, loop.recalled.Err, loop.recalled.Query == ""}
}

// LibrarySessionID is how the library names a Gordi session once it's synced: "claw-code-go:" and
// the session's ID, the name Gordi's sessions were first synced under.
func LibrarySessionID(id string) string {
	if id == "" {
		return ""
	}
	return "claw-code-go:" + id
}

// lastReplyText is the text of the model's last reply, what the next message answers; empty at
// the start of a session.
func (loop *ConversationLoop) lastReplyText() string {
	if loop.Session == nil {
		return ""
	}
	for i := len(loop.Session.Messages) - 1; i >= 0; i-- {
		m := loop.Session.Messages[i]
		if m.Role != "assistant" {
			continue
		}
		var texts []string
		for _, b := range m.Content {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				texts = append(texts, b.Text)
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}
	return ""
}

// recallStats is the last lookup's accounting, for the cue card and gordi_card.
type recallStats struct {
	CodeHits, SessionHits, Tokens int
	Elapsed                       time.Duration
	Err                           error
	Nothing                       bool // the message had nothing to look up, so nothing was asked
}

// takeRecall is the prepared card's text, once: a later message without a fresh lookup gets none.
func (loop *ConversationLoop) takeRecall() string {
	t := loop.recalled.Text
	loop.recalled.Text = ""
	return t
}

// recallPart is the cue card's line for recall: off, or what the last lookup found.
func (loop *ConversationLoop) recallPart() CardPart {
	if loop.Recall == nil {
		return CardPart{"recall", 0, "off (GORDI_RECALL=1 turns it on)"}
	}
	r := loop.lastRecall
	if r.Nothing && r.Err == nil {
		return CardPart{"recall", 0, "nothing to look up in the last message"}
	}
	detail := fmt.Sprintf("%s and %s for the last message, in %d ms", plural(r.CodeHits, "code hit"), plural(r.SessionHits, "session hit"), r.Elapsed.Milliseconds())
	if r.Err != nil {
		detail += "; the library answered in part or not at all"
	}
	return CardPart{"recall", r.Tokens, detail}
}
