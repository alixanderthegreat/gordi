package runtime

// loopcatch.go: a reply that goes round in a loop is stopped while it streams, and written down
// for the loop-miner (greatproject #1458, #1522).
//
// Loops mostly happen in the model's reasoning, which gordi shows live but never keeps, so the
// stream is the only place to catch one whole. A caught loop is stopped, written to the loops
// folder as one record, and handled like a failed call: nothing from it is kept, and the model
// hears why.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// A loop is Antidoom's: a section of loopMinLen or more bytes, back to back loopMinRepeats or more
// times. Periods longer than loopMaxPeriod aren't looked for, and the check runs each time another
// loopCheckEvery bytes have streamed.
const (
	loopMinLen     = 60
	loopMinRepeats = 4
	loopMaxPeriod  = 4096
	loopCheckEvery = 256
	// rulerPeriod: a tail that repeats every rulerPeriod bytes or fewer is a ruler line, dots or
	// padding ("─────", ". . ."), not a loop.
	rulerPeriod = 4
)

// tailPeriod is the shortest period p in [minLen, maxPeriod] such that text's last repeats×p
// bytes run back to back with period p, or 0 when there is none.
func tailPeriod(text string, minLen, repeats, maxPeriod int) int {
	n := len(text)
	for p := minLen; p <= maxPeriod && p*repeats <= n; p++ {
		lo := n - repeats*p
		i := n - 1
		for i-p >= lo && text[i] == text[i-p] {
			i--
		}
		if i-p < lo {
			return p
		}
	}
	return 0
}

// endsInLoop reports whether text ends in a loop at Antidoom's definition, leaving out ruler lines.
// A loop that numbers its passes ("90. ... 96. ... 102.") is never repeated byte for byte, so the
// text is also read with each run of digits as one 0 (greatproject #1458).
func endsInLoop(text string) bool {
	return endsInExactLoop(text) || endsInExactLoop(collapseDigits(text))
}

// collapseDigits is text with each run of ASCII digits replaced by a single 0.
func collapseDigits(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	inRun := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= '0' && c <= '9' {
			if !inRun {
				b.WriteByte('0')
			}
			inRun = true
			continue
		}
		inRun = false
		b.WriteByte(c)
	}
	return b.String()
}

func endsInExactLoop(text string) bool {
	p := tailPeriod(text, loopMinLen, loopMinRepeats, loopMaxPeriod)
	if p == 0 {
		return false
	}
	return tailPeriod(text[len(text)-loopMinRepeats*p:], 1, loopMinRepeats*p/rulerPeriod, rulerPeriod) == 0
}

// loopCatcher watches a streaming reply, reasoning included, in the model's own markup.
type loopCatcher struct {
	reply     strings.Builder
	checkedAt int
	thinking  bool
}

// think and say add streamed reasoning and text; they report whether the reply now ends in a loop.
func (c *loopCatcher) think(s string) bool {
	if !c.thinking {
		c.reply.WriteString("<think>\n")
		c.thinking = true
	}
	c.reply.WriteString(s)
	return c.check()
}

func (c *loopCatcher) say(s string) bool {
	c.endThinking()
	c.reply.WriteString(s)
	return c.check()
}

func (c *loopCatcher) endThinking() {
	if c.thinking {
		c.reply.WriteString("\n</think>\n\n")
		c.thinking = false
	}
}

func (c *loopCatcher) check() bool {
	if c.reply.Len()-c.checkedAt < loopCheckEvery {
		return false
	}
	c.checkedAt = c.reply.Len()
	return endsInLoop(c.reply.String())
}

// loopHint is the model's note after a loop was stopped. A loop is often a search for something
// that isn't there (#1458), so the note says that's an answer too.
const loopHint = "[Your last response went round in a loop, repeating the same passage, so it was stopped and nothing from it was kept or run. " +
	"Don't go over the same ground again. If what you were looking for isn't there, say so plainly: that is an answer. Otherwise take one concrete step.]"

// loopStoppedNote stands in the history for the reply that was stopped.
const loopStoppedNote = "[This response went round in a loop and was stopped.]"

