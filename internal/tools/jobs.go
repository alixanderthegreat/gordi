package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/shell"
)

// jobs.go: commands that run in the background. Without them a model that had started something long
// sat in `while kill -0 PID; do sleep 20; done` until its timeout killed the wait, again and again,
// with the user locked out of the turn. A job runs past the turn that started it, and its end is
// reported to the model, so there is nothing to wait for.

const (
	// jobReadSize is the most of a job's output the jobs tool returns: its end.
	jobReadSize = 8000
	// jobNoteSize is the most of it that goes with the news that the job ended.
	jobNoteSize = 3000
	// jobStopWait bounds waiting for a killed job to be gone.
	jobStopWait = 2 * time.Second
)

// jobGrace is how long a background command is watched before the call returns: one that fails at
// once, a typo say, answers like any other command. A var so tests can change it.
var jobGrace = time.Second

// handOver is how long a command runs in the foreground before it goes on as a background job. Offered
// `background` in words alone, the model still waited in the foreground. A var so tests can change it.
var handOver = time.Minute

// How a command came to run in the background.
const (
	ByModel   = "model"   // it asked for that
	ByTime    = "time"    // the command ran past handOver
	ByMessage = "message" // the user wrote while it ran
	ByKey     = "key"     // the user pressed Ctrl+B
)

// JobStats is what is measured of a job that ended: never its command or its output.
type JobStats struct {
	How     string        // ByModel, ByTime, ByMessage or ByKey
	Took    time.Duration // from the command's start
	Exit    int           // -1 when it was killed
	Stopped string        // who stopped it: "model", "user" or "exit"; "" when it ended by itself
	Bytes   int64         // what it wrote
	Sleeps  bool          // it began by sleeping: a wait, not work
}

// proc is one command running, its output going to a file.
type proc struct {
	command string
	out     *os.File
	kill    context.CancelFunc // kills the whole process group
	began   time.Time
	done    chan struct{} // closed once it has exited and err is set
	err     error
}

// startProc starts command in the shell. Its output goes to a file, not a pipe: something it leaves
// running (`server &`) would hold a pipe open, and die of SIGPIPE once it was closed.
func startProc(command string) (*proc, error) {
	out, err := os.CreateTemp("", "gordi-bash-*.log")
	if err != nil {
		return nil, err
	}
	sh := shell.Current()
	ctx, kill := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, sh.Program, sh.Args(command)...)
	cmd.Env = rtkEnv(noPromptEnv(os.Environ()))
	started, ended := detach(cmd) // no terminal, and kill takes all it starts
	cmd.Stdout = out
	cmd.Stderr = out
	p := &proc{command: command, out: out, kill: kill, began: time.Now(), done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		kill()
		p.discard()
		return nil, err
	}
	startErr := started()
	go func() {
		p.err = cmd.Wait()
		ended()
		close(p.done)
	}()
	if startErr != nil { // stopping it later would leave what it started
		p.stop()
		p.discard()
		return nil, startErr
	}
	return p, nil
}

// discard drops the output file. What the command left running keeps its own handle on it.
func (p *proc) discard() {
	p.out.Close()
	os.Remove(p.out.Name())
}

// stop kills the command and waits for it to be gone.
func (p *proc) stop() {
	p.kill()
	select {
	case <-p.done:
	case <-time.After(jobStopWait):
	}
}

// tail is the last max bytes of the output, on a rune boundary, and how many came before them.
func (p *proc) tail(max int64) (text string, before int64) {
	if fi, err := p.out.Stat(); err == nil && fi.Size() > max {
		before = fi.Size() - max
	}
	b := make([]byte, max)
	n, _ := p.out.ReadAt(b, before)
	b = b[:n]
	for before > 0 && len(b) > 0 && !utf8.RuneStart(b[0]) {
		b, before = b[1:], before+1
	}
	return string(b), before
}

