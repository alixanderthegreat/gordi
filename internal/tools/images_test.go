package tools

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestImagePathsIn: a dropped image's path is found in each form a terminal pastes it, and
// nothing else is: not a missing file, not a text file, not a sentence with an apostrophe.
func TestImagePathsIn(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "shot.png")
	spaced := filepath.Join(dir, "my shot.JPG")
	notes := filepath.Join(dir, "notes.txt")
	for _, p := range []string{plain, spaced, notes} {
		os.WriteFile(p, []byte("x"), 0o644)
	}
	forms := map[string][]string{
		"what's in " + plain + "?":                         {plain},
		"look at '" + spaced + "' please":                  {spaced},
		`look at "` + spaced + `"`:                         {spaced},
		"file://" + strings.ReplaceAll(spaced, " ", "%20"): {spaced},
		plain + " and " + plain + " again":                 {plain},
		"compare " + plain + ", " + "'" + spaced + "'":     {plain, spaced},
		notes + " and " + filepath.Join(dir, "gone.png"):   nil,
		"it's what we've got":                              nil,
		"so look at it '" + plain + "  '":                  {plain}, // spaces inside the quotes, seen live
	}
	if windowsPaths {
		forms["file:///"+strings.ReplaceAll(filepath.ToSlash(spaced), " ", "%20")] = []string{filepath.ToSlash(spaced)}
	} else {
		forms["look at "+strings.ReplaceAll(spaced, " ", `\ `)] = []string{spaced}
	}
	for text, want := range forms {
		if got := ImagePathsIn(text); !reflect.DeepEqual(got, want) {
			t.Errorf("ImagePathsIn(%q) = %q, want %q", text, got, want)
		}
	}
}

// A Windows path keeps its backslashes.
func TestShellWordsOfAWindowsPath(t *testing.T) {
	got := shellWords(`see C:\Users\me\a.png and "C:\my shots\b.png"`, false)
	if want := []string{"see", `C:\Users\me\a.png`, "and", `C:\my shots\b.png`}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
}

func TestLoadImage(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	os.WriteFile(png, []byte("\x89PNG fake"), 0o644)
	block, size, err := LoadImage(png)
	if err != nil || block.Type != "image" || block.Source.MediaType != "image/png" || size != 9 || block.Source.Data == "" {
		t.Fatalf("LoadImage: %+v %d %v", block.Source, size, err)
	}
	big := filepath.Join(dir, "big.png")
	os.WriteFile(big, make([]byte, MaxImageBytes+1), 0o644)
	if _, _, err := LoadImage(big); err == nil {
		t.Error("an image over the limit was loaded")
	}
	if _, _, err := LoadImage(filepath.Join(dir, "a.txt")); err == nil {
		t.Error("a non-image was loaded")
	}
}
