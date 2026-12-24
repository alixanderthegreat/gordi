// Package testenv has what tests need to mean the same on Windows as on Unix.
package testenv

import (
	"io/fs"
	"os/exec"
	"runtime"
	"testing"
)

// SetHome makes dir the user's home folder for the test: HOME, or USERPROFILE on Windows, where a test that set
// only HOME wrote in the real one.
func SetHome(t testing.TB, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}

// ModeIs says whether a file has the permissions want. Windows has none of these: a file there is as private as its
// folder, and the ones in the user's profile are the user's alone.
func ModeIs(info fs.FileInfo, want fs.FileMode) bool {
	return runtime.GOOS == "windows" || info != nil && info.Mode().Perm() == want
}

// NeedsScripts skips a test that writes a shell script and runs it as a program.
func NeedsScripts(t testing.TB) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("runs a shell script as a program")
	}
}

// Needs skips a test where program isn't installed.
func Needs(t testing.TB, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		t.Skip("no " + program)
	}
}
