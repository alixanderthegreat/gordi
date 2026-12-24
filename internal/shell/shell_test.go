package shell

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestChoose(t *testing.T) {
	none := func(string) (string, error) { return "", errors.New("none") }
	has := func(name string) (string, error) { return `C:\pwsh\` + name, nil }
	if s := choose("linux", none); s.Program != "bash" || s.PowerShell || !slices.Equal(s.Args("ls # all"), []string{"-c", "ls # all"}) {
		t.Errorf("linux: %+v", s)
	}
	if s := choose("windows", none); s.Program != "powershell.exe" || !s.PowerShell || !s.Old {
		t.Errorf("windows: %+v", s)
	}
	s := choose("windows", has)
	if s.Program != `C:\pwsh\pwsh.exe` || !s.PowerShell || s.Old {
		t.Errorf("windows with 7: %+v", s)
	}
	if args := s.Args("ls # all"); !strings.Contains(args[len(args)-1], "\nls # all\n") {
		t.Errorf("the command isn't on lines of its own: %q", args)
	}
}
