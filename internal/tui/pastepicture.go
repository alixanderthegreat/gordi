//go:build !windows

package tui

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
)

// clipboardPNG is the picture on the clipboard, when that is what was copied: nil where there is text
// too, or no program that can say (Linux only).
func clipboardPNG(ctx context.Context) ([]byte, error) {
	list, read := []string{"xclip", "-selection", "clipboard", "-o", "-t", "TARGETS"}, []string{"xclip", "-selection", "clipboard", "-o", "-t", "image/png"}
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		list, read = []string{"wl-paste", "--list-types"}, []string{"wl-paste", "--type", "image/png"}
	}
	types, err := exec.CommandContext(ctx, list[0], list[1:]...).Output()
	if err != nil || !pictureOnly(string(types)) {
		return nil, nil
	}
	data, err := exec.CommandContext(ctx, read[0], read[1:]...).Output()
	if err != nil || !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return nil, nil
	}
	return data, nil
}

// pictureOnly says whether a clipboard with these types, one a line, holds a picture and no plain text.
func pictureOnly(types string) bool {
	png := false
	for _, t := range strings.Fields(types) {
		switch {
		case t == "image/png":
			png = true
		case t == "UTF8_STRING", t == "STRING", strings.HasPrefix(t, "text/plain"):
			return false
		}
	}
	return png
}