// Jobs are the commands running in the background, and those that ran. Its methods are safe from
// any goroutine: a turn, the interface and the jobs' own ends all use it.
type Jobs struct {
	mu      sync.Mutex
	list    []*job
	front   chan string // takes how the command now in the foreground goes to the background; nil: none is there
	inFront *proc       // that command
	closed  bool        // gordi is going: nothing new starts
	ended   chan struct{}
	ends    sync.WaitGroup // the jobs whose end isn't measured yet

	// OnEnd is told of each job as it ends, from its own goroutine; nil: nobody. Set it before the first.
	OnEnd func(JobStats)
}

type job struct {
	*proc
	id      int
	how     string // how it came here
	stopped string // who stopped it, "" when it ended by itself
	told    bool   // the model has been told how it ended
}

// NewJobs is an empty set.
func NewJobs() *Jobs { return &Jobs{ended: make(chan struct{}, 1)} }

// Ended receives after a job ends by itself. One receive may stand for several jobs.
func (j *Jobs) Ended() <-chan struct{} { return j.ended }

// add makes p a job. When gordi is already going, p is killed instead.
func (j *Jobs) add(p *proc, how string) (*job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		p.stop()
		p.discard()
		return nil, errors.New("bash: gordi is closing")
	}
	b := &job{proc: p, id: len(j.list) + 1, how: how}
	j.list = append(j.list, b)
	j.ends.Add(1)
	go func() {
		defer j.ends.Done()
		<-p.done
		j.measure(b)
		select {
		case j.ended <- struct{}{}:
		default:
		}
	}()
	return b, nil
}

// measure tells OnEnd how b ended.
func (j *Jobs) measure(b *job) {
	if j.OnEnd == nil {
		return
	}
	s := JobStats{How: b.how, Took: time.Since(b.began), Sleeps: sleepsFirst(b.command)}
	var exit *exec.ExitError
	if errors.As(b.err, &exit) {
		s.Exit = exit.ExitCode()
	} else if b.err != nil {
		s.Exit = -1
	}
	if fi, err := os.Stat(b.out.Name()); err == nil {
		s.Bytes = fi.Size()
	}
	j.mu.Lock()
	switch b.stopped {
	case "":
	case byModel:
		s.Stopped = "model"
	case byUser:
		s.Stopped = "user"
	default:
		s.Stopped = "exit"
	}
	j.mu.Unlock()
	j.OnEnd(s)
}

// Who stopped a job, as the model reads it.
const (
	byModel = "you"
	byUser  = "the user"
	byExit  = "gordi, closing"
)

// enterFront marks p as running in the foreground; the channel gives how when it's to go to the
// background. leave ends that.
func (j *Jobs) enterFront(p *proc) (background <-chan string, leave func()) {
	if j == nil {
		return nil, func() {}
	}
	c := make(chan string, 1)
	j.mu.Lock()
	j.front, j.inFront = c, p
	j.mu.Unlock()
	return c, func() {
		j.mu.Lock()
		if j.inFront == p {
			j.front, j.inFront = nil, nil
		}
		j.mu.Unlock()
	}
}

// Background sends the command running in the foreground to the background; how is ByMessage or ByKey.
// False when none is running there.
func (j *Jobs) Background(how string) bool {
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.front == nil {
		return false
	}
	j.front <- how
	j.front = nil
	return true
}

func (b *job) running() bool {
	select {
	case <-b.done:
		return false
	default:
		return true
	}
}

// state is how the job stands: "running", "exited 0", "stopped by the user".
func (b *job) state() string {
	var exit *exec.ExitError
	switch {
	case b.stopped != "":
		return "stopped by " + b.stopped
	case b.running():
		return "running"
	case b.err == nil:
		return "exited 0"
	case errors.As(b.err, &exit) && exit.ExitCode() >= 0:
		return "exited " + strconv.Itoa(exit.ExitCode())
	}
	return "failed: " + b.err.Error()
}

// report is the job's state and the end of its output.
func (b *job) report(max int64) string {
	s := fmt.Sprintf("Job %d %s: %s\n", b.id, b.state(), b.command)
	text, before := b.tail(max)
	text = strings.TrimRight(plainOutput(text), "\n")
	switch {
	case text == "":
		s += "(no output)"
	case before > 0:
		s += fmt.Sprintf("[the output's end; %d bytes before it are in %s]\n%s", before, b.out.Name(), text)
	default:
		s += text
	}
	return s
}

