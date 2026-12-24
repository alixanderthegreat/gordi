package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/shell"
)

// maxOutputSize is the most of a command's output returned to the model.
const maxOutputSize = 50000

// bashTimeout bounds a command that names no timeout of its own. A var so tests can shorten it.
var bashTimeout = 120 * time.Second

// maxBashTimeout is the longest timeout a command may ask for.
const maxBashTimeout = 10 * time.Minute

// longJobHint is how to run something long where there are no background jobs.
const longJobHint = "A long job needs `timeout`, in seconds: the default is 120, the most 600. "

// shellBackgroundHint is how to leave something running where there are no background jobs.
const shellBackgroundHint = "To leave something running, background it with its output sent to a log: `server > /tmp/server.log 2>&1 &`. "

// leaveRunningHint is shellBackgroundHint as sh has it.
func leaveRunningHint(sh shell.Shell) string {
	if sh.PowerShell {
		return "To leave something running, start it with Start-Process -WindowStyle Hidden, its output sent to a log. "
	}
	return shellBackgroundHint
}

// BashTool returns the definition of the bash tool, whose commands PowerShell runs on Windows. It is called bash
// there too: the permission rules, the sessions and the telemetry know it by that name.
func BashTool() api.Tool { return bashTool(shell.Current()) }

func bashTool(sh shell.Shell) api.Tool {
	t := api.Tool{
		Name: "bash",
		Description: "Run a shell command and return its output (stdout and stderr together). " +
			longJobHint +
			"Read, search and change files with read_file, grep, glob and file_edit, not cat, sed or echo. " +
			"Quote paths that contain spaces. " +
			shellBackgroundHint +
			"Never run `git reset --hard`, `push --force`, `checkout --`, `clean -f` or `branch -D` unless asked to.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"command": {Type: "string", Description: "The command, run with bash -c."},
				"timeout": {Type: "integer", Description: "Seconds before the command is killed (default 120, at most 600). " +
					"Raise it for a build, a test suite, a download or anything else that waits."},
				"why": {Type: "string", Description: "Always give it: what this is for, in a few words. The user sees it above the command."},
			},
			Required: []string{"command"},
		},
	}
	if sh.PowerShell {
		syntax := "This is a Windows machine and the shell is " + sh.Name + ", not bash: write PowerShell. "
		if sh.Old {
			syntax += "It has no `&&` or `||`: put `;` between commands. "
		}
		t.Description = strings.Replace(t.Description, "Run a shell command and return", "Run a PowerShell command and return", 1)
		t.Description = strings.Replace(t.Description, longJobHint, syntax+longJobHint, 1)
		t.Description = strings.Replace(t.Description, shellBackgroundHint, leaveRunningHint(sh), 1)
		t.Description = strings.Replace(t.Description, "not cat, sed or echo", "not Get-Content or Set-Content", 1)
		t.InputSchema.Properties["command"] = api.Property{Type: "string", Description: "The command, in PowerShell."}
	}
	return t
}

// number is a tool input's number, 0 when it isn't one.
func number(v any) float64 {
	switch v := v.(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	}
	return 0
}

// commandTimeout is the bound for one command: its positive `timeout` in seconds, capped at
// maxBashTimeout, or bashTimeout when it gives none usable.
func commandTimeout(input map[string]any) time.Duration {
	secs := number(input["timeout"])
	if secs <= 0 {
		return bashTimeout
	}
	if secs >= maxBashTimeout.Seconds() {
		return maxBashTimeout
	}
	return time.Duration(secs * float64(time.Second))
}

// BackgroundBashTool is BashTool for a session that keeps background jobs.
func BackgroundBashTool() api.Tool { return backgroundBashTool(shell.Current()) }

func backgroundBashTool(sh shell.Shell) api.Tool {
	t := bashTool(sh)
	t.Description = strings.Replace(t.Description, leaveRunningHint(sh),
		"For anything long (a download, a copy, a build, a server, or waiting for something to finish), set `background`: the call returns at once, "+
			"and how the command ended comes to you by itself, even after your turn is over. So never sleep or poll to wait for one: "+
			"do other work, or end your turn. ", 1)
	t.Description = strings.Replace(t.Description, longJobHint,
		fmt.Sprintf("A command still running after %d seconds goes on as a background job. ", int(handOver.Seconds())), 1)
	t.InputSchema.Properties["timeout"] = api.Property{Type: "integer",
		Description: fmt.Sprintf("Seconds before the command is killed, for one to give up on early: under %d.", int(handOver.Seconds()))}
	t.InputSchema.Properties["background"] = api.Property{Type: "boolean",
		Description: "Run the command as a background job, with no timeout. Don't end the command with `&`. See it or stop it with the jobs tool."}
	return t
}

