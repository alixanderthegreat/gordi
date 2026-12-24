package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/paths"

	tea "github.com/charmbracelet/bubbletea"
)

// The drawer (Ctrl+P, greatproject #2754): it slides up from the bottom, above the input box, with the
// gopher and more than the status bar has room for. The chat keeps every column, so its rows copy
// clean whether the drawer is open or not.

// panelInfo is the drawer's lines beside the gopher, laid out in columns (renderDrawer).
func (m Model) panelInfo() []string {
	var lines []string
	if m.loop != nil {
		lines = append(lines, headerStyle.Render(shortModel(m.cfg.Model)),
			modelTagStyle.Render(m.cfg.ProviderName+" · "+appVersion))
		lines = append(lines, modelTagStyle.Render(m.modeLabel()))
		if g := m.gauge(); g.Tokens > 0 {
			lines = append(lines, statusStyle.Render(contextText(g)))
			if c := cacheText(g); c != "" && m.state != stateBusy {
				lines = append(lines, warnStyle.Render("idle "+shortDuration(g.Idle)+": cold"))
			}
		}
		if m.counts.calls > 0 {
			label := "last turn"
			if m.state == stateBusy {
				label = "this turn"
			}
			lines = append(lines, statusStyle.Render(label+": "+plural(m.counts.calls, "call")))
			lines = append(lines, statusStyle.Render(" read "+shortCount(m.counts.in)))
			if m.counts.in > 0 && m.counts.cached > 0 {
				lines = append(lines, statusStyle.Render(fmt.Sprintf("  %d%% from cache", m.counts.cached*100/m.counts.in)))
			}
			lines = append(lines, statusStyle.Render(" wrote "+shortCount(m.counts.out)))
		}
		if id := m.loop.Session.ID; id != "" {
			lines = append(lines, statusStyle.Render("session …"+id[max(len(id)-6, 0):]))
		}
	}
	if m.state == stateBusy {
		lines = append(lines, statusStyle.Render("Esc cancel"))
		if m.queued != "" {
			lines = append(lines, statusStyle.Render("a command is queued"))
		} else {
			lines = append(lines, statusStyle.Render("Enter: to next step"))
		}
	}
	if s := m.jobsText(); s != "" {
		lines = append(lines, warnStyle.Render(s))
	}
	if vs := m.voiceStatus(); vs != "" {
		lines = append(lines, statusStyle.Render(vs))
	}
	for _, k := range [][2]string{
		{"Enter", "chat"}, {"?", "search"}, {"Shift+Tab", "mode"}, {"Ctrl+P", "close"}, {"/help", "help & keys"},
	} {
		lines = append(lines, userLabelStyle.Render(k[0])+" "+statusStyle.Render(k[1]))
	}
	return lines
}

// quantSuffix is a quant tag at the name's end, and any short tag after it ("-Q4_K_M-gordi").
var quantSuffix = regexp.MustCompile(`(?i)(\.gguf)$|[-_.](i?q\d\w*|f16|bf16|fp16|fp8)(-[a-z0-9]+)?(\.gguf)?$`)

// shortModel is a model's name in the panel's width: without its org prefix (org/name) and its
// quantization suffix (-Q6_K, .gguf). The full name is /model's.
func shortModel(name string) string {
	base := name[strings.LastIndex(name, "/")+1:]
	if short := quantSuffix.ReplaceAllString(base, ""); short != "" {
		return short
	}
	return base
}

// shortCount is a token count in a few characters: 232k, 2.3k, 812.
func shortCount(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// The drawer's open or shut (Ctrl+P); the choice outlasts the session. It starts shut. The old right
// panel's panel_hidden is left unread: the drawer is a new choice.

type tuiPrefs struct {
	DrawerOpen bool `json:"drawer_open"`
}

// prefsPath is where the TUI's own choices are kept; empty when there's no config directory.
var prefsPath = func() string {
	dir := paths.ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "tui.json")
}

func loadPrefs() tuiPrefs {
	var p tuiPrefs
	if path := prefsPath(); path != "" {
		if b, err := os.ReadFile(path); err == nil {
			json.Unmarshal(b, &p) //nolint:errcheck // a bad file is the defaults
		}
	}
	return p
}

func savePrefs(p tuiPrefs) {
	path := prefsPath()
	if path == "" {
		return
	}
	b, _ := json.Marshal(p)
	os.MkdirAll(filepath.Dir(path), 0o700) //nolint:errcheck
	os.WriteFile(path, b, 0o600)           //nolint:errcheck // losing the choice costs a key press
}

// togglePanel opens or shuts the drawer, and lays the screen out again for it.
func (m Model) togglePanel() (Model, tea.Cmd) {
	m.drawerOpen = !m.drawerOpen
	savePrefs(tuiPrefs{DrawerOpen: m.drawerOpen})
	m = m.resizeViewport()
	return m.startAvatar()
}