// loopRecord is one caught loop as the loop-miner reads it: training-platform's mine.Record.
type loopRecord struct {
	Source string          `json:"source"` // names only, never content
	Model  string          `json:"model"`
	At     time.Time       `json:"at"`
	Prompt []recordMessage `json:"prompt"`
	Reply  string          `json:"reply"`
}

type recordMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// recordPrompt is req as plain role/content messages: the system prompt first; a tool call as
// <tool_call> JSON in its assistant message; each tool result as a "tool" message of its own.
func recordPrompt(req api.CreateMessageRequest) []recordMessage {
	var out []recordMessage
	if req.System != "" {
		out = append(out, recordMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		var said []string
		var results []recordMessage
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				said = append(said, b.Text)
			case "tool_use":
				args, _ := json.Marshal(map[string]any{"name": b.Name, "arguments": b.Input})
				said = append(said, "<tool_call>\n"+string(args)+"\n</tool_call>")
			case "tool_result":
				var text []string
				for _, c := range b.Content {
					if c.Type == "text" {
						text = append(text, c.Text)
					}
				}
				results = append(results, recordMessage{Role: "tool", Content: strings.Join(text, "\n")})
			case "image":
				said = append(said, "[image]")
			case "video":
				said = append(said, "[video]")
			}
		}
		if len(said) > 0 {
			out = append(out, recordMessage{Role: m.Role, Content: strings.Join(said, "\n")})
		}
		out = append(out, results...)
	}
	return out
}

// writeLoopRecord writes r to a new file in dir, mode 0600, in a folder made 0700, and returns its path.
func writeLoopRecord(dir string, r loopRecord) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, r.At.UTC().Format("20060102T150405")+"-*.json") // 0600
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// recordLoop writes the caught loop down, when there is a loops folder; a failure is a note, never
// the turn's end.
func (loop *ConversationLoop) recordLoop(events chan<- TurnEvent, req api.CreateMessageRequest, reply string) {
	if loop.Config == nil || loop.Config.LoopDir == "" {
		return
	}
	id := "unsaved"
	if loop.Session != nil {
		id = loop.Session.ID
	}
	r := loopRecord{
		Source: fmt.Sprintf("gordi:%s#%d", id, len(req.Messages)),
		Model:  req.Model,
		At:     loop.clock().UTC(),
		Prompt: recordPrompt(req),
		Reply:  reply,
	}
	if _, err := writeLoopRecord(loop.Config.LoopDir, r); err != nil {
		events <- TurnEvent{Type: TurnEventNote, Text: "couldn't write the loop down: " + err.Error()}
	}
}

// stoppedLoop handles a reply stopped for looping: written down, counted, kept out of the history
// but for a note, and retried with the model told why, as a failed call is.
func (loop *ConversationLoop) stoppedLoop(events chan<- TurnEvent, req api.CreateMessageRequest, turn turnStream, start time.Time, invalidStreak *int) (response, error) {
	loop.stats.loopsCaught++
	loop.recordLoop(events, req, turn.reply)
	loop.emitRun(start, turn.firstOut, turn.usage, turn.inputTokens, turn.cachedTokens, "loop", "loop", 0, countImages(req.Messages))
	events <- TurnEvent{Type: TurnEventNote, Text: "the reply went round in a loop: stopped it, and told the model"}

	*invalidStreak++
	if *invalidStreak > maxKronkRetries {
		err := fmt.Errorf("the model's reply failed %d times in a row (the last went round in a loop)", *invalidStreak)
		loop.Trajectory.System("gave_up", err.Error())
		events <- TurnEvent{Type: TurnEventError, Err: err}
		return response{}, nil
	}
	loop.Trajectory.System("to_model", loopHint)
	loop.Session.Messages = append(loop.Session.Messages,
		api.Message{Role: "assistant", Content: []api.ContentBlock{{Type: "text", Text: loopStoppedNote}}},
		api.Message{Role: "user", Content: []api.ContentBlock{{Type: "text", Text: loopHint}}},
	)
	return response{stop: stopRetry, in: turn.inputTokens, cached: turn.cachedTokens}, nil
}
