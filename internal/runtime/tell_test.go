package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/journal"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// fakeLibraryCLI is a library client that writes its arguments, one a line, to a file and says
// what it did; with fail set it refuses, saying why.
func fakeLibraryCLI(t *testing.T, fail bool) (cli, argsFile string) {
	t.Helper()
	testenv.NeedsScripts(t)
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + argsFile + "\n"
	if fail {
		script += "echo 'some-note already exists - use library note update some-note' >&2\nexit 1\n"
	} else {
		script += "echo 'committing'\necho 'note added: some-note'\n"
	}
	cli = filepath.Join(dir, "library")
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return cli, argsFile
}

func tellingLoop(t *testing.T, cli string) *ConversationLoop {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	loop.Config.LibraryCLI = cli
	loop.Journal = journal.New(filepath.Join(t.TempDir(), journal.DirName))
	loop.now = func() time.Time { return time.Date(2026, 12, 5, 19, 0, 0, 0, time.UTC) }
	return loop
}

func TestTell_textIsANote(t *testing.T) {
	cli, argsFile := fakeLibraryCLI(t, false)
	loop := tellingLoop(t, cli)
	said, err := loop.Tell(context.Background(), "  We decided the library stays global; gordi keeps its own journal.\nMore detail here.  ")
	if err != nil || said != "note added: some-note" {
		t.Fatalf("said %q, %v", said, err)
	}
	raw, _ := os.ReadFile(argsFile)
	args := strings.Split(strings.TrimSpace(string(raw)), "\n")
	want := []string{"note", "add", "We decided the library stays global; gordi keeps its own…", "-tags", "gordi,told", "-source", "gordi, 2026-12-05", "-body"}
	if len(args) < len(want) || strings.Join(args[:len(want)], "|") != strings.Join(want, "|") {
		t.Fatalf("args %q", args)
	}
	if !strings.Contains(string(raw), "More detail here.") {
		t.Error("the body lost its second line")
	}
	steps, _ := loop.Journal.Trail("library global journal", 5)
	if len(steps) != 1 || steps[0].Kind != journal.LabelTold {
		t.Errorf("trail %+v; want the tell", steps)
	}
	if got := withTrail("# Search\n\nhead.\n\n## Code\n\nx", "q", steps); !strings.Contains(got, "you told the library: We decided") {
		t.Errorf("card %q", got)
	}
}

func TestTell_files(t *testing.T) {
	cli, argsFile := fakeLibraryCLI(t, false)
	loop := tellingLoop(t, cli)
	dir := t.TempDir()
	md := filepath.Join(dir, "walk-talk.md")
	txt := filepath.Join(dir, "a-book.txt")
	pdf := filepath.Join(dir, "x.pdf")
	for _, p := range []string{md, txt, pdf} {
		os.WriteFile(p, []byte("text"), 0o644)
	}
	if _, err := loop.Tell(context.Background(), md); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(argsFile)
	if got := strings.Join(strings.Fields(string(raw)), " "); got != "note add walk-talk -tags gordi,told -source gordi, 2026-12-05 -file "+md {
		t.Errorf("md: %q", got)
	}
	if _, err := loop.Tell(context.Background(), txt); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(argsFile); strings.Join(strings.Fields(string(raw)), " ") != "add "+txt {
		t.Errorf("txt: %q", raw)
	}
	if _, err := loop.Tell(context.Background(), pdf); err == nil || !strings.Contains(err.Error(), "only .md") {
		t.Errorf("pdf: %v", err)
	}
}

func TestTell_refusedOrNoClient(t *testing.T) {
	cli, _ := fakeLibraryCLI(t, true)
	loop := tellingLoop(t, cli)
	if _, err := loop.Tell(context.Background(), "a note"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("refused: %v", err)
	}
	if steps, _ := loop.Journal.Trail("note", 5); len(steps) != 0 {
		t.Error("a refused tell was journaled")
	}
	t.Setenv("PATH", t.TempDir())
	none := tellingLoop(t, "")
	if _, err := none.Tell(context.Background(), "a note"); err != ErrNoLibraryCLI {
		t.Errorf("no client: %v", err)
	}
	if _, err := none.Tell(context.Background(), "   "); err == nil {
		t.Error("an empty tell")
	}
}

