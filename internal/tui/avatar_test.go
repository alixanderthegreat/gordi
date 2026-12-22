package tui

import (
	"strings"
	"testing"
)

// TestAvatarFollowsGordi: each state has its own face, and the idle one blinks now and then.
func TestAvatarFollowsGordi(t *testing.T) {
	faces := map[string]avatarState{}
	for _, s := range []avatarState{avatarIdle, avatarThinking, avatarTool, avatarAsking} {
		faces[gridString(avatarGrid(s, 1))] = s
	}
	if len(faces) != 4 {
		t.Errorf("idle, thinking, working and asking share faces: %d distinct of 4", len(faces))
	}
	if gridString(avatarGrid(avatarIdle, avatarBlinkGap)) == gridString(avatarGrid(avatarIdle, 1)) {
		t.Errorf("the idle gopher never blinks")
	}
	if gridString(avatarGrid(avatarSpeaking, 1)) == gridString(avatarGrid(avatarSpeaking, 2)) {
		t.Errorf("the mouth doesn't move while speaking")
	}
	if gridString(avatarGrid(avatarThinking, 0)) == gridString(avatarGrid(avatarThinking, 2)) {
		t.Errorf("the eyes don't drift while thinking")
	}
}

func gridString(g [][]byte) string {
	var rows []string
	for _, r := range g {
		rows = append(rows, string(r))
	}
	return strings.Join(rows, "\n")
}

// TestEarsTwitchWhileWorking: while a tool runs his ears move, one and then the other; at rest
// they stay put.
func TestEarsTwitchWhileWorking(t *testing.T) {
	ears := func(s avatarState, f int) string {
		g := avatarGrid(s, f)
		return string(g[0]) + string(g[1])
	}
	still := ears(avatarIdle, 1)
	if ears(avatarTool, 1) == still || ears(avatarTool, 3) == still || ears(avatarTool, 1) == ears(avatarTool, 3) {
		t.Errorf("the ears don't twitch one and then the other while working")
	}
	if ears(avatarTool, 0) != still || ears(avatarThinking, 1) != still {
		t.Errorf("the ears moved when they should be still")
	}
}
