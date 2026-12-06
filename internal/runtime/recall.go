package runtime

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/live"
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

// newSearcher is the search box's Recaller: the library at the same address recall would use,
// whether or not recall is on - a search is asked for. nil when no address can be worked out.
func newSearcher(cfg *Config, workDir string) *recall.Recaller {
	if cfg == nil {
		return nil
	}
	url := recall.LibraryURL(cfg.LibraryURL, cfg.BaseURL)
	if url == "" {
		return nil
	}
	return recall.New(url, workDir)
}

// Search looks query up in the library for the search box (greatproject #1625): code in every
// repository, other sessions, the books and notes. What it finds goes with the next message, in
// place of that turn's automatic card, so the model reads what was shown. A later search
// replaces an earlier one that wasn't sent yet.
func (loop *ConversationLoop) Search(ctx context.Context, query string) recall.Result {
	if loop.Searcher == nil {
		return recall.Result{Err: errNoLibrary}
	}
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	s := *loop.Searcher // a copy: a search may run while a turn's lookup does
	s.Exclude = LibrarySessionID(session)
	trail, _ := loop.Journal.Trail(query, trailSteps) // your own trail first; a busy journal is no trail
	liveHits := make(chan []live.Hit, 1)
	go func() { // what's true now, asked beside the library; whatever isn't back in time isn't shown
		hits, _ := loop.Gitea.Search(ctx, query)
		liveHits <- hits
	}()
	res := s.Search(ctx, query)
	lh := <-liveHits
	res.Text = withLive(res.Text, query, lh)
	for _, h := range lh {
		res.Hits = append(res.Hits, recall.Hit{ID: h.ID})
	}
	res.Text = withTrail(res.Text, query, trail)
	res.View = searchView(res.View, query, trail, lh)
	now := time.Now()
	e := recall.EntryOf(now, session, s.Repo, query, res)
	e.Search = true
	_ = recall.Append(loop.RecallLedger, e)
	_ = loop.Journal.RecordSearch(journal.Search{At: now, Session: session, Query: query, Hits: hitIDs(res)})
	loop.searchMu.Lock()
	loop.searched = res
	loop.searchMu.Unlock()
	return res
}

// searchView adds your trail and the live work to a search's screen view (recall.View): your own words
// first, then open work ahead of closed.
func searchView(v recall.View, query string, trail []journal.Step, lh []live.Hit) recall.View {
	v.Query = strings.Join(strings.Fields(query), " ")
	for _, s := range trail {
		text := strings.Join(strings.Fields(s.Text), " ")
		if r := []rune(text); len(r) > 160 {
			text = string(r[:160]) + "…"
		}
		v.Trail = append(v.Trail, recall.Item{When: s.At.Local().Format("01-02"), Verb: trailVerb(s.Kind), Summary: text})
	}
	for _, h := range lh {
		kind, ref, _ := strings.Cut(h.ID, ":")
		if kind == "pull" {
			kind = "PR"
		}
		v.Work = append(v.Work, recall.Item{Where: ref, Name: kind, Summary: strings.Join(strings.Fields(h.Title), " "),
			State: h.State, When: h.Updated.Local().Format("2006-01-02")})
	}
	v.SortWork()
	return v
}

// trailVerb is what you did, as your trail says it.
func trailVerb(kind string) string {
	switch kind {
	case journal.LabelTurn:
		return "you said"
	case journal.LabelTold:
		return "you told the library"
	case journal.LabelWrote:
		return "you wrote"
	case journal.LabelUntold:
		return "you took out of the library"
	case journal.LabelPrivate:
		return "you noted, privately"
	}
	return "you searched"
}

// trailSteps is how many of your own past searches and turns a search shows.
const trailSteps = 3

// hitIDs is the IDs of the hits on res's card.
func hitIDs(res recall.Result) []string {
	out := make([]string, 0, len(res.Hits))
	for _, h := range res.Hits {
		out = append(out, h.ID)
	}
	return out
}

// withTrail puts your own trail - what you searched and said before on this, and what came up -
// ahead of the library's hits on a search's card.
func withTrail(card, query string, steps []journal.Step) string {
	if len(steps) == 0 {
		return card
	}
	var b strings.Builder
	b.WriteString("## Your trail\n\n")
	for _, s := range steps {
		verb := trailVerb(s.Kind)
		text := strings.Join(strings.Fields(s.Text), " ")
		if r := []rune(text); len(r) > 160 {
			text = string(r[:160]) + "…"
		}
		fmt.Fprintf(&b, "- %s, %s: %s\n", s.At.Local().Format("2006-01-02"), verb, text)
		if len(s.Hits) > 0 {
			hits := s.Hits
			if len(hits) > 4 {
				hits = hits[:4]
			}
			fmt.Fprintf(&b, "  led to: %s\n", strings.Join(hits, ", "))
		}
	}
	trail := strings.TrimRight(b.String(), "\n")
	if card == "" {
		return "# Search\n\nYour own trail for the search \"" + strings.Join(strings.Fields(query), " ") + "\"; the library found nothing.\n\n" + trail
	}
	head, rest, _ := strings.Cut(card, "\n\n## ")
	return head + "\n\n" + trail + "\n\n## " + rest
}

