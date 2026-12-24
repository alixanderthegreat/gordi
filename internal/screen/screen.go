// Package screen takes pictures of an X11 screen, or of one window on it, by asking the X server itself.
package screen

import (
	"errors"
	"fmt"
	"image"
	"io"
	"log"
	"math/bits"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/xproto"
)

func init() { xgb.Logger = log.New(io.Discard, "", 0) } // it writes to stderr, over the TUI

// Present says whether there is a screen this package can take. Under Wayland there isn't: DISPLAY is
// set there too, for old programs, and that screen is black.
func Present() bool { return os.Getenv("DISPLAY") != "" && os.Getenv("WAYLAND_DISPLAY") == "" }

// Window is an open window.
type Window struct {
	Title, Class string // Class is the program's name for itself, such as Chromium
	Shown        bool   // false: minimized, or on another workspace

	id xproto.Window
}

const nameChars = 100

// Name is the window's title, cut when it is long, and its program where the title doesn't say it.
func (w Window) Name() string {
	title := []rune(strings.Join(strings.Fields(w.Title), " "))
	if len(title) > nameChars {
		title = append(title[:nameChars:nameChars], '…')
	}
	switch {
	case len(title) == 0:
		return w.Class
	case strings.Contains(strings.ToLower(w.Title), strings.ToLower(w.Class)):
		return string(title)
	}
	return string(title) + " (" + w.Class + ")"
}

// Matching gives the windows that part is in the title, the program name or the Name of, whatever its case,
// in the order given but those that are shown first. The Name counts because it is what a list of windows
// shows, and what is read there gets asked for.
func Matching(all []Window, part string) []Window {
	part = strings.ToLower(strings.TrimSpace(part))
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), part) }
	var shown, hidden []Window
	for _, w := range all {
		switch {
		case !has(w.Title) && !has(w.Class) && !has(w.Name()):
		case w.Shown:
			shown = append(shown, w)
		default:
			hidden = append(hidden, w)
		}
	}
	return append(shown, hidden...)
}

// Display is a connection to the X server.
type Display struct {
	conn  *xgb.Conn
	setup *xproto.SetupInfo
	root  xproto.ScreenInfo
}

// Open connects to the server DISPLAY names.
func Open() (*Display, error) {
	conn, err := xgb.NewConn()
	if err != nil {
		return nil, fmt.Errorf("no X11 screen to take: %w", err)
	}
	setup := xproto.Setup(conn)
	return &Display{conn: conn, setup: setup, root: *setup.DefaultScreen(conn)}, nil
}

// Close ends the connection.
func (d *Display) Close() { d.conn.Close() }

// Screen is the whole screen as it is now.
func (d *Display) Screen() (*image.RGBA, error) {
	return d.grab(xproto.Drawable(d.root.Root), int(d.root.WidthInPixels), int(d.root.HeightInPixels), d.root.RootVisual)
}

// Windows gives the open windows, front first, without the desktop and its panels.
func (d *Display) Windows() ([]Window, error) {
	raw := d.property(d.root.Root, "_NET_CLIENT_LIST_STACKING")
	if len(raw) == 0 {
		return nil, errors.New("the window manager doesn't list its windows")
	}
	skip := map[uint32]bool{d.atom("_NET_WM_WINDOW_TYPE_DESKTOP"): true, d.atom("_NET_WM_WINDOW_TYPE_DOCK"): true}
	var all []Window
	for ; len(raw) >= 4; raw = raw[4:] {
		w := Window{id: xproto.Window(xgb.Get32(raw))}
		if kind := d.property(w.id, "_NET_WM_WINDOW_TYPE"); len(kind) >= 4 && skip[xgb.Get32(kind)] {
			continue
		}
		attrs, err := xproto.GetWindowAttributes(d.conn, w.id).Reply()
		if err != nil {
			continue // it closed meanwhile
		}
		w.Shown = attrs.MapState == xproto.MapStateViewable
		title := d.property(w.id, "_NET_WM_NAME")
		if len(title) == 0 {
			title = d.property(w.id, "WM_NAME")
		}
		w.Title = strings.ToValidUTF8(string(title), "?")
		if class := strings.Split(strings.TrimRight(string(d.property(w.id, "WM_CLASS")), "\x00"), "\x00"); len(class) > 0 {
			w.Class = strings.ToValidUTF8(class[len(class)-1], "?")
		}
		all = append(all, w)
	}
	slices.Reverse(all) // the server's list goes from the back
	return all, nil
}

const (
	redrawWait = time.Second           // for a covered window to draw itself
	redrawStep = 80 * time.Millisecond // between looks at whether it still is
)

