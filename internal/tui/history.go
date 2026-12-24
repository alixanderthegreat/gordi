package tui

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
)

// maxHistoryEntries is how many inputs ↑/↓ can reach.
const maxHistoryEntries = 500

// maxHistoryLine bounds one line of the history file.
const maxHistoryLine = 1 << 20

// inputHistory is what ↑/↓ step through in the input box, oldest first. With a path, it is kept
// in a file across restarts: one JSON string per line, so an entry may hold newlines.
type inputHistory struct {
	entries    []string
	path       string // "" keeps it in memory only
	pos        int    // the entry shown while navigating
	navigating bool
	draft      string // what was typed before navigation began
}

// newInputHistory makes a history kept in memory only.
func newInputHistory() *inputHistory { return &inputHistory{} }

// historyPath is the history file for a session directory: input_history.jsonl in its parent.
func historyPath(sessionDir string) string {
	if sessionDir == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(sessionDir), "input_history.jsonl")
}

// loadInputHistory makes a history backed by path, holding the newest entries already there. A
// missing or unreadable file is an empty history. A file grown past twice the cap is cut back
// to what was kept.
func loadInputHistory(path string) *inputHistory {
	h := &inputHistory{path: path}
	f, err := os.Open(path)
	if err != nil {
		return h
	}
	var all []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), maxHistoryLine)
	for sc.Scan() {
		var s string
		if json.Unmarshal(sc.Bytes(), &s) == nil && s != "" {
			all = append(all, s)
		}
	}
	f.Close()

	h.entries = all
	if len(all) > maxHistoryEntries {
		h.entries = append([]string(nil), all[len(all)-maxHistoryEntries:]...)
	}
	if len(all) > 2*maxHistoryEntries {
		h.rewrite()
	}
	return h
}

// rewrite replaces the file with the entries held, through a temporary file and a rename.
func (h *inputHistory) rewrite() {
	tmp := h.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	w := bufio.NewWriter(f)
	for _, e := range h.entries {
		b, _ := json.Marshal(e)
		w.Write(b)
		w.WriteByte('\n')
	}
	err = w.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, h.path)
	}
	if err != nil {
		os.Remove(tmp)
	}
}

// Push adds s as the newest entry, unless it is empty or repeats the newest, and ends any
// navigation. A file-backed history appends it to its file as well.
func (h *inputHistory) Push(s string) {
	h.navigating = false
	if s == "" || (len(h.entries) > 0 && h.entries[len(h.entries)-1] == s) {
		return
	}
	h.entries = append(h.entries, s)
	if len(h.entries) > maxHistoryEntries {
		h.entries = h.entries[len(h.entries)-maxHistoryEntries:]
	}
	h.appendToFile(s)
}

// appendToFile writes one entry to the end of the history file. Failures are dropped: history
// is a convenience, never worth interrupting the session for.
func (h *inputHistory) appendToFile(s string) {
	if h.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(s)
	if len(b) >= maxHistoryLine {
		return // a line loading can't read would hide every one after it
	}
	f.Write(append(b, '\n'))
}

// Prev steps one entry older and returns it. The first step saves current as the draft and
// shows the newest entry; at the oldest it stays there. With no entries it returns current.
func (h *inputHistory) Prev(current string) string {
	if len(h.entries) == 0 {
		return current
	}
	if !h.navigating {
		h.navigating = true
		h.draft = current
		h.pos = len(h.entries) - 1
	} else if h.pos > 0 {
		h.pos--
	}
	return h.entries[h.pos]
}

// Next steps one entry newer and returns it; past the newest, navigation ends and the draft
// comes back. When not navigating it returns "".
func (h *inputHistory) Next() string {
	if !h.navigating {
		return ""
	}
	if h.pos < len(h.entries)-1 {
		h.pos++
		return h.entries[h.pos]
	}
	h.navigating = false
	return h.draft
}

// Navigating says whether ↑/↓ are stepping through the history.
func (h *inputHistory) Navigating() bool { return h.navigating }

// Reset ends navigation and forgets the draft.
func (h *inputHistory) Reset() {
	h.navigating = false
	h.draft = ""
}
