package context

import (
	"maps"
	"strings"
	"sync"
)

// Assembler builds the context each turn starts with. It is safe for concurrent use.
type Assembler struct {
	WorkDir string

	mu     sync.Mutex
	stable string           // Stable(WorkDir) as last read
	mtimes map[string]int64 // StableMtimes(WorkDir) at that read; nil before the first
}

// NewAssembler makes an assembler for workDir.
func NewAssembler(workDir string) *Assembler {
	return &Assembler{WorkDir: workDir}
}

// Assemble is what changes each turn: the system info and, in a repository, its git status.
func (a *Assembler) Assemble() string {
	var parts []string
	if s := SystemInfo(a.WorkDir); s != "" {
		parts = append(parts, s)
	}
	if g := GitStatus(a.WorkDir); g != "" {
		parts = append(parts, "# Git Status\n\n"+g)
	}
	return strings.Join(parts, "\n\n")
}

// Stable is Stable(WorkDir), rebuilt only when a file it reads has changed, so the system
// prompt stays byte-identical between edits.
func (a *Assembler) Stable() string {
	now := StableMtimes(a.WorkDir)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mtimes == nil || !maps.Equal(a.mtimes, now) {
		a.stable = Stable(a.WorkDir)
		a.mtimes = now
	}
	return a.stable
}
