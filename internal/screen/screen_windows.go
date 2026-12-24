package screen

import (
	"errors"
	"fmt"
	"image"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	getProcessWindowStation    = user32.NewProc("GetProcessWindowStation")
	getUserObjectInformation   = user32.NewProc("GetUserObjectInformationW")
	setThreadDpiAwareness      = user32.NewProc("SetThreadDpiAwarenessContext")
	getWindowDpiAwareness      = user32.NewProc("GetWindowDpiAwarenessContext")
	getSystemMetrics           = user32.NewProc("GetSystemMetrics")
	getDC                      = user32.NewProc("GetDC")
	releaseDC                  = user32.NewProc("ReleaseDC")
	getWindowText              = user32.NewProc("InternalGetWindowText")
	getWindowLong              = user32.NewProc("GetWindowLongW")
	getWindowRect              = user32.NewProc("GetWindowRect")
	isHung                     = user32.NewProc("IsHungAppWindow")
	isIconic                   = user32.NewProc("IsIconic")
	printWindow                = user32.NewProc("PrintWindow")
	openClipboard              = user32.NewProc("OpenClipboard")
	closeClipboard             = user32.NewProc("CloseClipboard")
	getClipboardData           = user32.NewProc("GetClipboardData")
	isClipboardFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")

	createCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	createCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	deleteDC               = gdi32.NewProc("DeleteDC")
	deleteObject           = gdi32.NewProc("DeleteObject")
	selectObject           = gdi32.NewProc("SelectObject")
	bitBlt                 = gdi32.NewProc("BitBlt")
	getObject              = gdi32.NewProc("GetObjectW")
	getDIBits              = gdi32.NewProc("GetDIBits")
)

// Present says whether there is a screen to take: over SSH, or in a service, programs have none.
func Present() bool {
	const (
		uoiFlags   = 1
		wsfVisible = 1
	)
	station, _, _ := getProcessWindowStation.Call()
	var flags struct{ inherit, reserved, flags uint32 }
	ok, _, _ := getUserObjectInformation.Call(station, uoiFlags, uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags), 0)
	return ok != 0 && flags.flags&wsfVisible != 0
}

// Display is the user's desktop.
type Display struct{}

// Open is ready to take the screen.
func Open() (*Display, error) { return &Display{}, nil }

// Close has nothing to let go of.
func (*Display) Close() {}

// realPixels asks for sizes in the screen's own pixels. Windows gives a program that doesn't ask for them smaller
// ones, on a screen that shows things larger, and the picture would be a corner of the whole.
const realPixels = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, -4

// scaled runs f with sizes as a program of this DPI awareness has them.
func scaled(awareness uintptr, f func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if setThreadDpiAwareness.Find() == nil {
		if was, _, _ := setThreadDpiAwareness.Call(awareness); was != 0 {
			defer setThreadDpiAwareness.Call(was) //nolint:errcheck
		}
	}
	f()
}

// draw gives the picture that paint makes on a surface of this size; paint says whether it could.
func draw(width, height int, paint func(screen, surface uintptr) bool) (*image.RGBA, error) {
	if width <= 0 || height <= 0 {
		return nil, errors.New("it has no size")
	}
	screen, _, _ := getDC.Call(0)
	if screen == 0 {
		return nil, errors.New("Windows gave no screen")
	}
	defer releaseDC.Call(0, screen) //nolint:errcheck
	surface, _, _ := createCompatibleDC.Call(screen)
	defer deleteDC.Call(surface) //nolint:errcheck
	bitmap, _, _ := createCompatibleBitmap.Call(screen, uintptr(width), uintptr(height))
	if surface == 0 || bitmap == 0 {
		return nil, errors.New("Windows gave no room for the picture")
	}
	defer deleteObject.Call(bitmap) //nolint:errcheck
	was, _, _ := selectObject.Call(surface, bitmap)
	ok := paint(screen, surface)
	selectObject.Call(surface, was) //nolint:errcheck // its pixels can't be read while it is selected
	if !ok {
		return nil, errors.New("Windows gave no picture; is the screen locked?")
	}
	return pixels(screen, bitmap)
}

