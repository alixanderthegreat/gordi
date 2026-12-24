//go:build !windows

package tui

import "testing"

func TestPictureOnly(t *testing.T) {
	for types, want := range map[string]bool{
		"TARGETS\nimage/png\ntext/html":       true,
		"TARGETS\nimage/png\nUTF8_STRING":     false, // a spreadsheet's cells come as both
		"text/plain;charset=utf-8\nimage/png": false,
		"TARGETS\nUTF8_STRING\nSTRING":        false,
		"":                                    false,
	} {
		if got := pictureOnly(types); got != want {
			t.Errorf("%q: %v", types, got)
		}
	}
}
