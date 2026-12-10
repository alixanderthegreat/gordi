package runtime

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// ledger.go: the compaction ledger (greatproject #1913). A compaction asked the model to read the whole
// history and write its summary in one go, and a thinking model spent most of a minute on it. The
// next-message suggestion already reads the whole conversation after every turn, from the server's cache
// and read-only on it; with compaction_ledger on, the same request also writes a few lines on what the
// turn did. The session keeps them, and a compaction whose history they cover asks only for those
// notes merged into the summary: a short write instead of a long read-and-write. Without full notes,
// or when the merge fails, compaction runs as before.

// LedgerNote is what one turn did, in the suggestion's words: the messages From up to Through
// (Session.Messages indices, Through exclusive), as they stood after Epoch compactions.
type LedgerNote struct {
	Epoch   int    `json:"epoch"`
	From    int    `json:"from"`
	Through int    `json:"through"`
	Notes   string `json:"notes"`
}

// LedgerMark is the span of the turn a suggestion is asked about, taken when its messages are copied.
// The zero mark asks for no notes.
type LedgerMark struct {
	Epoch, From, Through int
	session              *Session // the session asked about: a loaded one may replace it meanwhile
	ok                   bool
}

// ledgerMu guards every session's ledger: notes arrive from the suggestion's goroutine while a turn
// may be compacting or saving.
var ledgerMu sync.Mutex

// ledgerMaxNotes bounds a session's ledger: a compaction consumes it, so this only matters when
// compaction is off.
const ledgerMaxNotes = 400

// ledgerNoteMax bounds one note: the ask is for up to 6 short lines.
const (
	ledgerNoteLines = 8
	ledgerLineMax   = 300
)

// LedgerMark is the span of the turn that just ended, for SuggestNextWithNotes: from its first message
// to the end of messages, the copy taken for the suggestion. No mark when the ledger is off, or the
// turn's start isn't known (a session just loaded).
func (loop *ConversationLoop) LedgerMark(messages []api.Message) LedgerMark {
	if loop.Config == nil || !loop.Config.CompactionLedger || loop.Session == nil || !loop.ledgerTurn.ok {
		return LedgerMark{}
	}
	ledgerMu.Lock()
	epoch := loop.Session.CompactionCount
	ledgerMu.Unlock()
	t := loop.ledgerTurn
	if t.epoch != epoch || t.from >= len(messages) {
		return LedgerMark{}
	}
	return LedgerMark{Epoch: epoch, From: t.from, Through: len(messages), session: loop.Session, ok: true}
}

// ledgerTurnStart is where the turn under way began, kept until its suggestion is asked.
type ledgerTurnStart struct {
	epoch, from int
	ok          bool
}

// markTurnStart records where this turn began: the user's message, which may have joined the one
// before it (appendToUserTurn).
func (loop *ConversationLoop) markTurnStart(before int) {
	from := before
	if len(loop.Session.Messages) == before && before > 0 {
		from = before - 1
	}
	ledgerMu.Lock()
	epoch := loop.Session.CompactionCount
	ledgerMu.Unlock()
	loop.ledgerTurn = ledgerTurnStart{epoch: epoch, from: from, ok: true}
}

// addLedgerNote keeps notes for mark's span; notes from before the last compaction, or for no span,
// are dropped. A second note for the same turn replaces the first.
//
// Empty notes are kept too: the turn was asked about and answered whole, so it is covered, with
// nothing of its own to merge. Without them one turn the model wrote no notes for left a gap, and a
// gap sent every compaction down the slow path (greatproject #1945).
func (s *Session) addLedgerNote(mark LedgerMark, notes string) {
	if !mark.ok || mark.Through <= mark.From {
		return
	}
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	if mark.Epoch != s.CompactionCount {
		return
	}
	n := LedgerNote{Epoch: mark.Epoch, From: mark.From, Through: mark.Through, Notes: notes}
	kept := s.CompactionLedger[:0:0]
	for _, e := range s.CompactionLedger {
		if e.From != n.From {
			kept = append(kept, e)
		}
	}
	kept = append(kept, n)
	sort.SliceStable(kept, func(i, j int) bool { return kept[i].From < kept[j].From })
	if len(kept) > ledgerMaxNotes {
		kept = kept[len(kept)-ledgerMaxNotes:]
	}
	s.CompactionLedger = kept
}

// ledgerCovering is the notes that cover messages start up to cut with no gap, oldest first; ok is
// false when a message in that range has no note.
func (s *Session) ledgerCovering(start, cut int) (notes []string, ok bool) {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	if cut <= start {
		return nil, false
	}
	pos := start
	for _, e := range s.CompactionLedger {
		if e.Epoch != s.CompactionCount || e.Through <= pos {
			continue
		}
		if e.From > pos {
			return nil, false // a turn with no note
		}
		if strings.TrimSpace(e.Notes) != "" {
			notes = append(notes, e.Notes)
		}
		pos = e.Through
		if pos >= cut {
			return notes, true
		}
	}
	return nil, false
}

