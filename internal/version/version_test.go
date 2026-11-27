package version

import (
	"runtime/debug"
	"testing"
)

func TestFromBuildInfo(t *testing.T) {
	rev := []debug.BuildSetting{{Key: "vcs.revision", Value: "73f246a0123456789abcdef0123456789abcdef0"}}
	dirty := append(rev, debug.BuildSetting{Key: "vcs.modified", Value: "true"})
	for _, c := range []struct {
		name, main string
		settings   []debug.BuildSetting
		want       string
	}{
		{"tag", "v1.2.0", rev, "v1.2.0"},
		{"pseudo", "v0.0.0-20261127123456-73f246a01234", rev, "73f246a"},
		{"pseudo dirty", "v0.0.0-20261127123456-73f246a01234+dirty", dirty, "73f246a-dirty"},
		{"devel", "(devel)", rev, "73f246a"},
		{"nothing", "(devel)", nil, "dev"},
	} {
		bi := &debug.BuildInfo{Main: debug.Module{Version: c.main}, Settings: c.settings}
		if got := fromBuildInfo(bi); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
