package main

import (
	"os"
	"regexp"
	"testing"
)

// The README's `go install github.com/alixanderthegreat/gordi/cmd/gordi@latest` fails when go.mod has a
// replace or exclude directive: Go refuses them in a module it installs by version. A build from a checkout
// doesn't notice, so this does.
func TestGoModCanBeInstalledByVersion(t *testing.T) {
	mod, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if line := regexp.MustCompile(`(?m)^\s*(replace|exclude)\b.*$`).Find(mod); line != nil {
		t.Errorf("go.mod has %q: `go install ...@latest` refuses it", line)
	}
}
