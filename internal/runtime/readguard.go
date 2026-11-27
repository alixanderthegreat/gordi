package runtime

import (
	"fmt"
	"os"
	"path/filepath"
)

// markRead records that path's current on-disk content is now known,
// satisfying the read-before-write gate for subsequent write_file/file_edit
// calls on the same file.
func (loop *ConversationLoop) markRead(path string) {
	if loop.ReadFiles == nil {
		loop.ReadFiles = make(map[string]bool)
	}
	loop.ReadFiles[normalizeReadPath(path)] = true
}

// requireReadBeforeWrite refuses to modify a file the model hasn't actually
// seen this session. A file that doesn't exist yet is exempt — there's
// nothing to have read, and creating it is how the model would first see it.
func (loop *ConversationLoop) requireReadBeforeWrite(path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	if !loop.ReadFiles[normalizeReadPath(path)] {
		return fmt.Errorf("refusing to modify %s: read it first with read_file so the change is grounded in its real, current content", path)
	}
	return nil
}

// normalizeReadPath resolves path to an absolute, cleaned form so the same
// file is recognized as "read" regardless of how it's referenced (relative
// vs. absolute, redundant "./", etc).
func normalizeReadPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	return abs
}
