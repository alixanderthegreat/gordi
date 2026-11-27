package tui

import (
	"github.com/alixanderthegreat/gordi/internal/permissions"
)

// sendModeEvent records a permission mode switch - from "start" when Gordi opens - so the telemetry
// shows how long each mode is in force, not just how many turns ran in it.
func (m Model) sendModeEvent(from string) {
	if m.loop == nil {
		return
	}
	m.loop.Telemetry.Send("gordi_mode", map[string]any{
		"session": m.loop.Session.ID,
		"from":    from,
		"to":      m.loop.PermMode(),
	})
}

// nextPermMode cycles through permission modes in a fixed order, used by the
// Shift+Tab "auto-mode" toggle.
func nextPermMode(mode permissions.PermissionMode) permissions.PermissionMode {
	switch mode {
	case permissions.ModeDefault:
		return permissions.ModeAcceptEdits
	case permissions.ModeAcceptEdits:
		return permissions.ModeBypassPermissions
	case permissions.ModeBypassPermissions:
		return permissions.ModePlan
	default:
		return permissions.ModeDefault
	}
}
