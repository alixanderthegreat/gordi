package tools

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// GlobTool returns the definition of the glob tool.
func GlobTool() api.Tool {
	return api.Tool{
		Name: "glob",
		Description: "List files whose paths match a pattern, one per line. `*`, `?` and `[...]` work as in shell globs. " +
			"`**` reaches any depth: `**/*.go` finds every .go file below the base directory, and `docs/**` every file under docs.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"pattern": {Type: "string", Description: "The pattern, relative to path, e.g. `*.md`, `cmd/*/main.go` or `**/*_test.go`."},
				"path":    {Type: "string", Description: "The directory to search from. Defaults to the current directory."},
			},
			Required: []string{"pattern"},
		},
	}
}

// ExecuteGlob runs the glob tool.
func ExecuteGlob(input map[string]any) (string, error) {
	pattern, _ := input["pattern"].(string)
	if pattern == "" {
		return "", fmt.Errorf("glob: pattern is required")
	}
	base, _ := input["path"].(string)
	if base == "" {
		base = "."
	}
	base = expandHome(base)
	// A folder that isn't there must not read as an empty one: "No files found" sent a model back to
	// the same wrong path.
	if _, err := os.Stat(base); notExist(err) {
		return "", missing("glob", base)
	}

	var matches []string
	if i := strings.Index(pattern, "**"); i >= 0 {
		found, err := globRecursive(base, pattern[:i], pattern[i+2:])
		if err != nil {
			return "", err
		}
		matches = found
	} else {
		found, err := filepath.Glob(filepath.Join(base, pattern))
		if err != nil {
			return "", fmt.Errorf("glob: bad pattern %q: %v", pattern, err)
		}
		matches = found
	}

	if len(matches) == 0 {
		return "No files found matching pattern: " + pattern, nil
	}
	return strings.Join(matches, "\n"), nil
}

// globRecursive lists every file under base/prefix whose base name matches the name pattern
// (all of them when the name pattern is empty).
func globRecursive(base, prefix, name string) ([]string, error) {
	if name != "" && (name[0] == '/' || name[0] == filepath.Separator) {
		name = name[1:]
	}
	if name != "" {
		if _, err := filepath.Match(name, ""); err != nil {
			return nil, fmt.Errorf("glob: bad pattern after **, %q: %v", name, err)
		}
	}
	var out []string
	err := filepath.WalkDir(filepath.Join(base, prefix), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable directory, or a prefix that doesn't exist: nothing to list there.
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if name != "" {
			if ok, _ := filepath.Match(name, d.Name()); !ok {
				return nil
			}
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("glob: %v", err)
	}
	return out, nil
}