// pixels reads a bitmap, whatever its own form is.
func pixels(dc, bitmap uintptr) (*image.RGBA, error) {
	var info struct {
		kind, width, height, stride int32
		planes, bits                uint16
		data                        uintptr
	}
	if n, _, _ := getObject.Call(bitmap, unsafe.Sizeof(info), uintptr(unsafe.Pointer(&info))); n == 0 || info.width <= 0 || info.height <= 0 {
		return nil, errors.New("the picture can't be read")
	}
	header := struct {
		size             uint32
		width, height    int32
		planes, bits     uint16
		compression      uint32
		bytes            uint32
		perX, perY       int32
		used, importants uint32
		_                [3]uint32 // where a palette would go
	}{size: 40, width: info.width, height: -info.height, planes: 1, bits: 32} // a negative height: the top row first
	img := image.NewRGBA(image.Rect(0, 0, int(info.width), int(info.height)))
	rows, _, _ := getDIBits.Call(dc, bitmap, 0, uintptr(info.height), uintptr(unsafe.Pointer(&img.Pix[0])), uintptr(unsafe.Pointer(&header)), 0)
	if int32(rows) != info.height {
		return nil, errors.New("the picture can't be read")
	}
	for i := 0; i < len(img.Pix); i += 4 { // blue first, and nothing said of the fourth
		img.Pix[i], img.Pix[i+2], img.Pix[i+3] = img.Pix[i+2], img.Pix[i], 255
	}
	return img, nil
}

const (
	copyPixels = 0x00CC0020 // SRCCOPY
	layeredToo = 0x40000000 // CAPTUREBLT
)

// Screen is the whole screen as it is now: all the monitors, side by side.
func (*Display) Screen() (img *image.RGBA, err error) {
	scaled(realPixels, func() {
		metric := func(n uintptr) uintptr { v, _, _ := getSystemMetrics.Call(n); return v }
		x, y, width, height := metric(76), metric(77), metric(78), metric(79) // SM_XVIRTUALSCREEN and on
		img, err = draw(int(int32(width)), int(int32(height)), func(screen, surface uintptr) bool {
			ok, _, _ := bitBlt.Call(surface, 0, 0, width, height, screen, x, y, copyPixels|layeredToo)
			return ok != 0
		})
	})
	return img, err
}

// EnumWindows tells a callback, and Windows never lets one go, so there is one, and a turn for each user of it.
var (
	enumMu   sync.Mutex
	enumSeen []windows.HWND
	enumEach = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(w windows.HWND, _ uintptr) uintptr {
			enumSeen = append(enumSeen, w)
			return 1
		})
	})
)

func topWindows() ([]windows.HWND, error) {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumSeen = nil
	if err := windows.EnumWindows(enumEach(), nil); err != nil {
		return nil, fmt.Errorf("Windows doesn't list its windows: %w", err)
	}
	return enumSeen, nil
}

// Windows gives the open windows, front first: those the taskbar would show.
func (*Display) Windows() ([]Window, error) {
	handles, err := topWindows()
	if err != nil {
		return nil, err
	}
	var all []Window
	for _, h := range handles {
		title := windowTitle(h)
		if title == "" || !windows.IsWindowVisible(h) || isTool(h) {
			continue
		}
		var class [64]uint16
		windows.GetClassName(h, &class[0], int32(len(class)))                                //nolint:errcheck
		if name := windows.UTF16ToString(class[:]); name == "Progman" || name == "WorkerW" { // the desktop
			continue
		}
		cloaked := cloak(h)
		if cloaked&^cloakedByShell != 0 { // an app that is only kept ready, with no window to see
			continue
		}
		minimized, _, _ := isIconic.Call(uintptr(h))
		all = append(all, Window{Title: title, Class: programOf(h), Shown: minimized == 0 && cloaked == 0, id: uintptr(h)})
	}
	return all, nil
}

// windowTitle is h's title as Windows keeps it. GetWindowText would ask the window, and wait forever for one of
// this process's own that nobody answers for.
func windowTitle(h windows.HWND) string {
	var text [512]uint16
	getWindowText.Call(uintptr(h), uintptr(unsafe.Pointer(&text[0])), uintptr(len(text))) //nolint:errcheck
	return strings.ToValidUTF8(windows.UTF16ToString(text[:]), "?")
}

// isTool says whether h is a small helper window, which the taskbar leaves out.
func isTool(h windows.HWND) bool {
	const (
		exStyle    = ^uintptr(19) // -20
		toolWindow = 0x80
	)
	style, _, _ := getWindowLong.Call(uintptr(h), exStyle)
	return style&toolWindow != 0
}

const cloakedByShell = 2 // it is on another virtual desktop

// cloak says why a window that calls itself visible isn't, 0 when it is.
func cloak(h windows.HWND) uint32 {
	var why uint32
	if windows.DwmGetWindowAttribute(h, windows.DWMWA_CLOAKED, unsafe.Pointer(&why), 4) != nil {
		return 0
	}
	return why
}

