package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ps(ctx context.Context, command string) (string, error) {
	return ExecuteBash(ctx, map[string]any{"command": command}, nil)
}

func TestPowerShell(t *testing.T) {
	for command, want := range map[string]struct{ out, err string }{
		`Write-Output "a ""quoted"" word" 'single $x' "C:\Users"`: {"a \"quoted\" word\nsingle $x\nC:\\Users", ""},
		"Write-Output 'é → 日本'":                                   {"é → 日本", ""},
		"cmd /c exit 7":                                           {"", "exit status 7"},
		"exit 3":                                                  {"", "exit status 3"},
		"cmd /c exit 7; Write-Output on # and a comment":          {"on", ""},
		"Get-Item C:\\not-there":                                  {"C:\\not-there", "exit status 1"},
		"foreach ($i in 1..2) {\n  \"line $i\"\n}":                {"line 1\nline 2", ""},
		"Get-Location":                                            {"Path", ""}, // a table, which comes a moment late
		"[pscustomobject]@{ab=1; cd=2}; cmd /c exit 7":            {"ab cd", "exit status 7"},
		"cmd /c exit 7; [pscustomobject]@{ab=1; cd=2}":            {"ab cd", ""},
		"[pscustomobject]@{ab=1; cd=2}; Get-Item C:\\no":          {"ab cd", "exit status 1"},
		"throw 'gone'":                                            {"gone", "exit status 1"},
		"if (":                                                    {"", "exit status 1"},
		"Read-Host 'name'":                                        {"", "exit status 1"},
		"cmd /c 'echo to stderr 1>&2'":                            {"to stderr", ""},
	} {
		out, err := ps(context.Background(), command)
		out = strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n"))
		if (err == nil) != (want.err == "") || err != nil && !strings.Contains(err.Error(), want.err) || !strings.Contains(out, want.out) {
			t.Errorf("%s\n%q, %v; want %q, %q", command, out, err, want.out, want.err)
		}
	}
}

// Stopping a command stops what it started: here a cmd that would write a file a little later.
func TestPowerShellStopTakesTheTree(t *testing.T) {
	mark, up := filepath.Join(t.TempDir(), "mark"), filepath.Join(t.TempDir(), "up")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for range 200 {
			if _, err := os.Stat(up); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		cancel()
	}()
	began := time.Now()
	if _, err := ps(ctx, `cmd /c "echo x > `+up+` & ping -n 4 127.0.0.1 > nul & echo x > `+mark+`"`); err != errCancelled {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(up); err != nil {
		t.Fatal("it never started")
	}
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("stopped after %s", took)
	}
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(mark); err == nil {
		t.Error("what it started ran on")
	}
}
