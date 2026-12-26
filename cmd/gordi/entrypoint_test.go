package main

// Tests for the entry point: the built binary, run in a
// throwaway home, never reaching a model.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/testenv"
)

func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "gordi")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

func run(t *testing.T, bin, home string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "PATH=" + os.Getenv("PATH"), "GORDI_TELEMETRY=off", "TERM=dumb"}
	var o, e strings.Builder
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if x, ok := err.(*exec.ExitError); ok {
		code = x.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func TestEntryPoint(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	testenv.Needs(t, "go")
	bin := buildBinary(t)

	home := t.TempDir()
	_, stderr, code := run(t, bin, home, "--help")
	for _, w := range []string{"print-system-prompt", "doctor suggestions", "-permission-mode", "-prompt", "GORDI_MODEL", "GORDI_BASE_URL", "OPENAI_API_KEY"} {
		if !strings.Contains(stderr, w) {
			t.Errorf("--help lacks %q", w)
		}
	}
	if code != 0 {
		t.Errorf("--help exit %d", code)
	}

	_, stderr, code = run(t, bin, home, "--prompt", "hi")
	cfg := filepath.Join(home, ".config", "gordi", "config.json")
	if code != 1 || !strings.Contains(stderr, "Wrote a starter config to "+cfg) || !strings.Contains(stderr, "/login") {
		t.Errorf("first run: %d\n%s", code, stderr)
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatal("no starter config")
	}

	_, stderr, code = run(t, bin, home, "--prompt", "hi")
	if code != 1 || !strings.Contains(stderr, "Error: cannot use --prompt without valid credentials.") || !strings.Contains(stderr, "no credentials found") {
		t.Errorf("no credentials: %d\n%s", code, stderr)
	}

	stdout, _, code := run(t, bin, home, "print-system-prompt")
	if code != 0 || !strings.Contains(stdout, "OS: ") {
		t.Errorf("print-system-prompt: %d %q", code, stdout)
	}

	os.WriteFile(cfg, []byte("{broken"), 0o600)
	_, stderr, code = run(t, bin, home, "--prompt", "hi")
	if code != 1 || !strings.HasPrefix(stderr, "error: ") {
		t.Errorf("broken config: %d\n%s", code, stderr)
	}

	os.WriteFile(cfg, []byte(`{"base_url":"http://127.0.0.1:9/v1"}`), 0o600)
	_, stderr, code = run(t, bin, home, "--prompt", "hi")
	if code != 1 || !strings.Contains(stderr, "base_url is set in "+cfg) {
		t.Errorf("base_url without key: %d\n%s", code, stderr)
	}

	// A key in a config others can read is warned about. (Port 9 is closed: the prompt fails
	// at once, reaching nothing.)
	os.WriteFile(cfg, []byte(`{"base_url":"http://127.0.0.1:9/v1","api_key":"k"}`), 0o644)
	os.Chmod(cfg, 0o644)
	_, stderr, code = run(t, bin, home, "--prompt", "hi")
	if code != 1 || !strings.Contains(stderr, "is mode 0644") || !strings.Contains(stderr, "chmod 600 "+cfg) || !strings.Contains(stderr, "Error: ") {
		t.Errorf("readable config with a key: %d\n%s", code, stderr)
	}
}

// `gordi acp` talks to a program: stdout holds the protocol and nothing else, and a setup that can't work is an
// error that program can show.
func TestACPEntryPoint(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	testenv.Needs(t, "go")
	bin := buildBinary(t)
	home := t.TempDir()
	talk := func() []string {
		t.Helper()
		cmd := exec.Command(bin, "acp")
		cmd.Dir = home
		cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "PATH=" + os.Getenv("PATH"), "GORDI_TELEMETRY=off"}
		cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1}}
{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"` + filepath.ToSlash(home) + `","mcpServers":[]}}
`)
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) != 2 || !strings.Contains(lines[0], `"protocolVersion":1`) {
			t.Fatalf("stdout:\n%s", out)
		}
		return lines
	}
	if got := talk()[1]; !strings.Contains(got, "gordi isn't set up yet") {
		t.Errorf("with no config: %s", got)
	}
	os.MkdirAll(filepath.Join(home, ".config", "gordi"), 0o700)
	os.WriteFile(filepath.Join(home, ".config", "gordi", "config.json"), []byte(`{"base_url":"http://127.0.0.1:9/v1","api_key":"k","model":"local/m"}`), 0o600)
	if got := talk()[1]; !strings.Contains(got, `"sessionId":"session-`) || !strings.Contains(got, "local/m") {
		t.Errorf("set up: %s", got)
	}

	if _, stderr, code := run(t, bin, home, "acp", "extra"); code != 2 || !strings.Contains(stderr, "usage: gordi acp") {
		t.Errorf("an argument it doesn't know: %d %s", code, stderr)
	}
}
