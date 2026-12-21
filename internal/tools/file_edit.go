package tools

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// errIdentical refuses an edit that would change nothing.
var errIdentical = errors.New("file_edit: old_string and new_string are identical, so nothing would change; put the changed text in new_string")

// FileEditTool returns the definition of the file_edit tool.
func FileEditTool() api.Tool {
	return api.Tool{
		Name: "file_edit",
		Description: "Change an existing file by sending only the part that changes: old_string is replaced with new_string. " +
			"Copy old_string exactly from read_file's output, whitespace and indentation included, with enough surrounding " +
			"context to match one place only, or set replace_all. Several changes are several file_edit calls, made together " +
			"in one response. Read the file with read_file in this session first.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"file_path":   {Type: "string", Description: "The file to change."},
				"old_string":  {Type: "string", Description: "The exact text to replace, copied from read_file's output."},
				"new_string":  {Type: "string", Description: "The text to put in its place; empty deletes old_string."},
				"replace_all": {Type: "boolean", Description: "Replace every occurrence of old_string, not just one."},
			},
			Required: []string{"file_path", "old_string", "new_string"},
		},
	}
}

// ExecuteFileEdit runs the file_edit tool.
func ExecuteFileEdit(input map[string]any) (string, error) {
	path, _ := input["file_path"].(string)
	if path == "" {
		return "", errors.New("file_edit: 'file_path' is required")
	}
	path = expandHome(path)
	old, ok := input["old_string"].(string)
	if !ok {
		return "", errors.New("file_edit: 'old_string' is required")
	}
	if old == "" {
		return "", errors.New("file_edit: 'old_string' is empty; to create a file or replace all of it, use write_file")
	}
	repl, ok := input["new_string"].(string)
	if !ok {
		return "", errors.New("file_edit: 'new_string' is required")
	}
	replaceAll, _ := input["replace_all"].(bool)

	data, err := os.ReadFile(path)
	if notExist(err) {
		return "", missing("file_edit", path)
	}
	if err != nil {
		return "", fmt.Errorf("file_edit: %w", err)
	}
	content := string(data)
	count := strings.Count(content, old)

	// No exact match: try again with each line's surrounding whitespace ignored.
	if count == 0 && !replaceAll {
		start, end, n := looseMatch(content, old)
		switch {
		case n == 1:
			if old == repl {
				return "", errIdentical
			}
			matched := content[start:end]
			fitted := reindent(strings.TrimSuffix(repl, "\n"), firstNonBlank(matched), firstNonBlank(old))
			if err := os.WriteFile(path, []byte(content[:start]+fitted+content[end:]), 0o644); err != nil {
				return "", fmt.Errorf("file_edit: %w", err)
			}
			return fmt.Sprintf("Successfully edited %s (matched ignoring each line's leading and trailing whitespace)", path), nil
		case n > 1:
			return "", fmt.Errorf("file_edit: old_string matches %d places in %s once whitespace is ignored; add surrounding lines to make it unique", n, path)
		}
	}

	if count == 0 {
		hint := "copy it exactly from read_file's output, whitespace and indentation included"
		if t := strings.TrimSpace(old); t != "" && strings.Contains(content, t) {
			hint = "the text appears in the file with different leading/trailing whitespace; copy the exact indentation and line breaks"
		}
		if n, line, ok := closestLine(content, old); ok {
			hint += fmt.Sprintf("; the closest line in the file is line %d: %s", n, line)
		}
		return "", fmt.Errorf("file_edit: old_string not found in %s: %s; if the file changed since you read it, read_file it again", path, hint)
	}

	// Only now, with old_string known to be there, is an unchanged edit worth refusing as such.
	if old == repl {
		return "", errIdentical
	}
	if count > 1 && !replaceAll {
		return "", fmt.Errorf("file_edit: old_string matches %d locations in %s; add surrounding lines to make it unique, or set replace_all to change all %d", count, path, count)
	}

	var updated string
	if replaceAll {
		updated = strings.ReplaceAll(content, old, repl)
	} else {
		updated = strings.Replace(content, old, repl, 1)
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		return "", fmt.Errorf("file_edit: %w", err)
	}
	if replaceAll && count > 1 {
		return fmt.Sprintf("Successfully edited %s (%d occurrences)", path, count), nil
	}
	return "Successfully edited " + path, nil
}

// closestLine finds the file's line most like what old_string meant, to quote back when it isn't
// found: the first line of old the file lacks, compared with each line of the file. It returns
// that line's 1-based number and trimmed text, and ok only when it is similar enough to help.
func closestLine(content, old string) (n int, line string, ok bool) {
	target := ""
	for _, l := range strings.Split(old, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if target == "" {
			target = t // the fallback when every line is in the file
		}
		if !strings.Contains(content, t) {
			target = t
			break
		}
	}
	if target == "" {
		return 0, "", false
	}

	targetLen := len([]rune(target))
	best := -1.0
	for i, l := range strings.Split(content, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		tl := len([]rune(t))
		if tl > 4*targetLen || targetLen > 4*tl {
			continue
		}
		if s := similarity(target, t); s > best {
			best, n, line = s, i+1, t
		}
	}
	if best < 0.6 {
		return 0, "", false
	}
	return n, line, true
}

// similarity is 1 minus the edit distance between a and b, in runes, over the longer length.
func similarity(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	longest := max(len(ra), len(rb))
	if longest == 0 {
		return 1
	}
	return 1 - float64(levenshtein(ra, rb))/float64(longest)
}

// levenshtein is the edit distance between a and b, keeping two rows of the table.
func levenshtein(a, b []rune) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
