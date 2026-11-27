package context

import (
	"fmt"
	"os/exec"
	"strings"
)

// maxPorcelain caps the status listing, in bytes.
const maxPorcelain = 500

// gitOutput runs git in dir and returns its trimmed output; a failure is empty output.
func gitOutput(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// GitStatus describes the repository at workDir: branch, changes and recent commits. It is
// empty outside a repository or on a detached HEAD.
func GitStatus(workDir string) string {
	branch := gitOutput(workDir, "branch", "--show-current")
	if branch == "" {
		return ""
	}
	porcelain := gitOutput(workDir, "status", "--porcelain")
	log := gitOutput(workDir, "log", "--oneline", "-n", "5")

	var b strings.Builder
	b.WriteString("Current branch: " + branch + "\n")
	if porcelain == "" {
		b.WriteString("Working tree clean\n")
	} else {
		modified, untracked := 0, 0
		for _, l := range strings.Split(porcelain, "\n") {
			switch {
			case strings.HasPrefix(l, "??"):
				untracked++
			case strings.TrimSpace(l) != "":
				modified++
			}
		}
		if len(porcelain) > maxPorcelain {
			porcelain = porcelain[:maxPorcelain] + "..."
		}
		fmt.Fprintf(&b, "Modified: %d, Untracked: %d\n\nStatus:\n%s", modified, untracked, porcelain)
	}
	if log != "" {
		b.WriteString("\nRecent commits:\n" + log)
	}
	return b.String()
}