// Window is a picture of w alone, whatever is in front of it. The server keeps no picture of the parts of a
// window that are covered, unless a compositor runs; redirecting the window makes it keep one, and the
// program draws those parts again. Nothing moves or comes to the front.
func (d *Display) Window(w Window) (*image.RGBA, error) {
	if !w.Shown {
		return nil, fmt.Errorf("%q is minimized or on another workspace, so there is no picture of it", w.Name())
	}
	attrs, err := xproto.GetWindowAttributes(d.conn, w.id).Reply()
	if err != nil {
		return nil, fmt.Errorf("%q closed", w.Name())
	}
	if err := composite.Init(d.conn); err != nil {
		return nil, fmt.Errorf("this X server can't take one window: %w", err)
	}
	// The server refuses the extension's requests until it is told a version.
	if _, err := composite.QueryVersion(d.conn, 0, 4).Reply(); err != nil {
		return nil, err
	}
	if err := composite.RedirectWindowChecked(d.conn, w.id, composite.RedirectAutomatic).Check(); err != nil {
		return nil, err
	}
	defer composite.UnredirectWindow(d.conn, w.id, composite.RedirectAutomatic)

	var last *image.RGBA
	for end := time.Now().Add(redrawWait); ; {
		time.Sleep(redrawStep)
		img, err := d.contents(w.id, attrs.Visual)
		if err != nil {
			return nil, err
		}
		if last != nil && slices.Equal(img.Pix, last.Pix) || time.Now().After(end) {
			return img, nil
		}
		last = img
	}
}

// contents is what a redirected window has drawn.
func (d *Display) contents(id xproto.Window, visual xproto.Visualid) (*image.RGBA, error) {
	size, err := xproto.GetGeometry(d.conn, xproto.Drawable(id)).Reply()
	if err != nil {
		return nil, err
	}
	pixmap, err := xproto.NewPixmapId(d.conn)
	if err != nil {
		return nil, err
	}
	if err := composite.NameWindowPixmapChecked(d.conn, id, pixmap).Check(); err != nil {
		return nil, err
	}
	defer xproto.FreePixmap(d.conn, pixmap)
	return d.grab(xproto.Drawable(pixmap), int(size.Width), int(size.Height), visual)
}

// grab reads a drawable's pixels, which are laid out as visual says.
func (d *Display) grab(from xproto.Drawable, width, height int, visual xproto.Visualid) (*image.RGBA, error) {
	got, err := xproto.GetImage(d.conn, xproto.ImageFormatZPixmap, from, 0, 0, uint16(width), uint16(height), ^uint32(0)).Reply()
	if err != nil {
		return nil, fmt.Errorf("the X server gave no picture: %w", err)
	}
	info, ok := d.visual(visual)
	if !ok || d.bitsPerPixel(got.Depth) != 32 || len(got.Data) < 4*width*height {
		return nil, fmt.Errorf("the screen's colours are in a form Gordi doesn't read (depth %d)", got.Depth)
	}
	at := [4]uint{0, 8, 16, 24}
	if d.setup.ImageByteOrder == xproto.ImageOrderMSBFirst {
		at = [4]uint{24, 16, 8, 0}
	}
	red, green, blue := channel(info.RedMask), channel(info.GreenMask), channel(info.BlueMask)
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < 4*width*height; i += 4 {
		p := got.Data[i : i+4 : i+4]
		v := uint32(p[0])<<at[0] | uint32(p[1])<<at[1] | uint32(p[2])<<at[2] | uint32(p[3])<<at[3]
		o := img.Pix[i : i+4 : i+4]
		o[0], o[1], o[2], o[3] = red(v), green(v), blue(v), 255
	}
	return img, nil
}

// channel reads one colour, as 8 bits, out of a pixel. A screen may give it more bits than that, or fewer.
func channel(mask uint32) func(uint32) uint8 {
	low, n := bits.TrailingZeros32(mask), bits.OnesCount32(mask)
	if n >= 8 {
		shift := low + n - 8
		return func(v uint32) uint8 { return uint8((v & mask) >> shift) }
	}
	most := max(mask>>low, 1)
	return func(v uint32) uint8 { return uint8((v & mask) >> low * 255 / most) }
}

func (d *Display) visual(id xproto.Visualid) (xproto.VisualInfo, bool) {
	for _, depth := range d.root.AllowedDepths {
		for _, v := range depth.Visuals {
			if v.VisualId == id {
				return v, v.Class == xproto.VisualClassTrueColor || v.Class == xproto.VisualClassDirectColor
			}
		}
	}
	return xproto.VisualInfo{}, false
}

func (d *Display) bitsPerPixel(depth byte) byte {
	for _, f := range d.setup.PixmapFormats {
		if f.Depth == depth {
			return f.BitsPerPixel
		}
	}
	return 0
}

func (d *Display) atom(name string) uint32 {
	r, err := xproto.InternAtom(d.conn, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	return uint32(r.Atom)
}

// property is a window's property, nil when it has none by that name.
func (d *Display) property(w xproto.Window, name string) []byte {
	const words = 4096 // of 4 bytes
	r, err := xproto.GetProperty(d.conn, false, w, xproto.Atom(d.atom(name)), xproto.GetPropertyTypeAny, 0, words).Reply()
	if err != nil {
		return nil
	}
	return r.Value
}
