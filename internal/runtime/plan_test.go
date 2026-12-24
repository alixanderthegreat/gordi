package runtime

import (
	"strings"
	"testing"
)

// TestPlanTextSaysNothingRan: or the model makes up what the call would have found.
func TestPlanTextSaysNothingRan(t *testing.T) {
	got := planText("read_file", "a.mp4")
	if !strings.HasPrefix(got, "[Plan: read_file a.mp4]\n") || !strings.Contains(got, "Not run") || !strings.Contains(got, "haven't seen") {
		t.Errorf("planText = %q", got)
	}
}