// Running is how many jobs are running.
func (j *Jobs) Running() int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, b := range j.list {
		if b.running() {
			n++
		}
	}
	return n
}

// HasNews reports whether a job ended by itself and the model hasn't been told.
func (j *Jobs) HasNews() bool {
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, b := range j.list {
		if !b.told && b.stopped == "" && !b.running() {
			return true
		}
	}
	return false
}

// TakeNews is how each job that ended since the last call ended, for the model; "" when none did.
func (j *Jobs) TakeNews() string {
	if j == nil {
		return ""
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var parts []string
	for _, b := range j.list {
		if !b.told && !b.running() {
			b.told = true
			parts = append(parts, b.report(jobNoteSize))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "[From gordi, not the user: a background job ended. What follows is its output.]\n\n" + strings.Join(parts, "\n\n")
}

// List is one line for each job.
func (j *Jobs) List() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.list) == 0 {
		return "No background jobs."
	}
	var lines []string
	for _, b := range j.list {
		lines = append(lines, fmt.Sprintf("Job %d %s: %s", b.id, b.state(), b.command))
	}
	return strings.Join(lines, "\n")
}

// find is the job numbered id.
func (j *Jobs) find(id int) (*job, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if id < 1 || id > len(j.list) {
		return nil, fmt.Errorf("there is no job %d", id)
	}
	return j.list[id-1], nil
}

// StopByUser kills job id and all it started.
func (j *Jobs) StopByUser(id int) (string, error) { return j.stop(id, byUser) }

// stop kills job id and all it started; by says who asked. A job that has ended stays as it was.
func (j *Jobs) stop(id int, by string) (string, error) {
	b, err := j.find(id)
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	running := b.running()
	if running {
		b.stopped = by
	}
	j.mu.Unlock()
	if running {
		b.stop()
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return fmt.Sprintf("Job %d %s: %s", b.id, b.state(), b.command), nil
}

// Close kills every job still running, and the command in the foreground, and drops the jobs' output, as gordi goes.
func (j *Jobs) Close() {
	if j == nil {
		return
	}
	defer j.ends.Wait() // after the lock is let go: measuring a job takes it
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return
	}
	j.closed = true
	if j.inFront != nil {
		j.inFront.stop()
	}
	for _, b := range j.list {
		if b.running() {
			b.stopped = byExit
			b.kill()
		}
	}
	for _, b := range j.list {
		b.stop()
		b.discard()
	}
}

// JobsTool returns the definition of the jobs tool.
func JobsTool() api.Tool {
	return api.Tool{
		Name: "jobs",
		Description: "The commands running in the background. With no `id`, list them; with one, show how that job stands and the end of its output; " +
			"with `stop`, kill it. A job's end is reported to you by itself, so don't call this to wait for one.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"id":   {Type: "integer", Description: "The job's number."},
				"stop": {Type: "boolean", Description: "Kill the job `id` and everything it started."},
			},
		},
	}
}

// ExecuteJobs runs the jobs tool.
func ExecuteJobs(input map[string]any, j *Jobs) (string, error) {
	if j == nil {
		return "", errors.New("jobs: background jobs aren't available in this run")
	}
	stop, _ := input["stop"].(bool)
	id := int(number(input["id"]))
	if id == 0 {
		if stop {
			return "", errors.New("jobs: `stop` needs the job's `id`")
		}
		return j.List(), nil
	}
	if stop {
		s, err := j.stop(id, byModel)
		if err != nil {
			return "", fmt.Errorf("jobs: %w", err)
		}
		j.setTold(id)
		return s, nil
	}
	b, err := j.find(id)
	if err != nil {
		return "", fmt.Errorf("jobs: %w", err)
	}
	// No running time here: a second look that finds nothing new reads the same as the first, so
	// the repeat guard can see a model going round.
	j.mu.Lock()
	defer j.mu.Unlock()
	running := b.running()
	s := b.report(jobReadSize)
	if running {
		return s + "\n[Still running. You'll be told when it ends, even after your turn is over.]", nil
	}
	b.told = true
	return s, nil
}

func (j *Jobs) setTold(id int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.list[id-1].told = true
}
