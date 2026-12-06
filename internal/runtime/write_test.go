package runtime

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/journal"
)

// TestWrite_joinsTheNextMessage: a free write goes into the conversation as the person's words,
// calls nothing, and the next message to the model joins the same turn.
func TestWrite_joinsTheNextMessage(t *testing.T) {
	client := &scriptedClient{}
	loop := newScriptedLoop(client, nil)
	loop.Journal = journal.New(filepath.Join(t.TempDir(), journal.DirName))
	if err := loop.Write("  thinking out loud: the reader is the last kronk  "); err != nil {
		t.Fatal(err)
	}
	if err := loop.Write("and whisper needs a home"); err != nil {
		t.Fatal(err)
	}
	if len(loop.Session.Messages) != 1 || len(loop.Session.Messages[0].Content) != 2 || len(client.requests) != 0 {
		t.Fatalf("messages %+v, model calls %d", loop.Session.Messages, len(client.requests))
	}
	send(t, loop, "what replaces the reader?")
	first := loop.Session.Messages[0]
	if first.Role != "user" || len(first.Content) != 3 || first.Content[0].Text != "thinking out loud: the reader is the last kronk" ||
		!strings.HasSuffix(first.Content[2].Text, "what replaces the reader?") {
		t.Errorf("first turn %+v", first)
	}
	if len(loop.Session.Messages) < 2 || loop.Session.Messages[1].Role != "assistant" {
		t.Errorf("turns don't alternate: %+v", loop.Session.Messages)
	}
	steps, _ := loop.Journal.Trail("reader kronk", 5)
	if len(steps) == 0 || steps[0].Kind != journal.LabelWrote {
		t.Errorf("trail %+v; want the write", steps)
	}
}

func TestWrite_limits(t *testing.T) {
	loop := newScriptedLoop(&scriptedClient{}, nil)
	if err := loop.Write("   "); err == nil {
		t.Error("an empty write")
	}
	max := loop.maxWriteChars()
	if max <= 0 {
		t.Fatalf("max %d", max)
	}
	if err := loop.Write(strings.Repeat("x", max+1)); !errors.Is(err, ErrWriteTooLong) {
		t.Errorf("too long: %v", err)
	}
	if err := loop.Write(strings.Repeat("x", max)); err != nil {
		t.Errorf("at the limit: %v", err)
	}
}