// programOf is the name of the program h belongs to, such as chrome.
func programOf(h windows.HWND) string {
	var pid uint32
	windows.GetWindowThreadProcessId(h, &pid) //nolint:errcheck
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(p) //nolint:errcheck
	var path [windows.MAX_LONG_PATH]uint16
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(p, 0, &path[0], &n) != nil {
		return ""
	}
	name := filepath.Base(windows.UTF16ToString(path[:n]))
	return strings.TrimSuffix(strings.TrimSuffix(name, ".exe"), ".EXE")
}

// Window is a picture of w alone, whatever is in front of it. The window draws itself for it; nothing moves or
// comes to the front.
func (*Display) Window(w Window) (img *image.RGBA, err error) {
	if !w.Shown {
		return nil, fmt.Errorf("%q is minimized or on another desktop, so there is no picture of it", w.Name())
	}
	if hung, _, _ := isHung.Call(w.id); hung != 0 { // it has to draw itself, and would be waited for
		return nil, fmt.Errorf("%q has stopped responding, so there is no picture of it", w.Name())
	}
	var real, all, seen windows.Rect
	seenErr := windows.DwmGetWindowAttribute(windows.HWND(w.id), windows.DWMWA_EXTENDED_FRAME_BOUNDS, unsafe.Pointer(&seen), uint32(unsafe.Sizeof(seen)))
	scaled(realPixels, func() { getWindowRect.Call(w.id, uintptr(unsafe.Pointer(&real))) }) //nolint:errcheck

	// A program that knows nothing of larger screens draws itself small, and Windows enlarges that.
	own := uintptr(realPixels)
	if getWindowDpiAwareness.Find() == nil {
		own, _, _ = getWindowDpiAwareness.Call(w.id)
	}
	scaled(own, func() {
		if ok, _, _ := getWindowRect.Call(w.id, uintptr(unsafe.Pointer(&all))); ok == 0 {
			err = fmt.Errorf("%q closed", w.Name())
			return
		}
		const fullContent = 2 // PW_RENDERFULLCONTENT: what the graphics card draws too, as browsers have it
		img, err = draw(int(all.Right-all.Left), int(all.Bottom-all.Top), func(_, surface uintptr) bool {
			ok, _, _ := printWindow.Call(w.id, surface, fullContent)
			return ok != 0
		})
	})
	if err != nil {
		return nil, err
	}
	// The window's own size takes in a border that isn't seen; what is seen is inside it.
	if seenErr == nil && real.Right > real.Left && real.Bottom > real.Top {
		x := func(v int32) int { return int(v-real.Left) * img.Rect.Dx() / int(real.Right-real.Left) }
		y := func(v int32) int { return int(v-real.Top) * img.Rect.Dy() / int(real.Bottom-real.Top) }
		if in := image.Rect(x(seen.Left), y(seen.Top), x(seen.Right), y(seen.Bottom)).Intersect(img.Rect); !in.Empty() {
			img = cut(img, in)
		}
	}
	return img, nil
}

// cut is the part of img in r, as a picture of its own.
func cut(img *image.RGBA, r image.Rectangle) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := range r.Dy() {
		copy(out.Pix[y*out.Stride:(y+1)*out.Stride], img.Pix[img.PixOffset(r.Min.X, r.Min.Y+y):])
	}
	return out
}

// CopiedPicture is the picture on the clipboard, when that is what was copied: nil where there is text too, or
// no picture.
func CopiedPicture() (*image.RGBA, error) {
	const (
		bitmapFormat = 2
		textFormat   = 13
	)
	has := func(format uintptr) bool { ok, _, _ := isClipboardFormatAvailable.Call(format); return ok != 0 }
	if !has(bitmapFormat) || has(textFormat) {
		return nil, nil
	}
	runtime.LockOSThread() // the clipboard is the thread's while it is open
	defer runtime.UnlockOSThread()
	for try := 0; ; try++ { // one program has it at a time, for a moment
		if ok, _, _ := openClipboard.Call(0); ok != 0 {
			break
		}
		if try == 20 {
			return nil, errors.New("another program is using the clipboard; try again")
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer closeClipboard.Call() //nolint:errcheck
	bitmap, _, _ := getClipboardData.Call(bitmapFormat)
	if bitmap == 0 {
		return nil, errors.New("the copied picture can't be read")
	}
	dc, _, _ := getDC.Call(0)
	defer releaseDC.Call(0, dc) //nolint:errcheck
	return pixels(dc, bitmap)
}
