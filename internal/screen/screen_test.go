package screen_test

import (
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"

	"github.com/alixanderthegreat/gordi/internal/screen"
	"github.com/alixanderthegreat/gordi/internal/testenv"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// serve starts an X server of the test's own, so nothing shows on anybody's screen.
func serve(t *testing.T) *xgb.Conn {
	t.Helper()
	bin, err := exec.LookPath("Xvfb")
	if err != nil {
		t.Skip("needs Xvfb")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-displayfd", "3", "-screen", "0", "400x300x24", "-nolisten", "tcp")
	cmd.ExtraFiles = []*os.File{w}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() }) //nolint:errcheck
	w.Close()
	number, err := io.ReadAll(io.LimitReader(r, 3))
	if err != nil || len(number) == 0 {
		t.Fatalf("Xvfb gave no display: %v", err)
	}
	t.Setenv("DISPLAY", ":"+strings.TrimSpace(string(number)))
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	conn, err := xgb.NewConn()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	return conn
}

type testWindow struct {
	title, class string
	x, y         int16
	w, h         uint16
	colour       uint32
	hidden       bool
}

// open puts windows on the screen, back to front, each drawing itself in its colour whenever it is asked to,
// and lists them as a window manager does.
func open(t *testing.T, conn *xgb.Conn, windows ...testWindow) {
	t.Helper()
	root := xproto.Setup(conn).DefaultScreen(conn)
	set := func(w xproto.Window, name string, kind xproto.Atom, format byte, data []byte) {
		a, err := xproto.InternAtom(conn, false, uint16(len(name)), name).Reply()
		if err != nil {
			t.Fatal(err)
		}
		n := uint32(len(data)) / (uint32(format) / 8)
		if err := xproto.ChangePropertyChecked(conn, xproto.PropModeReplace, w, a.Atom, kind, format, n, data).Check(); err != nil {
			t.Fatal(err)
		}
	}
	var list []byte
	pens := map[xproto.Window]xproto.Gcontext{}
	for _, w := range windows {
		id, _ := xproto.NewWindowId(conn)
		if err := xproto.CreateWindowChecked(conn, root.RootDepth, id, root.Root, w.x, w.y, w.w, w.h, 0,
			xproto.WindowClassInputOutput, root.RootVisual, xproto.CwEventMask, []uint32{xproto.EventMaskExposure}).Check(); err != nil {
			t.Fatal(err)
		}
		pen, _ := xproto.NewGcontextId(conn)
		xproto.CreateGC(conn, pen, xproto.Drawable(id), xproto.GcForeground, []uint32{w.colour})
		pens[id] = pen
		set(id, "_NET_WM_NAME", xproto.AtomString, 8, []byte(w.title))
		set(id, "WM_CLASS", xproto.AtomString, 8, []byte(strings.ToLower(w.class)+"\x00"+w.class+"\x00"))
		list = append(list, 0, 0, 0, 0)
		xgb.Put32(list[len(list)-4:], uint32(id))
	}
	set(root.Root, "_NET_CLIENT_LIST_STACKING", xproto.AtomWindow, 32, list)
	drawn := make(chan struct{}, 100)
	go func() {
		for {
			ev, err := conn.WaitForEvent()
			if ev == nil && err == nil {
				return
			}
			if e, ok := ev.(xproto.ExposeEvent); ok {
				xproto.PolyFillRectangleChecked(conn, xproto.Drawable(e.Window), pens[e.Window],
					[]xproto.Rectangle{{X: int16(e.X), Y: int16(e.Y), Width: e.Width, Height: e.Height}}).Check() //nolint:errcheck
				drawn <- struct{}{}
			}
		}
	}()
	for i, w := range windows {
		if !w.hidden {
			xproto.MapWindow(conn, xproto.Window(xgb.Get32(list[4*i:])))
			<-drawn
		}
	}
}

const (
	red  = 0xff0000
	blue = 0x2040ff
)

func rgb(v uint32) color.RGBA { return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255} }

