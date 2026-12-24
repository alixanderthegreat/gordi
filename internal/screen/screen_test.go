package screen_test

import (
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/screen"
)

func TestMatchingPutsShownWindowsFirst(t *testing.T) {
	got := screen.Matching([]screen.Window{{Title: "a.go", Class: "Editor"}, {Title: "Mail"}, {Title: "b.go", Class: "Editor", Shown: true}}, " editor ")
	if len(got) != 2 || got[0].Title != "b.go" || got[1].Title != "a.go" {
		t.Errorf("%+v", got)
	}
}

// A window is found by the name a list gave it: the live model asked for "Build log (XTerm)", as listed.
func TestMatchingTakesTheListedName(t *testing.T) {
	for _, w := range []screen.Window{
		{Title: "Build log", Class: "XTerm"}, {Title: "Two  spaces", Class: "X"}, {Class: "Untitled"},
		{Title: "Inbox - Mail", Class: "mail"}, {Title: strings.Repeat("long é ", 40), Class: "Browser"},
	} {
		if got := screen.Matching([]screen.Window{w, {Title: "other"}}, w.Name()); len(got) != 1 || got[0].Title != w.Title {
			t.Errorf("%q finds %+v", w.Name(), got)
		}
	}
}
