package context

// Tests for the turn context.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/shell"
	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	testenv.Needs(t, "git")
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func TestGitStatus(t *testing.T) {
	if GitStatus(t.TempDir()) != "" {
		t.Error("not a repo: not empty")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "trunk")
	// No commits yet: the branch is named, the tree is clean, and there is no log.
	if got := GitStatus(dir); got != "Current branch: trunk\nWorking tree clean\n" {
		t.Errorf("unborn branch: %q", got)
	}
}

func TestGitStatusLayout(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "trunk")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	git(t, dir, "add", "a.txt")
	git(t, dir, "commit", "-q", "-m", "first")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "second")

	got := GitStatus(dir)
	re := regexp.MustCompile(`^Current branch: trunk\nWorking tree clean\n\nRecent commits:\n[0-9a-f]+ second\n[0-9a-f]+ first$`)
	if !re.MatchString(got) {
		t.Errorf("clean:\n%q", got)
	}

	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("changed"), 0o644)
	os.WriteFile(filepath.Join(dir, "new1"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "new2"), nil, 0o644)
	got = GitStatus(dir)
	re = regexp.MustCompile(`^Current branch: trunk\nModified: 1, Untracked: 2\n\nStatus:\nM a.txt\n\?\? new1\n\?\? new2\nRecent commits:\n[0-9a-f]+ second\n[0-9a-f]+ first$`)
	if !re.MatchString(got) {
		t.Errorf("dirty:\n%q", got)
	}

	for i := 0; i < 60; i++ {
		os.WriteFile(filepath.Join(dir, "file_with_a_long_name_"+strings.Repeat("x", 3)+string(rune('a'+i%26))+string(rune('a'+i/26))), nil, 0o644)
	}
	got = GitStatus(dir)
	status := got[strings.Index(got, "Status:\n")+len("Status:\n") : strings.Index(got, "\nRecent commits:")]
	if len(status) != 503 || !strings.HasSuffix(status, "...") {
		t.Errorf("long status: %d bytes, ends %q", len(status), status[len(status)-5:])
	}
	if !strings.Contains(got, "Modified: 1, Untracked: 62\n") {
		t.Errorf("counts: %q", got[:80])
	}
}

func TestSystemInfoAndPlatform(t *testing.T) {
	re := regexp.MustCompile(`^cwd: (?:/|[A-Z]:\\)\S* \| \d{4}-\d\d-\d\d \d\d:\d\d:\d\d \S+$`)
	if got := SystemInfo("."); !re.MatchString(got) {
		t.Errorf("system info %q", got)
	}
	if sh := shell.Current(); sh.PowerShell { // whatever SHELL says: Git's tools set it on Windows
		if !strings.HasSuffix(Platform(), "| shell: "+sh.Name) {
			t.Errorf("platform %q", Platform())
		}
		return
	}
	t.Setenv("SHELL", "")
	if !strings.HasSuffix(Platform(), "| shell: unknown") || !strings.HasPrefix(Platform(), "OS: ") || !strings.Contains(Platform(), "/") {
		t.Errorf("platform %q", Platform())
	}
	t.Setenv("SHELL", "/bin/zsh")
	if !strings.HasSuffix(Platform(), "| shell: /bin/zsh") {
		t.Errorf("platform %q", Platform())
	}
}

func TestAssemble(t *testing.T) {
	plain := NewAssembler(t.TempDir())
	if got := plain.Assemble(); !strings.HasPrefix(got, "cwd: ") || strings.Contains(got, "Git Status") {
		t.Errorf("no repo: %q", got)
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "trunk")
	os.WriteFile(filepath.Join(dir, "x"), nil, 0o644)
	git(t, dir, "add", "x")
	git(t, dir, "commit", "-q", "-m", "c")
	a := NewAssembler(dir)
	got := a.Assemble()
	parts := strings.SplitN(got, "\n\n", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "cwd: ") || !strings.HasPrefix(parts[1], "# Git Status\n\nCurrent branch: trunk\n") {
		t.Errorf("repo: %q", got)
	}
	if a.WorkDir != dir {
		t.Error("WorkDir")
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a.Stable() }()
	}
	wg.Wait()
	if a.Stable() != Stable(dir) {
		t.Error("Stable differs from stable.go's")
	}
}
