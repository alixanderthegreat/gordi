// Package usage adds up the tokens a session spends and what they cost.
package usage

import (
	"fmt"
	"strconv"
	"strings"
)

// price is USD per million tokens.
type price struct{ input, output float64 }

// prices are the models whose cost is known. Anthropic's are from its pricing page, 2026-11-27.
var prices = map[string]price{
	"claude-opus-4-6":           {5, 25},
	"claude-sonnet-4-6":         {3, 15},
	"claude-haiku-4-5-20251001": {1, 5},
	"claude-opus-5-5":           {4, 20},
	"claude-sonnet-5-5":         {2, 10},
	"claude-haiku-5-5":          {0.10, 0.50}, // prompts up to 100k tokens; longer ones cost more
	"claude-fable-5-2":          {8, 40},
	"gpt-4o":                    {2.50, 10},
	"gpt-4o-mini":               {0.15, 0.60},
	"o1-mini":                   {3, 12},
}

// Tracker holds a session's token totals. The runtime reads and sets the exported fields
// directly to save and restore a session.
type Tracker struct {
	TotalInput  int
	TotalOutput int
	CacheWrite  int
	CacheRead   int
	Turns       int

	model string
}

// NewTracker starts an empty tracker for model.
func NewTracker(model string) *Tracker {
	return &Tracker{model: model}
}

// SetModel changes the model costs are priced by.
func (t *Tracker) SetModel(model string) {
	t.model = model
}

// Add counts one turn's usage.
func (t *Tracker) Add(input, output, cacheWrite, cacheRead int) {
	t.TotalInput += input
	t.TotalOutput += output
	t.CacheWrite += cacheWrite
	t.CacheRead += cacheRead
	t.Turns++
}

// TotalTokens is input plus output.
func (t *Tracker) TotalTokens() int {
	return t.TotalInput + t.TotalOutput
}

// PricingKnown says whether the model has a price.
func (t *Tracker) PricingKnown() bool {
	_, ok := prices[t.model]
	return ok
}

// CostEstimate is the USD cost of input and output tokens, or -1 when the price isn't known.
// Cache tokens aren't priced.
func (t *Tracker) CostEstimate() float64 {
	p, ok := prices[t.model]
	if !ok {
		return -1
	}
	return float64(t.TotalInput)*p.input/1e6 + float64(t.TotalOutput)*p.output/1e6
}

// FormatSummary is the usage report, one "Label : value" line each, colons aligned.
func (t *Tracker) FormatSummary() string {
	var b strings.Builder
	line := func(label, value string) {
		fmt.Fprintf(&b, "%-15s: %s\n", label, value)
	}
	line("Model", t.model)
	line("Turns", commas(t.Turns))
	line("Input tokens", commas(t.TotalInput))
	line("Output tokens", commas(t.TotalOutput))
	line("Total tokens", commas(t.TotalTokens()))
	if t.CacheWrite != 0 || t.CacheRead != 0 {
		line("Cache write", commas(t.CacheWrite))
		line("Cache read", commas(t.CacheRead))
	}
	if !t.PricingKnown() {
		line("Est. cost", "unavailable (pricing not known for this model/provider)")
		return b.String()
	}
	cost := t.CostEstimate()
	v := fmt.Sprintf("$%.6f", cost)
	if cost < 0.001 {
		v += " (<$0.001)"
	}
	line("Est. cost (USD)", v)
	return b.String()
}

// commas writes n with comma thousands separators.
func commas(n int) string {
	s := strconv.Itoa(n)
	sign := ""
	if n < 0 {
		sign, s = "-", s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return sign + b.String()
}
