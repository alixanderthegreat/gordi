package tui

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/config"
	"github.com/alixanderthegreat/gordi/internal/runtime"
)

// say appends text as a status block and repaints.
func (m Model) say(text string) (tea.Model, tea.Cmd) {
	m.viewBuf += renderBlock(statusStyle, text)
	return m.refreshViewport(), nil
}

// sayErr appends text as an error block and repaints.
func (m Model) sayErr(text string) (tea.Model, tea.Cmd) {
	m.viewBuf += renderBlock(errorStyle, text)
	return m.refreshViewport(), nil
}

// handleSlashCommand runs a line that starts with "/".
func (m Model) handleSlashCommand(cmd string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return m, nil
	}

	switch fields[0] {
	case "/model":
		m.state = statePicker
		m.pickerCursor = 0
		for i, e := range m.activeModels() {
			if e.id == m.cfg.Model {
				m.pickerCursor = i
				break
			}
		}
		return m, nil

	case "/help":
		return m.openHelp(), nil

	case "/login":
		m.state = stateLoginProvider
		m.login.cursor = 0
		return m, nil

	case "/clear":
		m.loop.ClearSession()
		m.viewBuf = renderBlock(statusStyle, "Session cleared.")
		m.streamBuf = ""
		m.counts = turnCounts{}
		m.gaugeSnap = m.loop.Gauge()
		return m.refreshViewport(), nil

	case "/session-list":
		return m.handleSessionCommand([]string{"/session", "list"})

	case "/theme":
		pref := "auto"
		if len(fields) > 1 {
			pref = fields[1]
		}
		name := ApplyTheme(pref)
		m.cfg.Theme = pref
		m.repaintHistory() // recolor what's already on screen
		msg := fmt.Sprintf("Theme: %s.", name)
		if err := config.WriteProject(&config.Settings{Theme: pref}); err != nil {
			msg += fmt.Sprintf(" (not saved: %v)", err)
		}
		return m.say(msg)

	case "/session":
		return m.handleSessionCommand(fields)
	case "/status":
		return m.handleStatus()
	case "/card":
		return m.say(m.loop.CardText())
	case "/brain":
		return m.startBrain()
	case "/init":
		return m.handleInit()
	case "/cost":
		return m.handleCost()
	case "/config":
		return m.handleConfig(fields)
	case "/compact":
		return m.startCompact()
	case "/voice":
		return m.handleVoiceCommand(fields)
	case "/live":
		return m.handleLiveCommand(fields)
	case "/screenshot":
		window := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cmd), fields[0]))
		return m, func() tea.Msg { return takeScreenshot(window) }
	case "/jobs":
		return m.handleJobsCommand(fields)
	case "/mcp":
		return m.handleMCPCommand(fields)
	case "/exit", "/quit":
		return m, tea.Quit
	}

	return m.sayErr(fmt.Sprintf("Unknown command: %s  (type /help for commands)", fields[0]))
}

// handleSessionCommand handles /session list|save [name]|load <name>.
func (m Model) handleSessionCommand(parts []string) (tea.Model, tea.Cmd) {
	sub := "list"
	if len(parts) > 1 {
		sub = parts[1]
	}

	switch sub {
	case "list":
		metas, err := m.loop.ListSessionsWithMeta()
		if err != nil {
			return m.sayErr(fmt.Sprintf("Error listing sessions: %v", err))
		}
		if len(metas) == 0 {
			return m.say("No saved sessions.")
		}
		return m.say(formatSessionList(metas))

	case "save":
		if len(parts) > 2 {
			m.loop.Session.ID = parts[2]
		}
		if err := m.loop.SaveCurrentSession(); err != nil {
			return m.sayErr(fmt.Sprintf("Error saving session: %v", err))
		}
		return m.say("Session saved: " + m.loop.Session.ID)

	case "load":
		if len(parts) < 3 {
			return m.sayErr("Usage: /session load <name>")
		}
		name := parts[2]
		if err := m.loop.LoadNamedSession(name); err != nil {
			return m.sayErr(fmt.Sprintf("Error loading session %q: %v", name, err))
		}
		m.gaugeSnap = m.loop.Gauge()
		return m.say(fmt.Sprintf("Session loaded: %s (%d messages)", name, m.loop.MessageCount()))
	}

	return m.sayErr(fmt.Sprintf("Unknown /session subcommand %q. Usage: /session list|save|load <name>", sub))
}