// ExecuteBash runs the bash tool. The command is killed, and everything it started, when ctx ends.
// jobs holds the session's background jobs; nil when it keeps none.
func ExecuteBash(ctx context.Context, input map[string]any, jobs *Jobs) (string, error) {
	command, _ := input["command"].(string)
	if command == "" {
		return "", errors.New("bash: 'command' is required")
	}
	background, _ := input["background"].(bool)
	if background && jobs == nil {
		return "", errors.New("bash: background jobs aren't available in this run")
	}
	if background {
		command = withoutTrailingAmp(command) // the shell would exit at once, and the job with it
	}
	if err := ctx.Err(); err != nil {
		return "", errCancelled
	}

	p, err := startProc(command)
	if err != nil {
		return "", fmt.Errorf("bash: %w", err)
	}
	timeout := commandTimeout(input)
	wait := timeout
	if background {
		wait = jobGrace
	} else if jobs != nil {
		wait = min(timeout, handOver)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	toBackground, leave := jobs.enterFront(p)
	defer leave()

	select {
	case <-p.done:
		return finished(p)
	case <-ctx.Done():
		p.stop()
		out, _ := finished(p)
		return out, errCancelled
	case <-timer.C:
		if background {
			return startedJob(jobs, p, ByModel)
		}
		if wait < timeout {
			return startedJob(jobs, p, ByTime)
		}
		p.stop()
		out, _ := finished(p)
		return out, fmt.Errorf("bash: command timed out after %s; for a command that waits, pass a larger `timeout` (up to %s)",
			timeout, maxBashTimeout)
	case how := <-toBackground:
		return startedJob(jobs, p, how)
	}
}

// errCancelled is a command the user stopped.
var errCancelled = errors.New("bash: cancelled by the user")

// startedJob makes p a background job and says so to the model.
func startedJob(jobs *Jobs, p *proc, how string) (string, error) {
	b, err := jobs.add(p, how)
	if err != nil {
		return "", err
	}
	why := ""
	switch how {
	case ByTime:
		why = fmt.Sprintf("It has run for %s, so it goes on in the background. ", handOver)
	case ByMessage:
		why = "The user wrote to you, so this command goes on in the background. "
	case ByKey:
		why = "The user sent this command to the background. "
	}
	return fmt.Sprintf("%sIt's running as job %d, its output going to %s. You'll be told when it ends, even after your turn is over.",
		why, b.id, p.out.Name()), nil
}

// leadingSleep matches a command that begins by sleeping.
var leadingSleep = regexp.MustCompile(`^\s*(?i:sleep|Start-Sleep)\s+(?i:-s(?:econds)?\s+)?(\d+(?:\.\d+)?)([smh]?)\s*(?:;|&&|\n|$)`)

// minWait is the shortest leading sleep that counts as waiting: a server gets a few seconds to start.
const minWait = 15

// Waits reports whether a bash call sits in the foreground waiting: it begins with a sleep of
// minWait seconds or more.
func Waits(input map[string]any) bool {
	command, _ := input["command"].(string)
	background, _ := input["background"].(bool)
	return !background && sleepsFirst(command)
}

func sleepsFirst(command string) bool {
	m := leadingSleep.FindStringSubmatch(command)
	if m == nil {
		return false
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	return m[2] == "m" || m[2] == "h" || n >= minWait
}

// withoutTrailingAmp is command without an `&` at its end.
func withoutTrailingAmp(command string) string {
	s := strings.TrimSpace(command)
	cut, ok := strings.CutSuffix(s, "&")
	if !ok || strings.HasSuffix(cut, "&") || strings.HasSuffix(cut, `\`) {
		return command
	}
	return strings.TrimSpace(cut)
}

// finished is what a command that has exited wrote, up to maxOutputSize, and how it failed if it
// did. Something it left running writes on, unread, and the file goes when that ends.
func finished(p *proc) (string, error) {
	defer p.discard()
	output := readOutput(p.out)
	long := len(output) > maxOutputSize
	output = plainOutput(output[:min(len(output), maxOutputSize)])
	if long {
		part := ", e.g. `cmd > /tmp/out; sed -n 1,200p /tmp/out`"
		if shell.Current().PowerShell {
			part = " with read_file"
		}
		output += fmt.Sprintf("\n... [output truncated at %d characters; redirect the output to a file "+
			"and read the part you need%s]", maxOutputSize, part)
	}
	select {
	case <-p.done:
	default: // killed, and not gone yet
		return output, nil
	}
	if p.err != nil {
		return output, fmt.Errorf("command exited with error: %w", p.err)
	}
	return output, nil
}

// readOutput is what the command wrote to f, up to just past maxOutputSize, as it stood when bash
// exited.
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
