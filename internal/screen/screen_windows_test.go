package screen_test

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/alixanderthegreat/gordi/internal/screen"
	"github.com/alixanderthegreat/gordi/internal/testenv"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
)

func call(dll *windows.LazyDLL, name string, args ...uintptr) uintptr {
	v, _, _ := dll.NewProc(name).Call(args...)
	return v
}

func str(s string) uintptr { return uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(s))) }

type testWindow struct {
	title      string
	x, y, w, h int
	colour     uint32 // blue, green, red from the top, as Windows has it
	top        bool   // in front of every other window
	minimized  bool
}

const (
	red  = 0x0000E0
	blue = 0xE00000
)

func rgb(c uint32) color.RGBA { return color.RGBA{uint8(c), uint8(c >> 8), uint8(c >> 16), 255} }

// open puts windows on the screen without taking the keyboard from anybody, until the test ends.
func open(t *testing.T, all ...testWindow) {
	t.Helper()
	ready, done := make(chan bool), make(chan struct{})
	var thread uint32
	go func() {
		defer close(done)
		runtime.LockOSThread() // windows live on the thread that made them
		thread = windows.GetCurrentThreadId()
		ok := true
		for _, w := range all {
			class := struct {
				size, style              uint32
				proc                     uintptr
				extraClass, extra        int32
				instance, icon, cursor   uintptr
				brush, menu, name, small uintptr
			}{proc: user32.NewProc("DefWindowProcW").Addr(), brush: call(gdi32, "CreateSolidBrush", uintptr(w.colour)), name: str("gordi test " + w.title)}
			class.size = uint32(unsafe.Sizeof(class))
			call(user32, "RegisterClassExW", uintptr(unsafe.Pointer(&class)))
			const caption, noActivate, topmost = 0x00CF0000, 0x08000000, 0x8
			style, show := uintptr(noActivate), uintptr(4) // SW_SHOWNOACTIVATE
			if w.top {
				style |= topmost
			}
			if w.minimized {
				show = 7 // SW_SHOWMINNOACTIVE
			}
			h := call(user32, "CreateWindowExW", style, class.name, str(w.title), caption, uintptr(w.x), uintptr(w.y), uintptr(w.w), uintptr(w.h), 0, 0, 0, 0)
			// No fading in, to wait for.
			yes := int32(1)
			windows.DwmSetWindowAttribute(windows.HWND(h), windows.DWMWA_TRANSITIONS_FORCEDISABLED, unsafe.Pointer(&yes), 4) //nolint:errcheck
			call(user32, "ShowWindow", h, show)
			call(user32, "UpdateWindow", h)
			ok = ok && h != 0
			defer call(user32, "DestroyWindow", h)
		}
		ready <- ok
		var msg [16]uintptr
		for int32(call(user32, "GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0)) > 0 {
			call(user32, "DispatchMessageW", uintptr(unsafe.Pointer(&msg)))
		}
	}()
	if !<-ready {
		t.Fatal("no window could be made")
	}
	t.Cleanup(func() {
		const quit = 0x12
		call(user32, "PostThreadMessageW", uintptr(thread), quit, 0, 0)
		<-done
	})
}

// share is how much of img is c.
func share(img image.Image, c color.RGBA) float64 {
	b, n := img.Bounds(), 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if color.RGBAModel.Convert(img.At(x, y)) == c {
				n++
			}
		}
	}
	return float64(n) / float64(b.Dx()*b.Dy())
}

