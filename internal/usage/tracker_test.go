package usage

// Tests for the usage tracker.

import (
	"math"
	"strings"
	"testing"
)

func TestTracker(t *testing.T) {
	tr := NewTracker("claude-sonnet-4-6")
	tr.Add(1_000_000, 200_000, 5, 1_234_567)
	tr.Add(500, 100, 0, 0)
	if tr.TotalInput != 1_000_500 || tr.TotalOutput != 200_100 || tr.CacheWrite != 5 || tr.CacheRead != 1_234_567 || tr.Turns != 2 || tr.TotalTokens() != 1_200_600 {
		t.Errorf("totals %+v", tr)
	}
	if c := tr.CostEstimate(); math.Abs(c-(1.0005*3+0.2001*15)) > 1e-9 || !tr.PricingKnown() {
		t.Errorf("cost %v", c)
	}
	want := "Model          : claude-sonnet-4-6\n" +
		"Turns          : 2\n" +
		"Input tokens   : 1,000,500\n" +
		"Output tokens  : 200,100\n" +
		"Total tokens   : 1,200,600\n" +
		"Cache write    : 5\n" +
		"Cache read     : 1,234,567\n" +
		"Est. cost (USD): $6.003000\n"
	if got := tr.FormatSummary(); got != want {
		t.Errorf("summary:\n%s\nwant\n%s", got, want)
	}

	small := NewTracker("gpt-4o-mini")
	small.Add(100, 10, 0, 0)
	if got := small.FormatSummary(); !strings.HasSuffix(got, "Est. cost (USD): $0.000021 (<$0.001)\n") || strings.Contains(got, "Cache") {
		t.Errorf("small:\n%s", got)
	}

	local := NewTracker("example/whatever")
	local.Add(999, 1, 0, 0)
	if local.PricingKnown() || local.CostEstimate() != -1 {
		t.Error("unknown model priced")
	}
	if got := local.FormatSummary(); !strings.HasSuffix(got, "Est. cost      : unavailable (pricing not known for this model/provider)\n") || !strings.Contains(got, "Input tokens   : 999\n") {
		t.Errorf("unknown:\n%s", got)
	}
	local.SetModel("o1-mini")
	if !local.PricingKnown() || !strings.HasPrefix(local.FormatSummary(), "Model          : o1-mini\n") {
		t.Error("SetModel")
	}

	for model, p := range map[string][2]float64{
		"claude-opus-4-6": {5, 25}, "claude-sonnet-4-6": {3, 15}, "claude-haiku-4-5-20251001": {1, 5},
		"claude-opus-5-5": {4, 20}, "claude-sonnet-5-5": {2, 10}, "claude-haiku-5-5": {0.1, 0.5},
		"claude-fable-5-2": {8, 40}, "gpt-4o": {2.5, 10},
	} {
		x := NewTracker(model)
		x.Add(1_000_000, 1_000_000, 0, 0)
		if math.Abs(x.CostEstimate()-(p[0]+p[1])) > 1e-9 {
			t.Errorf("%s: %v", model, x.CostEstimate())
		}
	}
}