// handleStatus shows the provider, model, permission mode, session and token counts.
func (m Model) handleStatus() (tea.Model, tea.Cmd) {
	mode := m.cfg.PermissionMode
	if m.loop.PermManager != nil {
		mode = m.loop.PermManager.Mode.String()
	} else if mode == "" {
		mode = "default"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Provider       : %s\n", m.cfg.ProviderName)
	fmt.Fprintf(&b, "Model          : %s\n", m.cfg.Model)
	fmt.Fprintf(&b, "Permission mode: %s\n", mode)
	fmt.Fprintf(&b, "Session ID     : %s\n", m.loop.Session.ID)
	fmt.Fprintf(&b, "Messages       : %d\n", m.loop.MessageCount())
	g := m.gauge()
	fmt.Fprintf(&b, "Context        : %s tokens of history", formatNum(g.Tokens))
	if g.CompactAt > 0 {
		fmt.Fprintf(&b, "; compacts at %s", formatNum(g.CompactAt))
	}
	fmt.Fprintf(&b, " (window %s, less %s kept for the reply)\n", formatNum(g.Window), formatNum(m.cfg.MaxTokens))
	if m.counts.calls > 0 {
		fmt.Fprintf(&b, "Last turn      : %s requests read %s tokens (%s from the cache), wrote %s\n",
			formatNum(m.counts.calls), formatNum(m.counts.in), formatNum(m.counts.cached), formatNum(m.counts.out))
	}
	if g.Idle > 0 {
		cache := "likely warm"
		if g.Cold {
			cache = "cold: the next turn reads the history from scratch"
			if g.CompactsFirst {
				cache += ", so it compacts first"
			}
		}
		fmt.Fprintf(&b, "Cache          : last reply %s ago, %s", shortDuration(g.Idle), cache)
	}
	return m.say(b.String())
}

// handleInit writes a default .gordi/settings.json unless one is already there.
func (m Model) handleInit() (tea.Model, tea.Cmd) {
	err := config.InitProject(m.cfg.Model)
	switch {
	case err == nil:
		return m.say("Created .gordi/settings.json with defaults.")
	case os.IsExist(err):
		return m.say(".gordi/settings.json already exists — no changes made.")
	default:
		return m.sayErr(fmt.Sprintf("init: %v", err))
	}
}

// handleCost shows the usage tracker's summary, or the compaction counters before any turn.
func (m Model) handleCost() (tea.Model, tea.Cmd) {
	c := m.loop.Compaction
	if u := m.loop.Usage; u != nil && u.Turns > 0 {
		text := u.FormatSummary()
		if c.CompactionCount > 0 {
			text += fmt.Sprintf("Compactions    : %d\n", c.CompactionCount)
		}
		return m.say(text)
	}

	return m.say(fmt.Sprintf("Input tokens   : %s\nOutput tokens  : %s\nCompactions    : %d\nCost           : unavailable (no completed turns yet)",
		formatNum(c.TotalInputTokens), formatNum(c.TotalOutputTokens), c.CompactionCount))
}

// handleConfig handles /config, /config KEY and /config KEY VALUE….
func (m Model) handleConfig(parts []string) (tea.Model, tea.Cmd) {
	switch len(parts) {
	case 1:
		var b strings.Builder
		for i, key := range []string{"model", "permissionMode", "maxTokens", "contextWindow", "theme"} {
			if i > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "%-14s = %s", key, m.configGet(key))
		}
		return m.say(b.String())

	case 2:
		key := parts[1]
		val := m.configGet(key)
		if val == "" {
			return m.sayErr("Unknown config key: " + key)
		}
		return m.say(key + " = " + val)
	}

	key, value := parts[1], strings.Join(parts[2:], " ")
	if err := m.configSet(key, value); err != nil {
		return m.sayErr(fmt.Sprintf("config set: %v", err))
	}
	return m.say(fmt.Sprintf("Set %s = %s", key, value))
}

// configGet returns a setting's current value as text, or "" for an unknown key.
func (m Model) configGet(key string) string {
	switch key {
	case "model":
		return m.cfg.Model
	case "permissionMode":
		if m.cfg.PermissionMode == "" {
			return "default"
		}
		return m.cfg.PermissionMode
	case "maxTokens":
		return strconv.Itoa(m.cfg.MaxTokens)
	case "contextWindow":
		return strconv.Itoa(m.cfg.ContextWindow)
	case "theme":
		return m.cfg.Theme
	}
	return ""
}

// configSet changes a setting in memory, then writes it to the project settings.
func (m *Model) configSet(key, value string) error {
	var s config.Settings
	switch key {
	case "model":
		m.cfg.Model = value
		m.loop.Config.Model = value
		s.Model = value
	case "permissionMode":
		m.cfg.PermissionMode = value
		s.PermissionMode = value
	case "contextWindow":
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return fmt.Errorf("contextWindow must be a positive integer, got %q", value)
		}
		m.cfg.ContextWindow = n
		m.loop.Config.ContextWindow = n
		// Settings has no contextWindow field: the write below changes nothing on disk.
	case "theme":
		m.cfg.Theme = value
		ApplyTheme(value)
		m.repaintHistory()
		s.Theme = value
	default:
		return fmt.Errorf("unknown config key %q (valid: model, permissionMode, contextWindow, theme)", key)
	}
	return config.WriteProject(&s)
}

// formatSessionList lays out saved sessions as a fixed-width table.
func formatSessionList(metas []runtime.SessionMeta) string {
	const row = "%-40s  %-19s  %6s  %8s  %8s\n"
	var b strings.Builder
	fmt.Fprintf(&b, row, "ID", "Updated", "Msgs", "In tok", "Out tok")
	b.WriteString(strings.Repeat("-", 90) + "\n")
	for _, s := range metas {
		id := s.ID
		if len(id) > 38 {
			id = id[:35] + "..."
		}
		fmt.Fprintf(&b, row, id, s.UpdatedAt.Format("2006-01-02 15:04:05"),
			strconv.Itoa(s.MessageCount), formatNum(s.TotalInputTokens), formatNum(s.TotalOutputTokens))
	}
	return b.String()
}

// formatNum writes n in decimal with a comma between each group of three digits.
func formatNum(n int) string {
	digits := strconv.Itoa(n)
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	lead := len(digits) % 3
	if lead == 0 {
		lead = 3
	}
	b.WriteString(digits[:lead])
	for i := lead; i < len(digits); i += 3 {
		b.WriteByte(',')
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

// truncate cuts s to n runes, marking the cut with an ellipsis.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
