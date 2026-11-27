package context

import (
	"bufio"
	"fmt"
	"github.com/alixanderthegreat/gordi/internal/paths"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// stable.go: the context that doesn't change from one message to the next - the instruction files
// (GORDI.md), the skills on offer, and the memory index - for the system prompt, where
// it's sent once and cached. The per-message block (assembler.go) carries only what changes: the
// clock and git status.

const (
	maxInstructionBytes = 20 * 1024
	maxMemoryIndexBytes = 8 * 1024
)

// instructionNames are the files read from each directory: GORDI.md only, so the prompt starts
// from a clean base and grows only by what's put in a GORDI.md on purpose.
var instructionNames = []string{"GORDI.md"}

// MachineFile is this machine's GORDI.md, next to Gordi's config: what this machine has - its
// tools among them (tools.go). It's per machine and in no checkout, so a project copied to another
// machine can't bring this one's tools with it.
func MachineFile() string {
	return filepath.Join(paths.ConfigDir(), "GORDI.md")
}

// dirsDown is the directories from home (or the filesystem root, outside home) down to workDir,
// outermost first - so a project's own instructions come after, and refine, those above it.
func dirsDown(workDir string) []string {
	home, _ := os.UserHomeDir()
	abs, err := filepath.Abs(workDir)
	if err != nil {
		return []string{workDir}
	}
	var up []string
	for d := abs; ; d = filepath.Dir(d) {
		up = append(up, d)
		if d == home || d == filepath.Dir(d) {
			break
		}
	}
	for i, j := 0, len(up)-1; i < j; i, j = i+1, j-1 {
		up[i], up[j] = up[j], up[i]
	}
	return up
}

// instructionPaths is every instruction file that applies to workDir: this machine's GORDI.md,
// then each directory's from home down.
func instructionPaths(workDir string) []string {
	paths := []string{MachineFile()}
	for _, d := range dirsDown(workDir) {
		for _, n := range instructionNames {
			if p := filepath.Join(d, n); p != paths[0] {
				paths = append(paths, p)
			}
		}
	}
	return paths
}

// Instructions is the text of the instruction files that exist, each headed by its path.
func Instructions(workDir string) string {
	var parts []string
	total := 0
	for _, p := range instructionPaths(workDir) {
		data, err := os.ReadFile(p)
		if err != nil || len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		text := string(data)
		if room := maxInstructionBytes - total; len(text) > room {
			if room <= 0 {
				break
			}
			text = text[:room] + "\n... (truncated)"
		}
		total += len(text)
		parts = append(parts, fmt.Sprintf("## %s\n\n%s", tildePath(p), strings.TrimSpace(text)))
	}
	return strings.Join(parts, "\n\n")
}

// Skill is one SKILL.md: what it's for, and where to read it.
type Skill struct {
	Name, Description, Path string
}

// skillDirs is where skills live: the user's in ~/.config/gordi/skills, then each directory's
// .gordi/skills from home down.
func skillDirs(workDir string) []string {
	dirs := []string{filepath.Join(paths.ConfigDir(), "skills")}
	for _, d := range dirsDown(workDir) {
		if s := filepath.Join(d, ".gordi", "skills"); s != dirs[0] {
			dirs = append(dirs, s)
		}
	}
	return dirs
}

// Skills finds the skills that apply to workDir, a nearer one replacing a same-named one further up.
func Skills(workDir string) []Skill {
	byName := map[string]Skill{}
	for _, dir := range skillDirs(workDir) {
		matches, _ := filepath.Glob(filepath.Join(dir, "*", "SKILL.md"))
		for _, p := range matches {
			name, desc := skillHeader(p)
			if name == "" {
				name = filepath.Base(filepath.Dir(p))
			}
			if desc == "" {
				continue // without a description there's no telling when to use it
			}
			byName[name] = Skill{Name: name, Description: desc, Path: p}
		}
	}
	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// skillHeader reads name and description from a SKILL.md's frontmatter.
func skillHeader(path string) (name, desc string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if !sc.Scan() || strings.TrimSpace(sc.Text()) != "---" {
		return "", ""
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "---" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "name":
			name = v
		case "description":
			desc = v
		}
	}
	if sc.Err() != nil {
		return "", ""
	}
	return name, desc
}

// MemoryDir is where memories are kept: one file each, indexed by MEMORY.md.
func MemoryDir() string {
	if d := paths.Env("MEMORY_DIR"); d != "" {
		return d
	}
	return filepath.Join(paths.StateDir(), "memory")
}

// Stable is the system prompt's context block: instructions, skills, memory.
func Stable(workDir string) string {
	sec := StableSections(workDir)
	var sections []string
	for _, s := range []string{sec.Instructions, sec.Skills, sec.Memory} {
		if s != "" {
			sections = append(sections, s)
		}
	}
	return strings.Join(sections, "\n\n")
}

// Sections is Stable's text in its three parts, with what each was made from - for the
// card (Gordi's /card and gordi_card), which reports their sizes.
type Sections struct {
	Instructions, Skills, Memory string
	InstructionFiles             []string // the files read, ~-relative
	SkillCount, MemoryLines      int
}

// StableSections builds Stable's parts.
func StableSections(workDir string) Sections {
	var sec Sections
	if ins := Instructions(workDir); ins != "" {
		sec.Instructions = "# Instructions\n\nFollow these; the ones further down are closer to this project and win.\n\n" + ins
		if note := missingToolsNote(); note != "" {
			sec.Instructions += "\n\n" + note
		}
	}
	for _, p := range instructionPaths(workDir) {
		if data, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			sec.InstructionFiles = append(sec.InstructionFiles, tildePath(p))
		}
	}
	if skills := Skills(workDir); len(skills) > 0 {
		var b strings.Builder
		b.WriteString("# Skills\n\nRead a skill's file before using it.\n")
		for _, s := range skills {
			fmt.Fprintf(&b, "\n- %s: %s (%s)", s.Name, s.Description, tildePath(s.Path))
		}
		sec.Skills = b.String()
		sec.SkillCount = len(skills)
	}
	dir := MemoryDir()
	index := ""
	if data, err := os.ReadFile(filepath.Join(dir, "MEMORY.md")); err == nil {
		index = strings.TrimSpace(string(data))
		if len(index) > maxMemoryIndexBytes {
			index = index[:maxMemoryIndexBytes] + "\n... (truncated)"
		}
	}
	mem := "# Memory\n\n" +
		tildePath(dir) + ": one file per fact, indexed in MEMORY.md. Save what will matter again; " +
		"read a file when its line is relevant."
	if index != "" {
		mem += "\n\nMEMORY.md:\n" + index
		for _, line := range strings.Split(index, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "- ") {
				sec.MemoryLines++
			}
		}
	} else {
		mem += "\n\n(No memories yet.)"
	}
	sec.Memory = mem
	return sec
}

// StableMtimes fingerprints everything Stable reads, so a cache knows when to rebuild it.
func StableMtimes(workDir string) map[string]int64 {
	out := map[string]int64{}
	stat := func(p string) {
		if info, err := os.Stat(p); err == nil {
			out[p] = info.ModTime().UnixNano()
		}
	}
	for _, p := range instructionPaths(workDir) {
		stat(p)
	}
	for _, d := range skillDirs(workDir) {
		stat(d)
		matches, _ := filepath.Glob(filepath.Join(d, "*", "SKILL.md"))
		for _, p := range matches {
			stat(p)
		}
	}
	stat(filepath.Join(MemoryDir(), "MEMORY.md"))
	return out
}

// tildePath shows a path under home as ~/...
func tildePath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}
