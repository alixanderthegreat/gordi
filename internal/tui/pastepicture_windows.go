package tui

import (
	"bytes"
	"context"
	"image/png"

	"github.com/alixanderthegreat/gordi/internal/screen"
)

// clipboardPNG is the picture on the clipboard, when that is what was copied: nil where there is text too.
func clipboardPNG(context.Context) ([]byte, error) {
	img, err := screen.CopiedPicture()
	if img == nil || err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = png.Encode(&b, img)
	return b.Bytes(), err
}
