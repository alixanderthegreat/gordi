package tools

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/alixanderthegreat/gordi/internal/api"
)

const (
	grepMaxResults  = 1000
	grepMaxLineLen  = 500
	binarySniffSize = 8 * 1024
)

// errBinaryFile marks a file grep won't search.
var errBinaryFile = errors.New("binary file")

// GrepTool returns the definition of the grep tool.
func GrepTool() api.Tool {
	return api.Tool{
		Name: "grep",
		Description: "Search file contents with a Go regular expression. Searches one file, or every file under a directory " +
			"(hidden directories and binary files are skipped). Prints each matching line as PATH:LINE:TEXT, at most 1000 matches.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"pattern": {Type: "string", Description: "The Go (RE2) regular expression to look for, e.g. `func \\w+Tool` or `(?i)todo`."},
				"path":    {Type: "string", Description: "The file or directory to search."},
				"glob":    {Type: "string", Description: "Optional file name filter for directory searches, matched against each file's base name, e.g. `*.go`."},
			},
			Required: []string{"pattern", "path"},
		},
	}
}

// grepRun collects matches across files until the limit is reached.
type grepRun struct {
	re        *regexp.Regexp
	root      string
	lines     []string
	full      bool
	binSkips  int
	nameMatch string
}

// ExecuteGrep runs the grep tool.
func ExecuteGrep(input map[string]any) (string, error) {
	pattern, _ := input["pattern"].(string)
	if pattern == "" {
		return "", fmt.Errorf("grep: pattern is required")
	}
	root, _ := input["path"].(string)
	if root == "" {
		return "", fmt.Errorf("grep: path is required")
	}
	root = expandHome(root)
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("grep: invalid regular expression %q: %v", pattern, err)
	}
	info, err := os.Stat(root)
	if notExist(err) {
		return "", missing("grep", root)
	}
	if err != nil {
		return "", fmt.Errorf("grep: cannot access %s: %v", root, err)
	}

	run := &grepRun{re: re, root: root}
	run.nameMatch, _ = input["glob"].(string)

	if !info.IsDir() {
		if err := run.searchFile(root); err != nil {
			if errors.Is(err, errBinaryFile) {
				return "", fmt.Errorf("grep: %s is a binary file, not searched", root)
			}
			return "", fmt.Errorf("grep: cannot read %s: %v", root, err)
		}
	} else {
		if run.nameMatch != "" {
			if _, err := filepath.Match(run.nameMatch, ""); err != nil {
				return "", fmt.Errorf("grep: invalid glob %q: %v", run.nameMatch, err)
			}
		}
		filepath.WalkDir(root, run.visit) //nolint:errcheck // visit swallows every error
	}

	if len(run.lines) == 0 {
		msg := "No matches found for pattern: " + pattern
		if run.binSkips > 0 {
			msg += fmt.Sprintf(" (%d binary files skipped)", run.binSkips)
		}
		return msg, nil
	}
	out := run.lines
	if run.full {
		out = append(out, fmt.Sprintf("... [truncated at %d results]", grepMaxResults))
	}
	if run.binSkips > 0 {
		out = append(out, fmt.Sprintf("(%d binary files skipped)", run.binSkips))
	}
	return strings.Join(out, "\n"), nil
}

// visit is the WalkDir callback for a directory search.
func (g *grepRun) visit(path string, d fs.DirEntry, err error) error {
	if g.full {
		return filepath.SkipAll
	}
	if err != nil {
		if d != nil && d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if d.IsDir() {
		// The root itself is always entered, even when its name starts with a dot.
		if path != g.root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		return nil
	}
	if !d.Type().IsRegular() {
		return nil
	}
	if g.nameMatch != "" {
		if ok, _ := filepath.Match(g.nameMatch, d.Name()); !ok {
			return nil
		}
	}
	if err := g.searchFile(path); errors.Is(err, errBinaryFile) {
		g.binSkips++
	}
	return nil
}

// searchFile appends the file's matching lines, or returns errBinaryFile.
func (g *grepRun) searchFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if looksBinary(data) {
		return errBinaryFile
	}
	lineNo := 0
	for rest := string(data); rest != ""; {
		var line string
		if i := strings.IndexByte(rest, '\n'); i >= 0 {
			line, rest = rest[:i], rest[i+1:]
		} else {
			line, rest = rest, ""
		}
		lineNo++
		line = strings.TrimSuffix(line, "\r")
		if !g.re.MatchString(line) {
			continue
		}
		g.lines = append(g.lines, fmt.Sprintf("%s:%d:%s", path, lineNo, clipLine(line)))
		if len(g.lines) >= grepMaxResults {
			g.full = true
			return nil
		}
	}
	return nil
}

// clipLine cuts a long line at grepMaxLineLen bytes, backing off to a character boundary.
func clipLine(line string) string {
	if len(line) <= grepMaxLineLen {
		return line
	}
	cut := grepMaxLineLen
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return fmt.Sprintf("%s... [%d more bytes]", line[:cut], len(line)-cut)
}

// looksBinary sniffs the start of a file: a NUL byte or invalid UTF-8 means binary. A sample
// cut short in the middle of a character is still text.
func looksBinary(data []byte) bool {
	sample := data
	if len(sample) > binarySniffSize {
		sample = sample[:binarySniffSize]
		for k := 1; k <= utf8.UTFMax-1 && k <= len(sample); k++ {
			if utf8.RuneStart(sample[len(sample)-k]) {
				if !utf8.FullRune(sample[len(sample)-k:]) {
					sample = sample[:len(sample)-k]
				}
				break
			}
		}
	}
	return bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample)
}
