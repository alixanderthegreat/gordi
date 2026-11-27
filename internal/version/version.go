// Package version says which build of Gordi is running, from what the Go toolchain stamps
// into the binary: nothing to bump by hand.
package version

import (
	"regexp"
	"runtime/debug"
)

// pseudo matches a Go pseudo-version's timestamp and commit (v0.0.0-20261127123456-abcdef123456).
var pseudo = regexp.MustCompile(`\d{14}-[0-9a-f]{12}`)

// String is the running build: its tag when built at one (v1.2.0), else its commit (73f246a,
// 73f246a-dirty with uncommitted changes), else "dev".
func String() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	return fromBuildInfo(bi)
}

func fromBuildInfo(bi *debug.BuildInfo) string {
	v := bi.Main.Version
	if v != "" && v != "(devel)" && !pseudo.MatchString(v) {
		return v
	}
	var rev string
	var dirty bool
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if dirty {
		rev += "-dirty"
	}
	return rev
}
