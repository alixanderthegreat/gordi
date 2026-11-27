package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// maxOutputSize is the most of a command's output returned to the model.
const maxOutputSize = 50000

// bashTimeout bounds a command that names no timeout of its own. A var so tests can shorten it.
var bashTimeout = 120 * time.Second

// maxBashTimeout is the longest timeout a command may ask for.
const maxBashTimeout = 10 * time.Minute

// BashTool returns the definition of the bash tool.
func BashTool() api.Tool {
	return api.Tool{
		Name: "bash",
		Description: "Run a shell command and return its output (stdout and stderr together). " +
			"A long job needs `timeout`, in seconds: the default is 120, the most 600. " +
			"Read, search and change files with read_file, grep, glob and file_edit, not cat, sed or echo. " +
			"Quote paths that contain spaces. " +
			"To leave something running, background it with its output sent to a log: `server > /tmp/server.log 2>&1 &`. " +
			"Never run `git reset --hard`, `push --force`, `checkout --`, `clean -f` or `branch -D` unless asked to.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"command": {Type: "string", Description: "The command, run with bash -c."},
				"timeout": {Type: "integer", Description: "Seconds before the command is killed (default 120, at most 600). " +
					"Raise it for a build, a test suite, a download or anything else that waits."},
			},
			Required: []string{"command"},
		},
	}
}

// commandTimeout is the bound for one command: its positive `timeout` in seconds, capped at
// maxBashTimeout, or bashTimeout when it gives none usable.
func commandTimeout(input map[string]any) time.Duration {
	var secs float64
	switch v := input["timeout"].(type) {
	case float64:
		secs = v
	case int:
		secs = float64(v)
	case int64:
		secs = float64(v)
	}
	if secs <= 0 {
		return bashTimeout
	}
	if secs >= maxBashTimeout.Seconds() {
		return maxBashTimeout
	}
	return time.Duration(secs * float64(time.Second))
}

// ExecuteBash runs the bash tool.
func ExecuteBash(input map[string]any) (string, error) {
	command, _ := input["command"].(string)
	if command == "" {
		return "", errors.New("bash: 'command' is required")
	}
	timeout := commandTimeout(input)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// The output goes to a file, not a pipe: a job left running in the background (`server &`)
	// would hold a pipe open, keeping Run waiting, and die of SIGPIPE once it was closed. Unlinked
	// at once, the file goes when the last process writing to it does.
	out, err := os.CreateTemp("", "gordi-bash-*")
	if err != nil {
		return "", fmt.Errorf("bash: %w", err)
	}
	os.Remove(out.Name())
	defer out.Close()

	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Env = rtkEnv(noPromptEnv(os.Environ()))
	detach(cmd) // no terminal, and a timeout kills the whole group
	cmd.Stdout = out
	cmd.Stderr = out

	err = cmd.Run()

	output := readOutput(out)
	if len(output) > maxOutputSize {
		output = output[:maxOutputSize] + fmt.Sprintf("\n... [output truncated at %d characters; redirect the output to a file "+
			"and read the part you need, e.g. `cmd > /tmp/out; sed -n 1,200p /tmp/out`]", maxOutputSize)
	}

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return output, fmt.Errorf("bash: command timed out after %s; for a command that waits, pass a larger `timeout` (up to %s)",
			timeout, maxBashTimeout)
	}
	if err != nil {
		return output, fmt.Errorf("command exited with error: %w", err)
	}
	return output, nil
}

// readOutput is what the command wrote to f, up to just past maxOutputSize, as it stood when bash
// exited; a background job's later writes aren't returned.
func readOutput(f *os.File) string {
	b := make([]byte, maxOutputSize+1)
	n, _ := f.ReadAt(b, 0)
	return string(b[:n])
}

// noPromptEnv is env with git and ssh told never to prompt: the TUI owns the terminal, so a
// prompt would hang or garble it. A GIT_SSH_COMMAND already set is kept.
func noPromptEnv(env []string) []string {
	out := append([]string(nil), env...)
	out = append(out, "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") {
			return out
		}
	}
	return append(out, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
}
