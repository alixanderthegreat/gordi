package tui

import (
	"regexp"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/shell"
	"github.com/alixanderthegreat/gordi/internal/tools"
	"github.com/alixanderthegreat/gordi/internal/tui/typeset"
)

// jobs.go: commands running in the background. Ctrl+B sends the running one there, and so does a
// message typed while it runs, so the model reads it now and not when the command ends. /jobs lists and
// stops them, and one that ends while Gordi is idle starts a turn, so nobody sits waiting for it.

const jobsUsage = "/jobs            list the background jobs\n/jobs stop N     stop job N and everything it started"

// jobEndedMsg says a background job ended.
type jobEndedMsg struct{}

// waitForJob waits for the next background job to end; nil when the session keeps none.
func waitForJob(jobs *tools.Jobs) tea.Cmd {
	if jobs == nil {
		return nil
	}
	return func() tea.Msg {
		<-jobs.Ended()
		return jobEndedMsg{}
	}
}

// jobs is the session's background jobs, or nil.
func (m Model) jobs() *tools.Jobs {
	if m.loop == nil {
		return nil
	}
	return m.loop.Jobs
}

// startJobNews starts a turn that tells the model which jobs ended.
func (m Model) startJobNews() (tea.Model, tea.Cmd) {
	m.viewBuf += renderBlock(statusStyle, "· a background job ended: telling Gordi")
	return m.startTurn("")
}

// jobsText is "2 jobs running", or "" when none is.
func (m Model) jobsText() string {
	if n := m.jobs().Running(); n > 0 {
		return plural(n, "job") + " running"
	}
	return ""
}

// handleJobsCommand is /jobs.
func (m Model) handleJobsCommand(fields []string) (tea.Model, tea.Cmd) {
	jobs := m.jobs()
	if jobs == nil {
		return m.sayErr("This session keeps no background jobs.")
	}
	switch {
	case len(fields) == 1:
		return m.say(typeset.Printable(jobs.List()))
	case len(fields) == 3 && fields[1] == "stop":
		id, err := strconv.Atoi(strings.TrimPrefix(fields[2], "#"))
		if err != nil {
			break
		}
		said, err := jobs.StopByUser(id)
		if err != nil {
			return m.sayErr(err.Error())
		}
		return m.say(typeset.Printable(said))
	}
	return m.sayErr(jobsUsage)
}

// startedJob matches the result of a command that went to the background.
var startedJob = regexp.MustCompile(`(?:^|\. )It's running as (job \d+), its output going to \S+\. You'll be told when it ends`)

// shownResult is a tool's result as the transcript shows it: what the model is told about a new job is
// one word to the user. Ctrl+O has the whole.
func shownResult(name, result string) string {
	if m := startedJob.FindStringSubmatch(result); m != nil && name == "bash" {
		return "in the background as " + m[1]
	}
	return result
}

// wholeScreen is what a screenshot with no window named takes.
const wholeScreen = "the whole screen"

// toolStart is a tool call's lines in the chat: its name and input, or, for a command the model gave a reason
// for, the reason, with the command dimmed under it. input is the call's summary, already cut.
func toolStart(name string, args map[string]any, input string) string {
	why := callWhy(name, args)
	if name == "screenshot" && input == "" {
		input = wholeScreen
	}
	if why == "" {
		return toolRunningStyle.Render("  ◆ " + toolLabel(name, args) + ": " + input)
	}
	if bg, _ := args["background"].(bool); bg {
		why += " (background)"
	}
	return toolRunningStyle.Render("  ◆ "+why) + "\n" + statusStyle.Render("    "+strings.ReplaceAll(input, "\n", "\n    "))
}

// callWhy is the reason the model gave for a command, on one line; "" when it gave none.
func callWhy(name string, args map[string]any) string {
	why, _ := args["why"].(string)
	if name != "bash" {
		return ""
	}
	return truncate(strings.Join(strings.Fields(typeset.Printable(why)), " "), 200)
}

// toolLabel is a tool's name, saying when the call runs in the background.
func toolLabel(name string, args map[string]any) string {
	if name == "bash" && shell.Current().PowerShell {
		name = "powershell"
	}
	if bg, _ := args["background"].(bool); bg {
		return name + " (background)"
	}
	return name
}
