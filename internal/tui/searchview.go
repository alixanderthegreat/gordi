package tui

import (
	"fmt"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/recall"
)

// searchview.go: a search as you read it (greatproject #1625). Your own words first and alone; then
// open work; then the code, docs, notes and past sessions, each a line saying where it is and what
// it is, the snippet left for the model (the card's Text, which goes with your next message whole).

// renderSearchView is v for the screen.
func renderSearchView(v recall.View) string {
	if len(v.Web) > 0 {
		return renderWebView(v)
	}
	var b strings.Builder
	var empty []string
	section := func(title string, items []recall.Item, line func(recall.Item) string) {
		if len(items) == 0 {
			empty = append(empty, strings.ToLower(title))
			return
		}
		b.WriteString("\n" + searchLabelStyle.Render(title) + "\n")
		for _, it := range items {
			b.WriteString(line(it))
		}
	}
	section("Your trail", v.Trail, func(it recall.Item) string {
		return fmt.Sprintf("  %s  %s: %s\n", statusStyle.Render(it.When), it.Verb, "“"+it.Summary+"”")
	})
	section("Work", v.Work, func(it recall.Item) string {
		return fmt.Sprintf("  %-7s %s %s  %s\n", it.State, it.Name, it.Where, it.Summary)
	})
	code := func(it recall.Item) string {
		head := "  " + statusStyle.Render(it.Where)
		if it.Name != "" {
			head += "  " + it.Name
		}
		if it.Summary == "" {
			return head + "\n"
		}
		return head + "\n      " + it.Summary + "\n"
	}
	section("Code", v.Code, code)
	section("Docs", v.Docs, code)
	section("Notes and books", v.Notes, code)
	section("Said before", v.Said, func(it recall.Item) string {
		return fmt.Sprintf("  %s  %s: %s\n", statusStyle.Render(it.When), it.Name, it.Summary)
	})
	if len(empty) > 0 {
		b.WriteString("\n" + statusStyle.Render("  Nothing in: "+strings.Join(empty, ", ")) + "\n")
	}
	return strings.TrimLeft(b.String(), "\n")
}

// renderWebView is an "@" search for the screen: each page's host and title, then its snippet's first
// line; the snippets go with the next message whole.
func renderWebView(v recall.View) string {
	var b strings.Builder
	b.WriteString(searchLabelStyle.Render("The web") + statusStyle.Render(" ("+v.Engine+")") + "\n")
	for _, it := range v.Web {
		b.WriteString("  " + statusStyle.Render(it.Where) + "  " + it.Name + "\n")
		if it.Summary != "" {
			b.WriteString("      " + it.Summary + "\n")
		}
	}
	return b.String()
}
