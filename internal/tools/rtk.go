package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// rtk.go: commands through rtk (github.com/rtk-ai/rtk), which runs a command and hands back a
// summary of its output - a failing `go test -v` as the failures alone - so the model reads less
// of what it doesn't need.

// rtkRewriteTimeout bounds asking rtk for its version of a command; past it, the command runs as
// the model gave it.
const rtkRewriteTimeout = 2 * time.Second

// CompressCommand is command as rtk would run it - `git status` as `rtk git status` - and true;
// or command unchanged and false, when rtk isn't on PATH, has no version of it, or doesn't answer
// in time. rtk decides which commands it has a version of, so a new rtk release covers more
// without a change here.
func CompressCommand(command string) (string, bool) {
	if uncompressed(command) {
		return command, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), rtkRewriteTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "rtk", "rewrite", command)
	cmd.Env = rtkEnv(os.Environ())
	out, err := cmd.Output()
	code := 0
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return command, false // not on PATH, or killed by the timeout
		}
		code = exit.ExitCode()
	}
	// rtk rewrite's exit codes: 0 and 3 give its version on stdout (3 is "no permission rule of
	// rtk's matched" - Gordi's own permissions have already passed the command); 1 is no version;
	// 2 is a deny rule of rtk's, which isn't rtk's call to make here, so it runs unchanged.
	if code != 0 && code != 3 {
		return command, false
	}
	rewritten := strings.TrimSuffix(string(out), "\n")
	if strings.TrimSpace(rewritten) == "" || rewritten == command {
		return command, false
	}
	return rewritten, true
}

// uncompressedRE matches a command that runs find anywhere in it. rtk's version of find said
// "... (1 filtered)" where find had found nothing, which reads as a hidden hit, and hid the
// lines it did find; with its recall store off (rtkEnv) they can't be had back. find's output is
// short already, so it runs as written (greatproject #648).
var uncompressedRE = regexp.MustCompile(`(^|[\s;&|(])find\s`)

// uncompressed reports whether command runs as the model wrote it, never through rtk.
func uncompressed(command string) bool { return uncompressedRE.MatchString(command) }

// rtkEnv is env for a command that may go through rtk: rtk keeps no copy of any output (its
// recall store would be a second record of everything the model runs, kept 90 days), sends no
// telemetry, and doesn't warn that its own Claude Code hook isn't installed.
func rtkEnv(env []string) []string {
	return append(append([]string(nil), env...),
		"RTK_RECALL=0", "RTK_TELEMETRY_DISABLED=1", "RTK_SUPPRESS_HOOK_WARNING=1")
}
