package runtime

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// Session is one conversation, saved as DIR/ID.json.
type Session struct {
	ID        string        `json:"id"`
	Messages  []api.Message `json:"messages"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`

	// Compaction state, kept by compactsession.go.
	CompactionSummary  string   `json:"compaction_summary,omitempty"`
	CompactionSections []string `json:"compaction_sections,omitempty"`
	CompactionFacts    []string `json:"compaction_facts,omitempty"`
	CompactionCount    int      `json:"compaction_count,omitempty"`
	// CompactionLedger is the notes on each turn since the last compaction (ledger.go), guarded by
	// ledgerMu.
	CompactionLedger []LedgerNote `json:"compaction_ledger,omitempty"`

	// ReasoningMode is unused: kept so session files that carry it still load and keep it.
	ReasoningMode string `json:"reasoning_mode,omitempty"`

	// Usage totals, kept so they survive a resume.
	TotalInputTokens  int `json:"total_input_tokens,omitempty"`
	TotalOutputTokens int `json:"total_output_tokens,omitempty"`
	TotalCachedTokens int `json:"total_cached_tokens,omitempty"`
	TotalTurns        int `json:"total_turns,omitempty"`
}

// SessionMeta summarizes a saved session for a listing.
type SessionMeta struct {
	ID                string
	UpdatedAt         time.Time
	MessageCount      int
	TotalInputTokens  int
	TotalOutputTokens int
	TotalTurns        int
}

// NewSession starts an empty session with an ID of its own.
func NewSession() *Session {
	now := time.Now()
	return &Session{
		ID:        sessionID(now),
		Messages:  []api.Message{},
		CreatedAt: now,
		UpdatedAt: now,
	}
}

// sessionID names a session after when it began, to the millisecond, in nanoseconds; the digits below that are
// random. The time alone isn't enough: Windows' clock moves in steps, so two gordis started together read the
// same one, and the second's file replaced the first's.
func sessionID(now time.Time) string {
	const ms = int64(time.Millisecond)
	return fmt.Sprintf("session-%d", now.UnixNano()/ms*ms+rand.Int64N(ms))
}

// writeFile writes data to f; tests swap it to make a write fail.
var writeFile = func(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return err
}

// saveMu serializes saves: a turn's checkpoint and a manual save can come at once.
var saveMu sync.Mutex

// SaveSession writes s to DIR/ID.json atomically, after bumping its UpdatedAt.
func SaveSession(dir string, s *Session) error {
	saveMu.Lock()
	defer saveMu.Unlock()

	// Sessions are whole conversations: only the operator's account reads them. MkdirAll leaves
	// an existing folder's mode alone, so an older 0755 folder is tightened here.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create session dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("create session dir: %w", err)
	}
	s.UpdatedAt = time.Now()
	ledgerMu.Lock() // a suggestion's notes may be arriving
	data, err := json.MarshalIndent(s, "", "  ")
	ledgerMu.Unlock()
	if err != nil {
		return fmt.Errorf("marshal session: %w", err)
	}
	if err := replaceFile(dir, s.ID+".json", data); err != nil {
		return fmt.Errorf("write session: %w", err)
	}
	return nil
}

// replaceFile writes data to a temp file beside DIR/name, then renames it over the target, so
// the target always holds either the old content or the new, whole. On failure the temp file
// is removed and the target is untouched.
func replaceFile(dir, name string, data []byte) (err error) {
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	open := true
	defer func() {
		if err == nil {
			return
		}
		if open {
			tmp.Close()
		}
		os.Remove(tmpPath)
	}()

	if err = writeFile(tmp, data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	open = false
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(dir, name))
}

// LoadSession reads DIR/ID.json.
func LoadSession(dir, id string) (*Session, error) {
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		return nil, fmt.Errorf("read session %s: %w", id, err)
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("decode session %s: %w", id, err)
	}
	return &s, nil
}

// ListSessions returns the IDs of the sessions saved in dir, in directory order. A missing
// dir holds none.
func ListSessions(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	ids := []string{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if id, ok := strings.CutSuffix(e.Name(), ".json"); ok {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// ListSessionsWithMeta summarizes the sessions in dir that load, newest first.
func ListSessionsWithMeta(dir string) ([]SessionMeta, error) {
	ids, err := ListSessions(dir)
	if err != nil {
		return nil, err
	}
	metas := make([]SessionMeta, 0, len(ids))
	for _, id := range ids {
		s, err := LoadSession(dir, id)
		if err != nil {
			continue
		}
		metas = append(metas, SessionMeta{
			ID:                s.ID,
			UpdatedAt:         s.UpdatedAt,
			MessageCount:      len(s.Messages),
			TotalInputTokens:  s.TotalInputTokens,
			TotalOutputTokens: s.TotalOutputTokens,
			TotalTurns:        s.TotalTurns,
		})
	}
	sort.SliceStable(metas, func(i, j int) bool { return metas[i].UpdatedAt.After(metas[j].UpdatedAt) })
	return metas, nil
}
