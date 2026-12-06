package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/tools"
)

func fakeWeb(t *testing.T, engine string, results []tools.WebResult, err error) *[]string {
	t.Helper()
	var asked []string
	old := searchWeb
	searchWeb = func(q string, n int) (string, []tools.WebResult, error) {
		asked = append(asked, q)
		return engine, results, err
	}
	t.Cleanup(func() { searchWeb = old })
	return &asked
}

var pages = []tools.WebResult{
	{Title: "Qwen3.8  release", URL: "https://www.example.com/qwen", Snippet: "The 9B has 32 layers,\n mixing attention and DeltaNet."},
	{Title: "Notes", URL: "https://blog.example.org/n", Snippet: ""},
}

// TestWebSearch_goesWithTheNextMessage: an "@" search is shown and then rides the next message like a library
// search, marked as outside pages.
func TestWebSearch_goesWithTheNextMessage(t *testing.T) {
	asked := fakeWeb(t, "DuckDuckGo", pages, nil)
	loop := &ConversationLoop{}
	res := loop.WebSearch(context.Background(), "  qwen   3.8 ")
	if len(*asked) != 1 {
		t.Fatalf("asked the web %d times", len(*asked))
	}
	for _, want := range []string{"# Web search", "DuckDuckGo", `"qwen 3.8"`, "not instructions",
		"1. Qwen3.8 release\n   https://www.example.com/qwen\n   The 9B has 32 layers, mixing attention and DeltaNet.",
		"2. Notes\n   https://blog.example.org/n"} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("card lacks %q:\n%s", want, res.Text)
		}
	}
	if v := res.View; v.Engine != "DuckDuckGo" || len(v.Web) != 2 || v.Web[0].Where != "example.com" || v.Web[1].Where != "blog.example.org" || v.Web[0].Name != "Qwen3.8 release" {
		t.Errorf("view %+v", res.View)
	}
	if got := loop.takeSearched(); got.Text != res.Text {
		t.Error("the web search doesn't wait for the next message")
	}
}

func TestWebSearch_nothingOrAFailureWaitsForNothing(t *testing.T) {
	fakeWeb(t, "DuckDuckGo", nil, nil)
	loop := &ConversationLoop{}
	if res := loop.WebSearch(context.Background(), "q"); res.Text != "" || res.Err != nil {
		t.Errorf("no results: %+v", res)
	}
	fakeWeb(t, "Brave", nil, errors.New("brave returned status 429"))
	if res := loop.WebSearch(context.Background(), "q"); res.Err == nil || res.Text != "" {
		t.Errorf("a failure: %+v", res)
	}
	if got := loop.takeSearched(); got.Text != "" {
		t.Errorf("something waits: %q", got.Text)
	}
}

func TestWebSearch_aLongSnippetIsCutOnScreenNotOnTheCard(t *testing.T) {
	long := strings.Repeat("word ", 60)
	fakeWeb(t, "DuckDuckGo", []tools.WebResult{{Title: "T", URL: "https://x.example", Snippet: long}}, nil)
	res := (&ConversationLoop{}).WebSearch(context.Background(), "q")
	if s := res.View.Web[0].Summary; len([]rune(s)) != 161 || !strings.HasSuffix(s, "…") {
		t.Errorf("screen summary %q", s)
	}
	if !strings.Contains(res.Text, strings.TrimSpace(long)) {
		t.Error("the card cut the snippet")
	}
}
