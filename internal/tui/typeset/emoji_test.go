package typeset

import (
	"strings"
	"testing"
)

func TestSteadyText(t *testing.T) {
	for in, want := range map[string]string{
		"plain text, é and 中文": "plain text, é and 中文",
		"ok 🤝 🏁":               "ok 🤝 🏁",
		"👨‍⚖️ rules":           ":man_judge: rules",
		"weigh ⚖️":             "weigh :scales:",
		"wave 👋🏻":              "wave :wave_tone1:",
	} {
		if got := SteadyText(in); got != want {
			t.Errorf("SteadyText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWrapDrawsUnsteadyAsShortcode(t *testing.T) {
	if got := Wrap("the 👨‍⚖️ said", 40); !strings.Contains(got, ":man_judge:") {
		t.Errorf("Wrap = %q", got)
	}
}