// ledgerAfterCompaction counts the compaction and keeps the notes for the messages it kept, renumbered
// for the history it leaves: the first cut messages gone, and a continuation message put first.
func (s *Session) ledgerAfterCompaction(cut int) {
	ledgerMu.Lock()
	defer ledgerMu.Unlock()
	s.CompactionCount++
	var kept []LedgerNote
	for _, e := range s.CompactionLedger {
		if e.Epoch != s.CompactionCount-1 || e.Through <= cut {
			continue
		}
		e.Epoch = s.CompactionCount
		e.From = max(e.From-cut, 0) + 1
		e.Through = e.Through - cut + 1
		kept = append(kept, e)
	}
	s.CompactionLedger = kept
}

// ledgerShift moves the start of the turn under way past a compaction made in it, as
// ledgerAfterCompaction moves the notes.
func (loop *ConversationLoop) ledgerShift(cut int) {
	if !loop.ledgerTurn.ok {
		return
	}
	ledgerMu.Lock()
	epoch := loop.Session.CompactionCount
	ledgerMu.Unlock()
	loop.ledgerTurn = ledgerTurnStart{epoch: epoch, from: max(loop.ledgerTurn.from-cut, 0) + 1, ok: true}
}

// clearLedger forgets every note and the compaction count: a new chat.
func (s *Session) clearLedger() {
	ledgerMu.Lock()
	s.CompactionLedger = nil
	s.CompactionCount = 0
	ledgerMu.Unlock()
}

// ledgerAsk is added to the suggestion's ask when the ledger is on, before its last sentence.
const ledgerAsk = "Last, on a line of its own that says NOTES:, up to 6 short lines starting with \"- \" on what " +
	"happened since the user's last message - files changed, commands run, decisions made, errors met, and what is " +
	"left unfinished - copying paths, names and numbers exactly. They are kept for a later summary. If nothing was " +
	"done, write one line on what was asked or decided. "

// ledgerMaxTokens is the suggestion's cap with notes asked for: room for six short lines more.
const ledgerMaxTokens = suggestMaxTokens + 512

// splitNotes cuts the reply at its NOTES: line: the suggestion before it, the notes after, each line
// trimmed and bounded. The line may be dressed as a heading or in bold ("## Notes", "**NOTES:**") and
// may carry the first note after its colon ("NOTES: - did x"). No NOTES: line, no notes.
func splitNotes(text string) (rest, notes string) {
	text = thinkRE.ReplaceAllString(text, "")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		t := strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "*_#> "))
		head, after, colon := strings.Cut(t, ":")
		head = strings.TrimSpace(strings.Trim(head, "*_ "))
		if !strings.EqualFold(head, "NOTES") || (!colon && t != head) {
			continue
		}
		body := lines[i+1:]
		if first := strings.TrimSpace(strings.Trim(after, "*_ ")); first != "" {
			body = append([]string{first}, body...)
		}
		var out []string
		for _, l := range body {
			l = strings.TrimSpace(l)
			if l == "" {
				continue
			}
			if !strings.HasPrefix(l, "- ") {
				l = "- " + strings.TrimLeft(l, "-*• ")
			}
			if r := []rune(l); len(r) > ledgerLineMax {
				l = string(r[:ledgerLineMax]) + "…"
			}
			out = append(out, l)
			if len(out) == ledgerNoteLines {
				break
			}
		}
		return strings.Join(lines[:i], "\n"), strings.Join(out, "\n")
	}
	return text, ""
}

// ledgerMergeMaxTokens caps the merge: its thinking and a summary of at most 600 words. A merge that
// runs it out is not taken; compaction then runs as before.
const ledgerMergeMaxTokens = 3072

// ledgerMergeInstruction asks for the summary from the notes, in compactInstruction's shape.
func ledgerMergeInstruction(words int, notes []string) string {
	return compactInstructionPrefix + fmt.Sprintf("Notes were taken along the way, one set per turn, oldest first, "+
		"below. Write the summary from them, in at most %d words, to replace the history: merge them, drop "+
		"what a later note undid, and end with the current state of any unfinished work. The conversation "+
		"above is there to settle a doubt, not to read again. If the history begins with a summary of earlier "+
		"history, that summary is kept as it is: don't repeat it. It must be self-contained. ", words) +
		factsRequest + " Reply with plain text only - do not call any tools.]\n\n---NOTES---\n" +
		DefuseReasonTags(strings.Join(notes, "\n")) + "\n---END NOTES---"
}
