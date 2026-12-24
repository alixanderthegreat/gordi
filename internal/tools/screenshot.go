package tools

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/screen"
)

// screenshot.go: the user's screen, or one window of it, as a picture for the model.

// ScreenshotTool returns the definition of the screenshot tool. The runtime hands over the picture.
func ScreenshotTool() api.Tool {
	return api.Tool{
		Name: "screenshot",
		Description: "See the user's screen as it is now: all of it, or one window, even one behind others. " +
			"The result is the picture, saved in a file too, and for the whole screen the names of the open windows.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"window": {Type: "string", Description: "Part of a window's title or its program's name, such as firefox. Leave it out for the whole screen."},
			},
		},
	}
}

// maxWindowNames bounds how many open windows a result names.
const maxWindowNames = 20

// Screenshot takes the screen, or the front window that window names, and gives the picture's file and a
// line saying what it is.
func Screenshot(window string) (path, about string, err error) {
	if !screen.Present() {
		return "", "", errors.New("there is no screen here that Gordi can take: it needs Windows, or an X11 desktop")
	}
	d, err := screen.Open()
	if err != nil {
		return "", "", err
	}
	defer d.Close()
	windows, listErr := d.Windows()

	var img *image.RGBA
	others := ""
	if strings.TrimSpace(window) == "" {
		if img, err = d.Screen(); err != nil {
			return "", "", err
		}
		about = "The whole screen"
		others = "\nOpen windows, front first: " + windowNames(windows)
		if listErr != nil {
			others = "\nOpen windows: " + listErr.Error()
		}
	} else {
		if listErr != nil {
			return "", "", listErr
		}
		found := screen.Matching(windows, window)
		if len(found) == 0 {
			return "", "", fmt.Errorf("no open window has %q in its title or program name. Open windows, front first: %s", window, windowNames(windows))
		}
		if img, err = d.Window(found[0]); err != nil {
			return "", "", err
		}
		about = "The window " + strconv.Quote(found[0].Name())
		if len(found) > 1 {
			others = "\nOther windows that match: " + windowNames(found[1:])
		}
	}
	if path, err = savePicture(img); err != nil {
		return "", "", err
	}
	return path, fmt.Sprintf("%s, %dx%d, saved as %s%s", about, img.Rect.Dx(), img.Rect.Dy(), path, others), nil
}

func windowNames(all []screen.Window) string {
	if len(all) == 0 {
		return "none"
	}
	var names []string
	for i, w := range all {
		if i == maxWindowNames {
			names = append(names, fmt.Sprintf("and %d more", len(all)-i))
			break
		}
		name := strconv.Quote(w.Name())
		if !w.Shown {
			name += " (not showing)"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// savePicture writes img where only the user can read it, and which the system empties at logout where it has
// such a place. The name comes from what is in the picture, so the same one twice is one file, and a model
// that takes it again and again is seen to repeat itself.
func savePicture(img image.Image) (string, error) {
	var b bytes.Buffer
	ext := ".png"
	if err := png.Encode(&b, img); err != nil {
		return "", err
	}
	if b.Len() > MaxImageBytes { // a photograph across a big screen
		b.Reset()
		ext = ".jpg"
		if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 90}); err != nil {
			return "", err
		}
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = os.TempDir()
	}
	sum := sha256.Sum256(b.Bytes())
	path := filepath.Join(dir, fmt.Sprintf("gordi-screenshot-%x%s", sum[:6], ext))
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	_, err = f.Write(b.Bytes())
	return path, errors.Join(err, f.Close())
}
