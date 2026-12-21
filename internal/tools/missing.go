package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// missing is the error for a path the model named that is not there. "no such file or directory" alone
// leaves a model that guessed the wrong base (a path written from the home folder while gordi runs
// elsewhere, say) making the same call again; a small one did, three times, until the repeat guard
// stopped it. So it says which folder a relative path was taken from, and the nearest folder up
// the path that does exist.
func missing(tool, p string) error {
	msg := fmt.Sprintf("%s: %s does not exist", tool, p)
	abs := p
	if !filepath.IsAbs(p) {
		wd, err := os.Getwd()
		if err != nil {
			return errors.New(msg)
		}
		msg += fmt.Sprintf(" (a relative path starts from the working directory, %s)", wd)
		abs = filepath.Join(wd, p)
	}
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			msg += fmt.Sprintf("; the nearest folder that exists is %s", dir)
			break
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	return errors.New(msg)
}

// notExist reports whether err says a path is not there.
func notExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }
