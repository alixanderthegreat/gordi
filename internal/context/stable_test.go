package context

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skill(name, desc string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n"
}

// TestStableContext: GORDI.md from the machine's, then home down to the working directory, nearest
// last; other tools' instruction files and folders never; skills from ~/.config/gordi/skills and
// every .gordi/skills on the way down, a nearer one replacing a same-named one; the memory index.
func TestStableContext(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("GORDI_MEMORY_DIR", filepath.Join(home, ".local", "share", "gordi", "memory"))
	proj := filepath.Join(home, "src", "proj")
	work := filepath.Join(proj, "cmd", "tool")
	os.MkdirAll(work, 0o755)

	write(t, MachineFile(), "GLOBAL: be brief.")
	write(t, filepath.Join(proj, "GORDI.md"), "PROJECT: git remotes over HTTP.")
	write(t, filepath.Join(work, "GORDI.md"), "SUBDIR: keep the tests next to the code.")
	write(t, filepath.Join(proj, "CLAUDE.md"), "OTHERTOOL: project.")
	write(t, filepath.Join(home, ".claude", "skills", "stray", "SKILL.md"), skill("stray", "OTHERTOOL skill"))
	write(t, filepath.Join(proj, ".claude", "skills", "stray2", "SKILL.md"), skill("stray2", "OTHERTOOL skill"))
	write(t, filepath.Join(home, ".config", "gordi", "skills", "review", "SKILL.md"), skill("review", "run a review checklist"))
	write(t, filepath.Join(home, ".config", "gordi", "skills", "deploy", "SKILL.md"), skill("deploy", "the old way"))
	write(t, filepath.Join(proj, ".gordi", "skills", "deploy", "SKILL.md"), skill("deploy", "build and tag a release"))
	write(t, filepath.Join(home, ".config", "gordi", "skills", "nodesc", "SKILL.md"), "no frontmatter at all")
	write(t, filepath.Join(home, ".local", "share", "gordi", "memory", "MEMORY.md"), "- [Tabs](tabs.md) - the project indents with tabs")

	s := filepath.ToSlash(Stable(work))
	g, p, c := strings.Index(s, "GLOBAL"), strings.Index(s, "PROJECT"), strings.Index(s, "SUBDIR")
	if g < 0 || p < 0 || c < 0 || !(g < p && p < c) {
		t.Errorf("instructions missing or out of order (global %d, project %d, subdir %d):\n%s", g, p, c, s)
	}
	if strings.Contains(s, "OTHERTOOL") {
		t.Errorf("another tool's files reached Gordi's prompt:\n%s", s)
	}
	if !strings.Contains(s, "- deploy: build and tag a release (~/src/proj/.gordi/skills/deploy/SKILL.md)") || strings.Contains(s, "the old way") {
		t.Errorf("the project's deploy skill should replace the global one:\n%s", s)
	}
	if !strings.Contains(s, "- review: run a review checklist") || strings.Contains(s, "nodesc") {
		t.Errorf("skills index wrong:\n%s", s)
	}
	if !strings.Contains(s, "- [Tabs](tabs.md) - the project indents with tabs") {
		t.Errorf("memory index missing:\n%s", s)
	}
}

// TestStableCachedUntilAFileChanges: the block holds still - so the system prompt and its cache do -
// until one of its files changes.
func TestStableCachedUntilAFileChanges(t *testing.T) {
	home := t.TempDir()
	testenv.SetHome(t, home)
	t.Setenv("GORDI_MEMORY_DIR", filepath.Join(home, "mem"))
	write(t, filepath.Join(home, "GORDI.md"), "first")
	a := NewAssembler(home)
	if !strings.Contains(a.Stable(), "first") || a.Stable() != a.Stable() {
		t.Fatal("stable block not stable")
	}
	time.Sleep(10 * time.Millisecond)
	write(t, filepath.Join(home, "GORDI.md"), "second")
	if !strings.Contains(a.Stable(), "second") {
		t.Errorf("an edited GORDI.md wasn't picked up")
	}
	if strings.Contains(a.Assemble(), "second") {
		t.Errorf("instructions still ride in the per-message block")
	}
}
