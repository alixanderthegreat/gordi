package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// maxReadBytes is the most one read_file call returns, whole file or range: about 7.5k tokens,
// so a single read can't take a quarter of the conversation, and it stays under the runtime's
// cap on any tool result (greatproject #1316). A bigger file comes back as its first part,
// with where to read on.
const maxReadBytes = 30 * 1024

// maxReadLines caps the lines one ranged read returns.
const maxReadLines = 2000

// ReadFileTool returns the definition of the read_file tool.
func ReadFileTool() api.Tool {
	return api.Tool{
		Name: "read_file",
		Description: "Read a file and return its contents. On an image (png, jpeg, gif or webp) it returns the image itself, for you to look at, and on a video (mp4, mov, webm, mkv) its frames. " +
			"One read returns at most " + formatBytes(maxReadBytes) + "; a bigger file comes back as its first part, " +
			"with the line to read on from (offset and limit), so grep for what you need in a large file first.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"path":   {Type: "string", Description: "The file to read."},
				"offset": {Type: "integer", Description: "The first line to return, counting from 1."},
				"limit":  {Type: "integer", Description: fmt.Sprintf("Return at most this many lines (no more than %d).", maxReadLines)},
			},
			Required: []string{"path"},
		},
	}
}

// ExecuteReadFile runs the read_file tool. Images and videos never reach it: the runtime handles them.
func ExecuteReadFile(input map[string]any) (string, error) {
	path, _ := input["path"].(string)
	if path == "" {
		return "", errors.New("read_file: 'path' is required")
	}
	path = expandHome(path)
	info, err := os.Stat(path)
	if notExist(err) {
		return "", missing("read_file", path)
	}
	if err != nil {
		return "", fmt.Errorf("read_file: %w", err)
	}

	offset, hasOffset := intInput(input, "offset")
	limit, hasLimit := intInput(input, "limit")
	ranged := hasOffset || hasLimit

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read_file: %w", err)
	}
	if !ranged && info.Size() <= maxReadBytes {
		return string(data), nil
	}
	lines := strings.Split(string(data), "\n")
	total := len(lines)
	if total > 1 && lines[total-1] == "" {
		total-- // the newline that ends the last line starts no line of its own
	}

	start := 0
	if hasOffset && offset >= 1 {
		start = offset - 1
	}
	if start > len(lines) {
		return "", fmt.Errorf("read_file: offset %d is past the end of %s, which has %d lines", offset, path, len(lines))
	}

	n := maxReadLines
	if hasLimit && limit > 0 && limit < n {
		n = limit
	}
	asked := min(start+n, len(lines))
	end, size, head := asked, 0, ""
	for i := start; i < asked; i++ {
		size += len(lines[i]) + 1
		if size <= maxReadBytes {
			continue
		}
		end = i
		if i == start { // one line over the whole allowance: its start, cut on a rune boundary
			cut := maxReadBytes
			for cut > 0 && !utf8.RuneStart(lines[i][cut]) {
				cut--
			}
			head, end = lines[i][:cut], i+1
		}
		break
	}
	out := strings.Join(lines[start:end], "\n")
	if head != "" {
		out = head
	}
	if head != "" || end < asked || (!ranged && end < total) {
		more := "read on with offset=" + strconv.Itoa(end+1) + ", or grep for what you need"
		if head != "" {
			more = "line " + strconv.Itoa(start+1) + " alone is over that, so only its start is shown; " + more
		}
		out += fmt.Sprintf("\n... [read_file: lines %d-%d of %d shown, %s of %s; one read returns at most %s; %s]",
			start+1, end, total, formatBytes(int64(len(out))), formatBytes(info.Size()), formatBytes(maxReadBytes), more)
	}
	return out, nil
}

// intInput reads an integer input, which arrives from JSON as a float64 (or as an int when a
// caller builds the map itself), and says whether there was one.
func intInput(input map[string]any, key string) (int, bool) {
	switch v := input[key].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	}
	return 0, false
}

// formatBytes is a size for people: "512 B", "1.5 KB", "3.0 MB".
func formatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size := float64(n) / 1024
	units := "KMGTPE"
	i := 0
	for size >= 1024 && i < len(units)-1 {
		size /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %cB", size, units[i])
}

// WriteFileTool returns the definition of the write_file tool.
func WriteFileTool() api.Tool {
	return api.Tool{
		Name: "write_file",
		Description: "Create a new file, or replace a whole file. To change part of an existing file, use file_edit instead: " +
			"it sends only the text that changes, and is much faster than sending the whole file again. " +
			"An existing file must have been read with read_file in this session before you overwrite it.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"path":    {Type: "string", Description: "The file to write. Missing parent directories are created."},
				"content": {Type: "string", Description: "The file's entire new content."},
			},
			Required: []string{"path", "content"},
		},
	}
}

// ExecuteWriteFile runs the write_file tool.
// WriteNoChangePrefix opens write_file's result when the file already held exactly the content
// it was given, so nothing was written. The runtime's repeat check counts such a call.
const WriteNoChangePrefix = "No change: "

func ExecuteWriteFile(input map[string]any) (string, error) {
	path, _ := input["path"].(string)
	if path == "" {
		return "", errors.New("write_file: 'path' is required")
	}
	content, ok := input["content"].(string)
	if !ok {
		return "", errors.New("write_file: 'content' is required")
	}
	path = expandHome(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("write_file: %w", err)
	}

	_, statErr := os.Stat(path)
	existed := statErr == nil
	// The same content again changes nothing: say so, not "replaced", which a model read as
	// progress and wrote the same file in a loop.
	if existed {
		if old, err := os.ReadFile(path); err == nil && string(old) == content {
			return fmt.Sprintf(WriteNoChangePrefix+"%s already holds exactly this content - you wrote it already. "+
				"Don't write it again: go on to the next step, or answer.", path), nil
		}
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", fmt.Errorf("write_file: %w", err)
	}
	if existed {
		return fmt.Sprintf("Successfully replaced %s with %d bytes. Next time, change part of a file with file_edit: "+
			"it sends only the changed text.", path, len(content)), nil
	}
	return fmt.Sprintf("Successfully wrote %d bytes to %s", len(content), path), nil
}