func load(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !testenv.ModeIs(info, 0o600) {
		t.Errorf("%s: %v", path, err)
	}
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func TestScreenshot(t *testing.T) {
	if !screen.Present() {
		t.Skip("needs a desktop")
	}
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	open(t,
		testWindow{title: "Gordi test invoices", x: 140, y: 140, w: 300, h: 240, colour: red},
		testWindow{title: "Gordi test away", x: 100, y: 100, w: 300, h: 240, colour: red, minimized: true},
		testWindow{title: "Gordi test notes", x: 100, y: 100, w: 400, h: 340, colour: blue, top: true}, // covers the first
	)

	// The whole screen stays in memory: it is somebody's.
	d, err := screen.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var whole *image.RGBA
	var seen map[color.RGBA]int
	for range 20 { // until the windows have drawn themselves
		if whole, err = d.Screen(); err != nil {
			t.Fatal(err)
		}
		seen = map[color.RGBA]int{}
		for i := 0; i < len(whole.Pix); i += 4 {
			seen[color.RGBA{whole.Pix[i], whole.Pix[i+1], whole.Pix[i+2], whole.Pix[i+3]}]++
		}
		if seen[rgb(blue)] >= 50_000 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if seen[rgb(blue)] < 50_000 || seen[rgb(red)] > 1000 {
		t.Errorf("%v: %d of the front window, %d of the covered one", whole.Rect, seen[rgb(blue)], seen[rgb(red)])
	}

	list, err := d.Windows()
	if err != nil {
		t.Fatal(err)
	}
	var ours []string
	for _, w := range screen.Matching(list, "gordi test") {
		if !strings.HasPrefix(w.Class, "screen") {
			t.Errorf("%s is said to be of %q", w.Title, w.Class)
		}
		ours = append(ours, w.Title)
	}
	if got := strings.Join(ours, ", "); got != "Gordi test notes, Gordi test invoices, Gordi test away" {
		t.Errorf("windows: %s", got)
	}

	var covered image.Image
	var about string
	for range 20 {
		var path string
		if path, about, err = tools.Screenshot("test INVOICES"); err != nil {
			t.Fatal(err)
		}
		if covered = load(t, path); share(covered, rgb(red)) > 0.8 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	// All of it is there and nothing else, also on a screen that shows things larger: below the title it is red.
	if b := covered.Bounds(); b.Dx() < 250 || b.Dy() < 200 || share(covered, rgb(red)) < 0.8 || share(covered, color.RGBA{A: 255}) > 0.02 {
		t.Errorf("the covered window: %v, %.2f red", b, share(covered, rgb(red)))
	}
	if !strings.HasPrefix(about, `The window "Gordi test invoices`) {
		t.Errorf("about: %s", about)
	}

	for name, want := range map[string]string{"no such window here": "no open window has", "gordi test away": "minimized"} {
		if _, _, err := tools.Screenshot(name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The clipboard is the user's, so this one has a clipboard of its own: that of a window station nobody sees,
// in a process of its own, since a process moves to one whole.
func TestCopiedPicture(t *testing.T) {
	if os.Getenv("GORDI_TEST_CLIPBOARD") == "" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(self, "-test.run=^TestCopiedPicture$", "-test.v")
		cmd.Env = append(os.Environ(), "GORDI_TEST_CLIPBOARD=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	runtime.LockOSThread()
	const everything = 0x10000000 // GENERIC_ALL
	station := call(user32, "CreateWindowStationW", 0, 0, everything, 0)
	if station == 0 || call(user32, "SetProcessWindowStation", station) == 0 {
		t.Fatal("no window station of its own")
	}
	desktop := call(user32, "CreateDesktopW", str("test"), 0, 0, 0, everything, 0)
	if desktop == 0 || call(user32, "SetThreadDesktop", desktop) == 0 {
		t.Fatal("no desktop of its own")
	}
	if screen.Present() {
		t.Fatal("this is somebody's screen, and clipboard")
	}

	put := func(format uintptr, data []byte) {
		const moveable = 2
		m := call(kernel32, "GlobalAlloc", moveable, uintptr(len(data)))
		p := call(kernel32, "GlobalLock", m)
		call(kernel32, "RtlMoveMemory", p, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
		call(kernel32, "GlobalUnlock", m)
		if call(user32, "SetClipboardData", format, m) == 0 {
			t.Fatal("nothing copied")
		}
	}
	// 3x2, 24 bits, the bottom row first and each filled up to 4 bytes: as programs copy pictures.
	dib := make([]byte, 40)
	for i, v := range []uint32{40, 3, 2, 1 | 24<<16} {
		binary.LittleEndian.PutUint32(dib[i*4:], v)
	}
	dib = append(dib,
		0, 0, 255, 0, 0, 255, 0, 0, 255, 0, 0, 0, // red
		255, 0, 0, 0, 255, 0, 255, 255, 255, 0, 0, 0) // blue, green, white
	const dibFormat, textFormat = 8, 13
	for _, tc := range []struct {
		name          string
		picture, text bool
	}{{"nothing", false, false}, {"a picture", true, false}, {"text", false, true}, {"cells, which come as both", true, true}} {
		if call(user32, "OpenClipboard", 0) == 0 {
			t.Fatal("no clipboard")
		}
		call(user32, "EmptyClipboard")
		if tc.picture {
			put(dibFormat, dib)
		}
		if tc.text {
			put(textFormat, []byte{'h', 0, 'i', 0, 0, 0})
		}
		call(user32, "CloseClipboard")

		img, err := screen.CopiedPicture()
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
		if want := tc.picture && !tc.text; (img != nil) != want {
			t.Errorf("%s: a picture is %v", tc.name, img != nil)
		}
		if img == nil {
			continue
		}
		if img.Rect != image.Rect(0, 0, 3, 2) || img.RGBAAt(0, 0) != (color.RGBA{0, 0, 255, 255}) || img.RGBAAt(1, 0) != (color.RGBA{0, 255, 0, 255}) || img.RGBAAt(2, 1) != (color.RGBA{255, 0, 0, 255}) {
			t.Errorf("%s: %v %v", tc.name, img.Rect, img.Pix)
		}
	}
}