func all(img image.Image, want color.RGBA) bool {
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			if color.RGBAModel.Convert(img.At(x, y)) != want {
				return false
			}
		}
	}
	return true
}

func picture(t *testing.T, window string) (image.Image, string) {
	t.Helper()
	path, about, err := tools.Screenshot(window)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !testenv.ModeIs(info, 0o600) {
		t.Errorf("%s: mode %v, %v", path, info.Mode(), err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img, about
}

func TestScreenshot(t *testing.T) {
	conn := serve(t)
	open(t, conn,
		testWindow{title: "Invoices - March", class: "Ledger", x: 10, y: 10, w: 100, h: 80, colour: red},
		testWindow{title: "Away", class: "Mail", w: 50, h: 50, hidden: true},
		testWindow{title: "Notes", class: "Editor", x: 0, y: 0, w: 200, h: 150, colour: blue}, // covers the first
	)

	whole, about := picture(t, "")
	if whole.Bounds() != image.Rect(0, 0, 400, 300) || whole.At(50, 50) != rgb(blue) || whole.At(300, 200) == rgb(blue) {
		t.Errorf("the whole screen: %v, %v at a window, %v beside it", whole.Bounds(), whole.At(50, 50), whole.At(300, 200))
	}
	if want := `Open windows, front first: "Notes (Editor)", "Away (Mail)" (not showing), "Invoices - March (Ledger)"`; !strings.Contains(about, want) {
		t.Errorf("about: %s", about)
	}

	for _, name := range []string{"invoices", "LEDGER"} { // by title, by program
		covered, about := picture(t, name)
		if covered.Bounds() != image.Rect(0, 0, 100, 80) || !all(covered, rgb(red)) {
			t.Errorf("%s: %v, %v in the middle", name, covered.Bounds(), covered.At(50, 40))
		}
		if !strings.HasPrefix(about, `The window "Invoices - March (Ledger)", 100x80, saved as `) {
			t.Errorf("about: %s", about)
		}
	}
	if after, _ := picture(t, ""); after.At(50, 50) != rgb(blue) {
		t.Error("taking a covered window brought it to the front")
	}

	for name, want := range map[string]string{
		"spreadsheet": `no open window has "spreadsheet"`,
		"away":        "minimized or on another workspace",
	} {
		if _, _, err := tools.Screenshot(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// The same picture again is the same file.
	a, _, _ := tools.Screenshot("notes")
	if b, _, err := tools.Screenshot("notes"); err != nil || a != b {
		t.Errorf("twice: %s, %s, %v", a, b, err)
	}
}

func TestMatchingPutsShownWindowsFirst(t *testing.T) {
	got := screen.Matching([]screen.Window{{Title: "a.go", Class: "Editor"}, {Title: "Mail"}, {Title: "b.go", Class: "Editor", Shown: true}}, " editor ")
	if len(got) != 2 || got[0].Title != "b.go" || got[1].Title != "a.go" {
		t.Errorf("%+v", got)
	}
}

// A window is found by the name a list gave it: the live model asked for "Build log (XTerm)", as listed.
func TestMatchingTakesTheListedName(t *testing.T) {
	for _, w := range []screen.Window{
		{Title: "Build log", Class: "XTerm"}, {Title: "Two  spaces", Class: "X"}, {Class: "Untitled"},
		{Title: "Inbox - Mail", Class: "mail"}, {Title: strings.Repeat("long é ", 40), Class: "Browser"},
	} {
		if got := screen.Matching([]screen.Window{w, {Title: "other"}}, w.Name()); len(got) != 1 || got[0].Title != w.Title {
			t.Errorf("%q finds %+v", w.Name(), got)
		}
	}
}

func TestNoScreen(t *testing.T) {
	for _, env := range [][2]string{{"", ""}, {":0", "wayland-0"}} {
		t.Setenv("DISPLAY", env[0])
		t.Setenv("WAYLAND_DISPLAY", env[1])
		if screen.Present() {
			t.Errorf("%v: a screen", env)
		}
		if _, _, err := tools.Screenshot(""); err == nil {
			t.Errorf("%v: a picture", env)
		}
	}
}
