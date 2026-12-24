//go:build unix

package tools

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/shell"
)

// TestBashCannotPrompt: a command that asks the terminal for input - as ssh does for a host key or
// password - fails at once instead of taking over the TUI.
func TestBashCannotPrompt(t *testing.T) {
	start := time.Now()
	_, err := ExecuteBash(t.Context(), map[string]any{"command": "read -r answer < /dev/tty && echo got $answer"}, nil)
	if err == nil {
		t.Fatal("reading the terminal should fail: there's no terminal")
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %s: it waited for input", time.Since(start).Round(time.Second))
	}
}

// TestCommandTimeout: the "timeout" input picks the bound, clamped, with the default as fallback.
func TestCommandTimeout(t *testing.T) {
	saved := bashTimeout
	bashTimeout = 30 * time.Second
	defer func() { bashTimeout = saved }()
	for _, c := range []struct {
		name string
		in   map[string]any
		want time.Duration
	}{
		{"absent uses default", map[string]any{}, 30 * time.Second},
		{"positive is honored", map[string]any{"timeout": float64(5)}, 5 * time.Second},
		{"over max is clamped", map[string]any{"timeout": float64(99999)}, maxBashTimeout},
		{"zero falls back", map[string]any{"timeout": float64(0)}, 30 * time.Second},
		{"wrong type falls back", map[string]any{"timeout": "nope"}, 30 * time.Second},
	} {
		if got := commandTimeout(c.in); got != c.want {
			t.Errorf("%s: commandTimeout(%v) = %s, want %s", c.name, c.in, got, c.want)
		}
	}
}

// TestBashPerCallTimeoutOutlivesDefault: a command with its own larger timeout isn't killed by a
// short default, so a long-running command given a longer timeout outlives a 30 s default.
func TestBashPerCallTimeoutOutlivesDefault(t *testing.T) {
	saved := bashTimeout
	bashTimeout = time.Second
	defer func() { bashTimeout = saved }()
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 2; echo done", "timeout": float64(10)}, nil)
	if err != nil || !strings.Contains(out, "done") {
		t.Errorf("out=%q err=%v, want the command to outlive the 1s default", out, err)
	}
}

// TestBashTimeoutKillsChildren: at the time limit the whole command goes, children included - a
// child holding the output open used to keep the tool waiting long past the limit.
func TestBashTimeoutKillsChildren(t *testing.T) {
	saved := bashTimeout
	bashTimeout = time.Second
	defer func() { bashTimeout = saved }()
	start := time.Now()
	_, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 60 & sleep 60"}, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want a timeout", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s after a 1s limit: a child kept it waiting", d.Round(time.Second))
	}
}

// TestBashPromptsOff: git and ssh are told not to prompt; a GIT_SSH_COMMAND already set is kept.
func TestBashPromptsOff(t *testing.T) {
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "echo $GIT_TERMINAL_PROMPT; echo $GIT_SSH_COMMAND"}, nil)
	if err != nil || out != "0\nssh -o BatchMode=yes\n" {
		t.Errorf("env = %q, %v", out, err)
	}
	env := noPromptEnv([]string{"GIT_SSH_COMMAND=ssh -i key"})
	for _, kv := range env {
		if kv == "GIT_SSH_COMMAND=ssh -o BatchMode=yes" {
			t.Errorf("overrode the user's GIT_SSH_COMMAND")
		}
	}
}

// TestBashBackgroundJob: a command that starts something in the background and exits returns at
// once, without an error, and what it started lives on and can still write: it used to hold the
// output pipe until WaitDelay expired, fail the call, and then die of SIGPIPE on its next write.
func TestBashBackgroundJob(t *testing.T) {
	alive := t.TempDir() + "/alive"
	start := time.Now()
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "(sleep 1; echo later; echo ok > " + alive + ") & echo started"}, nil)
	if err != nil || out != "started\n" {
		t.Errorf("out=%q err=%v, want just \"started\" and no error", out, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %s: the background job kept the call waiting", d.Round(100*time.Millisecond))
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, _ := os.ReadFile(alive); string(b) == "ok\n" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background job died after writing to its output")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// The model is told which shell it writes for, and nothing of the other one's.
func TestBashToolSaysItsShell(t *testing.T) {
	sh := shell.Shell{Name: "Windows PowerShell 5.1", PowerShell: true, Old: true}
	for name, tool := range map[string]api.Tool{"plain": bashTool(sh), "background": backgroundBashTool(sh)} {
		if d := tool.Description; !strings.Contains(d, sh.Name) || !strings.Contains(d, "no `&&`") || strings.Contains(d, "/tmp") || strings.Contains(d, "sed") {
			t.Errorf("%s: %s", name, d)
		}
	}
	if d := backgroundBashTool(sh).Description; strings.Contains(d, "Start-Process") || !strings.Contains(d, "`background`") {
		t.Errorf("background: %s", d)
	}
	if d := bashTool(shell.Shell{Name: "bash"}).Description; strings.Contains(d, "PowerShell") {
		t.Errorf("bash: %s", d)
	}
}
