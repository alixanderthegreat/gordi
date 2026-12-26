package tools

import (
	"os"
	"path/filepath"
	"strings"
)

// expandHome turns a leading "~" or "~/" into the home directory, as a shell would. The file tools
// get paths the model writes the way it would at a prompt; taken as written, "~/x" would be a
// folder named "~" in the working directory, and write_file would report success at a path that
// isn't where the model meant. "~user" is left alone.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~"))
}

// RealPath is where a path the model wrote points: absolute, with "~" as the home directory. It is what the file
// tools act on, for a caller that has to say so before they do.
func RealPath(p string) string {
	p = expandHome(p)
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
