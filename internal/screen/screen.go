// Package screen takes pictures of the screen, or of one window on it, by asking the X server or Windows itself.
package screen

import "strings"

// A Display is the screen to take. Each system has its own: screen_x11.go and screen_windows.go.
//
//	Open() (*Display, error)
//	Screen() (*image.RGBA, error)        all of it, as it is now
//	Windows() ([]Window, error)          the open windows, front first
//	Window(Window) (*image.RGBA, error)  one alone, whatever is in front of it
//	Close()

// Window is an open window.
type Window struct {
	Title, Class string // Class is the program's name for itself, such as Chromium
	Shown        bool   // false: minimized, or on another workspace

	id uintptr // the system's own name for it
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
