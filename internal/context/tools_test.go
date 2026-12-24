package context

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

// gordiMD is a machine GORDI.md listing its tools.
const gordiMD = "# This machine\n\n" +
	"A machine's own notes.\n\n" +
	"- `notatool` - a bullet before the Tools section isn't a tool\n\n" +
	"## Tools on PATH\n\n" +
	"- `jq FILTER [FILE]` - query JSON. `jq -r` prints raw strings and\n" +
	"  `jq -s` reads a stream into one array.\n" +
	"- `rg PATTERN [PATH]` - search file contents.\n" +
	"- To find then filter: `rg --json PATTERN | jq ...`, then read the result.\n" +
	"- `fd PATTERN` (or `fd -e go`) - find files by name.\n" +
	"  - `nested` - an indented bullet is part of the one above, not a tool\n" +
	"- `shellcheck` - lint shell scripts.\n" +
	"* `hyperfine [-w N] CMD` - benchmark a command.\n\n" +
	"## Working here\n\n" +
	"- `go vet ./...` before calling something done - not a tool: another section\n"

func TestToolNames(t *testing.T) {
	want := []string{"jq", "rg", "fd", "shellcheck", "hyperfine"}
	if got := ToolNames(gordiMD); !reflect.DeepEqual(got, want) {
		t.Errorf("ToolNames = %q, want %q", got, want)
	}
	if got := ToolNames("# No tools here\n\n- `ls` - not under a Tools heading\n"); len(got) != 0 {
		t.Errorf("ToolNames with no Tools section = %q, want none", got)
	}
	if got := ToolNames("### Tools\n- `deep` - a Tools heading at any level counts\n"); !reflect.DeepEqual(got, []string{"deep"}) {
		t.Errorf("ToolNames under ### Tools = %q, want [deep]", got)
	}
}

// fakeTools puts each name on a fresh PATH as an executable, and nothing else.
func fakeTools(t *testing.T, names ...string) {
	t.Helper()
	bin := t.TempDir()
	for _, n := range names {
		if runtime.GOOS == "windows" {
			n += ".exe"
		}
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// TestToolsGate: the machine's GORDI.md is read into the instructions, and the tools it lists
// that aren't on PATH are named to the model as missing.
func TestToolsGate(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("GORDI_MEMORY_DIR", filepath.Join(home, "mem"))
	write(t, MachineFile(), gordiMD)
	fakeTools(t, "jq", "rg", "shellcheck")

	tools := Tools()
	if len(tools) != 5 || !tools[0].OnPath || tools[2].OnPath || tools[2].Name != "fd" {
		t.Fatalf("Tools = %+v, want 5 with fd not on PATH", tools)
	}
	s := Stable(home)
	if !strings.Contains(s, "A machine's own notes") {
		t.Errorf("the machine's GORDI.md isn't in the instructions:\n%s", s)
	}
	if !strings.Contains(s, "Not on this machine: `fd`, `hyperfine`.") {
		t.Errorf("missing tools aren't named:\n%s", s)
	}

	fakeTools(t, "jq", "rg", "fd", "shellcheck", "hyperfine")
	if s := Stable(home); strings.Contains(s, "Not on this machine") {
		t.Errorf("with every tool on PATH, none should be named missing:\n%s", s)
	}
}

// TestGordiMDOrder: the machine's GORDI.md first, then a project's; another tool's file never.
func TestGordiMDOrder(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("GORDI_MEMORY_DIR", filepath.Join(home, "mem"))
	proj := filepath.Join(home, "dev", "proj")
	write(t, MachineFile(), "MACHINE")
	write(t, filepath.Join(proj, "CLAUDE.md"), "OTHER-TOOL")
	write(t, filepath.Join(proj, "GORDI.md"), "PROJECT-GORDI")

	s := Stable(proj)
	order := []string{"MACHINE", "PROJECT-GORDI"}
	last := -1
	for _, w := range order {
		i := strings.Index(s, w)
		if i <= last {
			t.Fatalf("%s missing or out of order (want %v):\n%s", w, order, s)
		}
		last = i
	}
	if strings.Contains(s, "OTHER-TOOL") {
		t.Errorf("another tool's instruction file reached Gordi's prompt:\n%s", s)
	}
	if n := strings.Count(s, "MACHINE"); n != 1 {
		t.Errorf("the machine's GORDI.md read %d times, want once", n)
	}
}