// withLive puts what's true right now - the issues and pull requests the search names - ahead of the
// library's hits on a search's card.
func withLive(card, query string, hits []live.Hit) string {
	if len(hits) == 0 {
		return card
	}
	var b strings.Builder
	b.WriteString("## Live\n\n")
	for _, h := range hits {
		kind, ref, _ := strings.Cut(h.ID, ":")
		if kind == "pull" {
			kind = "PR"
		}
		fmt.Fprintf(&b, "- %s %s, %s: %s (updated %s)\n", ref, kind, h.State, strings.Join(strings.Fields(h.Title), " "), h.Updated.Local().Format("2006-01-02"))
	}
	section := strings.TrimRight(b.String(), "\n")
	if card == "" {
		return "# Search\n\nThe live results for the search \"" + strings.Join(strings.Fields(query), " ") + "\"; the library found nothing.\n\n" + section
	}
	head, rest, _ := strings.Cut(card, "\n\n## ")
	return head + "\n\n" + section + "\n\n## " + rest
}

// takeSearched is the search waiting for the next message, once.
func (loop *ConversationLoop) takeSearched() recall.Result {
	loop.searchMu.Lock()
	defer loop.searchMu.Unlock()
	r := loop.searched
	loop.searched = recall.Result{}
	return r
}

var errNoLibrary = errors.New("no library to search: set library_url, or a base_url on the library's host")

// gordiJournal is the journal in the state directory, or nil without a home.
func gordiJournal() *journal.Journal {
	dir := paths.StateDir()
	if dir == "" {
		return nil
	}
	return journal.New(filepath.Join(dir, journal.DirName))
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
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	if s := loop.takeSearched(); s.Text != "" {
		// What the search box found, and the person saw, is this turn's card.
		loop.recalled = s
		loop.lastRecall = recallStats{CodeHits: s.CodeHits, SessionHits: s.SessionHits, ShelfHits: s.ShelfHits, Tokens: len(s.Text) / charsPerToken, Elapsed: s.Elapsed, Err: s.Err, Searched: true}
		_ = loop.Journal.RecordTurn(journal.Turn{At: time.Now(), Session: session, Message: userText, Hits: hitIDs(s), Searched: s.Query})
		return
	}
	if loop.Recall == nil {
		_ = loop.Journal.RecordTurn(journal.Turn{At: time.Now(), Session: session, Message: userText})
		return
	}
	loop.Recall.Exclude = LibrarySessionID(session) // this session is in the history already
	loop.recalled = loop.Recall.Card(ctx, userText, loop.lastReplyText())
	_ = recall.Append(loop.RecallLedger, recall.EntryOf(time.Now(), session, loop.Recall.Repo, userText, loop.recalled)) // a ledger that can't be written never holds a turn up
	_ = loop.Journal.RecordTurn(journal.Turn{At: time.Now(), Session: session, Message: userText, Query: loop.recalled.Query, Hits: hitIDs(loop.recalled)})
	loop.lastRecall = recallStats{CodeHits: loop.recalled.CodeHits, SessionHits: loop.recalled.SessionHits, Tokens: len(loop.recalled.Text) / charsPerToken, Elapsed: loop.recalled.Elapsed, Err: loop.recalled.Err, Nothing: loop.recalled.Query == ""}
}

// LibrarySessionID is how the library names a Gordi session once it's synced: "claw-code-go:" and
// the session's ID, the name Gordi's sessions were first synced under.
func LibrarySessionID(id string) string {
	if id == "" {
		return ""
	}
	return "claw-code-go:" + id
}

// LastReply is the text of the model's last reply: what the input's palette offers commands from.
func (loop *ConversationLoop) LastReply() string { return loop.lastReplyText() }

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
	ShelfHits                     int // books and notes: a search's only
	Elapsed                       time.Duration
	Err                           error
	Nothing                       bool // the message had nothing to look up, so nothing was asked
	Searched                      bool // the card was the search box's
}

// takeRecall is the prepared card's text, once: a later message without a fresh lookup gets none.
func (loop *ConversationLoop) takeRecall() string {
	t := loop.recalled.Text
	loop.recalled.Text = ""
	return t
}

// recallPart is the cue card's line for recall: off, or what the last lookup found.
func (loop *ConversationLoop) recallPart() CardPart {
	if r := loop.lastRecall; r.Searched {
		return CardPart{"recall", r.Tokens, fmt.Sprintf("your search: %s, %s and %s, sent with the last message", plural(r.CodeHits, "code hit"), plural(r.SessionHits, "session hit"), plural(r.ShelfHits, "book or note hit"))}
	}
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
