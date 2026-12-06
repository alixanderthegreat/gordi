package recall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// The ledger: one line a lookup, on this machine only, saying what the card held - the hits by ID
// and score, not their text - so what recall put in front of the model can be scored afterwards
// against what the turn turned out to need (greatproject #1623). The client's telemetry takes only
// numbers and short names, so the IDs can't go there.

// LedgerName is the ledger's file name in Gordi's state directory.
const LedgerName = "recall.jsonl"

// Entry is one lookup in the ledger.
type Entry struct {
	At      time.Time `json:"at"`
	Session string    `json:"session,omitempty"` // the Gordi session the message was sent in
	Repo    string    `json:"repo,omitempty"`    // the repository the work was in
	Message string    `json:"message"`           // what was sent
	Query   string    `json:"query,omitempty"`   // what was searched for; empty: nothing to look up
	Hits    []Hit     `json:"hits,omitempty"`
	Chars   int       `json:"chars"` // the card's length
	MS      int64     `json:"ms"`
	Failed  bool      `json:"failed,omitempty"` // the library answered in part or not at all
	Search  bool      `json:"search,omitempty"` // asked for in the search box, not looked up for a message
}

// EntryOf is res, the lookup for message, as a ledger line.
func EntryOf(at time.Time, session, repo, message string, res Result) Entry {
	return Entry{At: at.UTC(), Session: session, Repo: repo, Message: message, Query: res.Query, Hits: res.Hits,
		Chars: len(res.Text), MS: res.Elapsed.Milliseconds(), Failed: res.Err != nil}
}

// Append adds e to the ledger at path, making its folder if need be; readable by its owner only,
// since the query is the operator's own words.
func Append(path string, e Entry) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(append(line, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
