package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/alixanderthegreat/gordi/internal/journal"
)

// tell.go: "+", the loop's other half (greatproject #1625). "?" asks the library; "+" tells it.
// What's told goes to the global library - the one every agent and every machine reads - and
// Gordi's own journal records that it was told, so its trail shows it:
//
//	+ some text      a note, titled from its first line, tagged gordi and told
//	+ path/to/x.md   a note, from the file
//	+ path/to/x.txt  a book
//	- a note         takes it out again (Untell), by its name or its title; a private note first
//	* some text      a private note: Gordi's journal alone, never the library (KeepPrivate)
//
// It goes through the library's own client (library_cli), which writes the note into the notes
// repo, commits and pushes it, and has the library index it.

// tellTimeout bounds a tell: the client commits, pushes and asks the library to index.
const tellTimeout = 90 * time.Second

// tellTitleChars is the most of a note's first line its title takes.
const tellTitleChars = 60

// ErrNoLibraryCLI is a tell with no library client to tell through.
var ErrNoLibraryCLI = errors.New(`no library client: set library_cli, or put "library" on PATH`)

// libraryCLI is the client "+" runs, or "" when there's none.
func (loop *ConversationLoop) libraryCLI() string {
	if loop.Config != nil && loop.Config.LibraryCLI != "" {
		return loop.Config.LibraryCLI
	}
	if p, err := exec.LookPath("library"); err == nil {
		return p
	}
	return ""
}

// Tell saves input in the library: a file by its kind, anything else as a note. It returns what
// the client said it did.
func (loop *ConversationLoop) Tell(ctx context.Context, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", errors.New("nothing to tell")
	}
	cli := loop.libraryCLI()
	if cli == "" {
		return "", ErrNoLibraryCLI
	}
	now := loop.clock()
	source := "gordi, " + now.Format("2006-01-02")
	var args []string
	kind, title := "note", tellTitle(input)
	if path, ok := tellFile(input); ok {
		switch strings.ToLower(filepath.Ext(path)) {
		case ".md":
			title = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
			args = []string{"note", "add", title, "-tags", "gordi,told", "-source", source, "-file", path}
		case ".txt":
			kind, title = "book", filepath.Base(path)
			args = []string{"add", path}
		default:
			return "", fmt.Errorf("%s: only .md (a note) and .txt (a book) can be told so far", filepath.Base(path))
		}
	} else {
		args = []string{"note", "add", title, "-tags", "gordi,told", "-source", source, "-body", input}
	}
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, cli, args...).CombinedOutput()
	said := saidLine(string(out))
	if err != nil {
		if said == "" {
			said = err.Error()
		}
		return "", fmt.Errorf("the library didn't take it: %s", said)
	}
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	_ = loop.Journal.RecordTold(journal.Told{At: now, Session: session, Kind: kind, Title: title, Text: input})
	if said == "" {
		said = "saved"
	}
	return said, nil
}

// Untell takes a note out of the library ("-"): by its name or its title, as "+" gave it. The
// client removes the file, commits and pushes the removal, and has the library re-read; git keeps
// the note, so a revert brings it back. The journal records it beside the tells.
func (loop *ConversationLoop) Untell(ctx context.Context, note string) (string, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return "", errors.New("name the note to take out")
	}
	// A private note ("*") first: it never reached the library, so taking it out is the journal's.
	if removed, err := loop.Journal.RemovePrivate(note); err != nil {
		return "", fmt.Errorf("the journal: %w", err)
	} else if removed != "" {
		return "taken out of Gordi's journal: " + removed, nil
	}
	cli := loop.libraryCLI()
	if cli == "" {
		return "", ErrNoLibraryCLI
	}
	ctx, cancel := context.WithTimeout(ctx, tellTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, cli, "note", "rm", note).CombinedOutput()
	said := saidLine(string(out))
	if err != nil {
		if said == "" {
			said = err.Error()
		}
		return "", fmt.Errorf("the library kept it: %s", said)
	}
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	_ = loop.Journal.RecordUntold(loop.clock(), session, note)
	if said == "" {
		said = "removed"
	}
	return said, nil
}

// KeepPrivate keeps a note in Gordi's journal alone ("*", greatproject #1645): never the library,
// so no other agent reads it. Gordi's trail finds it again by its words; "-" takes it out.
func (loop *ConversationLoop) KeepPrivate(note string) (string, error) {
	note = strings.TrimSpace(note)
	if note == "" {
		return "", errors.New("nothing to keep")
	}
	if loop.Journal == nil {
		return "", errors.New("no journal: a private note has nowhere to go")
	}
	session := ""
	if loop.Session != nil {
		session = loop.Session.ID
	}
	if err := loop.Journal.RecordPrivate(loop.clock(), session, note); err != nil {
		return "", err
	}
	return "kept in Gordi's journal, never the library", nil
}

// tellFile is input as a file to tell, when it names one ("~/" for home).
func tellFile(input string) (string, bool) {
	if strings.ContainsAny(input, "\n") {
		return "", false
	}
	p := input
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
		return p, true
	}
	return "", false
}

// tellTitle is a note's title: its first line, cut at a word to tellTitleChars.
func tellTitle(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.Join(strings.Fields(line), " ")
	if utf8.RuneCountInString(line) <= tellTitleChars {
		return line
	}
	r := []rune(line)[:tellTitleChars]
	s := string(r)
	if i := strings.LastIndex(s, " "); i > tellTitleChars/2 {
		s = s[:i]
	}
	return strings.TrimRight(s, " ,.;:") + "…"
}

// saidLine is what the client says it did: its "NAME: written, committed, pushed, indexed" line
// (or "removed", or a book's "added"), else its last line. The client may print more after it, such
// as the notes linked to but not written yet, which isn't what this tell did.
func saidLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		for _, did := range []string{": written, committed", ": removed, committed", "Committed ", "Wrote, committed"} {
			if strings.Contains(t, did) {
				return t
			}
		}
	}
	return lastLine(s)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