func TestTellTitle(t *testing.T) {
	if got := tellTitle("short title\nbody"); got != "short title" {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("word ", 30)
	if got := tellTitle(long); !strings.HasSuffix(got, "…") || len([]rune(got)) > tellTitleChars+1 {
		t.Errorf("%q", got)
	}
}

// TestUntell: "-" runs the client's note rm with what was typed, and the journal's trail says the
// note was taken out; a refusal says the library kept it.
func TestUntell(t *testing.T) {
	cli, argsFile := fakeLibraryCLI(t, false)
	loop := tellingLoop(t, cli)
	said, err := loop.Untell(context.Background(), "  We decided the library stays global ")
	if err != nil || said != "note added: some-note" {
		t.Fatalf("said %q, %v", said, err)
	}
	raw, _ := os.ReadFile(argsFile)
	if got := strings.TrimSpace(string(raw)); got != "note\nrm\nWe decided the library stays global" {
		t.Errorf("args %q", got)
	}
	steps, _ := loop.Journal.Trail("library global", 5)
	if len(steps) != 1 || steps[0].Kind != journal.LabelUntold {
		t.Fatalf("trail %+v; want the removal", steps)
	}
	if got := withTrail("# Search\n\nhead.\n\n## Code\n\nx", "q", steps); !strings.Contains(got, "you took out of the library: We decided") {
		t.Errorf("card %q", got)
	}
	if _, err := loop.Untell(context.Background(), " "); err == nil {
		t.Error("an empty name should be refused")
	}
	failing, _ := fakeLibraryCLI(t, true)
	if _, err := tellingLoop(t, failing).Untell(context.Background(), "x"); err == nil || !strings.Contains(err.Error(), "the library kept it") {
		t.Errorf("refusal: %v", err)
	}
}

// TestSaidLine: the tell shows the line that says what was saved, not the client's later lines
// (the notes linked to but not written yet).
func TestSaidLine(t *testing.T) {
	out := "a-note: written, committed, pushed, indexed - 14 notes.\nLinked to but not written yet: x, y\n"
	if got := saidLine(out); got != "a-note: written, committed, pushed, indexed - 14 notes." {
		t.Errorf("said %q", got)
	}
	if got := saidLine("a-note: removed, committed, pushed, indexed - 13 notes.\n"); !strings.Contains(got, "removed") {
		t.Errorf("rm said %q", got)
	}
	if got := saidLine("committing\nnote added: some-note\n"); got != "note added: some-note" {
		t.Errorf("fallback said %q", got)
	}
}

// TestKeepPrivate: "*" keeps the note in the journal and never runs the library's client; "-" takes a
// private note out of the journal first, and runs the client only when none matches.
func TestKeepPrivate(t *testing.T) {
	cli, argsFile := fakeLibraryCLI(t, false)
	loop := tellingLoop(t, cli)
	said, err := loop.KeepPrivate("  a private thing, kept here  ")
	if err != nil || !strings.Contains(said, "never the library") {
		t.Fatalf("said %q %v", said, err)
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Error("the library's client ran for a private note")
	}
	said, err = loop.Untell(context.Background(), "a private thing")
	if err != nil || !strings.Contains(said, "taken out of Gordi's journal") {
		t.Errorf("untell said %q %v", said, err)
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Error("the library's client ran for a private note's removal")
	}
	if _, err := loop.Untell(context.Background(), "a shared note"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(argsFile); !strings.Contains(string(raw), "rm") {
		t.Errorf("a shared note's removal didn't reach the client: %q", raw)
	}
	if _, err := loop.KeepPrivate(" "); err == nil {
		t.Error("an empty private note was kept")
	}
}
