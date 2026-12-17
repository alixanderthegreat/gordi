//go:build unix

package tools

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func newTestJobs(t *testing.T, grace time.Duration) *Jobs {
	t.Helper()
	old := jobGrace
	jobGrace = grace
	j := NewJobs()
	t.Cleanup(func() { j.Close(); jobGrace = old })
	return j
}

// waitPID is the process id a command wrote to file.
func waitPID(t *testing.T, file string) int {
	t.Helper()
	for range 500 {
		if b, _ := os.ReadFile(file); strings.HasSuffix(string(b), "\n") {
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the command never wrote its process id")
	return 0
}

func wantGone(t *testing.T, pid int) {
	t.Helper()
	for range 300 {
		if syscall.Kill(pid, 0) != nil || zombie(pid) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("process %d is still running", pid)
}

// zombie is a killed process whose new parent hasn't collected it: in a container, nobody may.
func zombie(pid int) bool {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	_, rest, _ := strings.Cut(string(b), ") ")
	return strings.HasPrefix(rest, "Z")
}

func waitEnded(t *testing.T, j *Jobs) {
	t.Helper()
	select {
	case <-j.Ended():
	case <-time.After(10 * time.Second):
		t.Fatal("no word of the job's end")
	}
}

func TestCancelStopsTheCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(t.Context())
	var at time.Time
	go func() {
		waitPID(t, file)
		at = time.Now()
		cancel()
	}()
	out, err := ExecuteBash(ctx, map[string]any{"command": "echo begun; sleep 30 & echo $! > " + file + "; wait"}, nil)
	if err == nil || !strings.Contains(err.Error(), "cancelled by the user") || out != "begun\n" {
		t.Errorf("out %q, err %v", out, err)
	}
	if d := time.Since(at); d > time.Second {
		t.Errorf("returned %s after the cancel", d)
	}
	wantGone(t, waitPID(t, file))
}

func TestBackgroundJobIsReportedWhenItEnds(t *testing.T) {
	j := newTestJobs(t, 50*time.Millisecond)
	gate := filepath.Join(t.TempDir(), "go")
	out, err := ExecuteBash(t.Context(), map[string]any{"background": true,
		"command": "echo first; until [ -e " + gate + " ]; do sleep 0.02; done; echo last; exit 3"}, j)
	if err != nil || !strings.Contains(out, "job 1") || !strings.Contains(out, "You'll be told when it ends") {
		t.Fatalf("started: %q %v", out, err)
	}
	if j.Running() != 1 || j.HasNews() || j.TakeNews() != "" {
		t.Errorf("running %d, news %v", j.Running(), j.HasNews())
	}
	look, _ := ExecuteJobs(map[string]any{"id": float64(1)}, j)
	again, _ := ExecuteJobs(map[string]any{"id": float64(1)}, j)
	if !strings.Contains(look, "running") || !strings.Contains(look, "first") || look != again {
		t.Errorf("a look at it: %q, then %q: want the same", look, again)
	}

	os.WriteFile(gate, nil, 0o600)
	waitEnded(t, j)
	if !j.HasNews() {
		t.Error("it ended, and there's no news")
	}
	news := j.TakeNews()
	for _, want := range []string{"not the user", "Job 1 exited 3", "first\nlast"} {
		if !strings.Contains(news, want) {
			t.Errorf("the news lacks %q: %q", want, news)
		}
	}
	if j.HasNews() || j.TakeNews() != "" || j.Running() != 0 {
		t.Error("told twice")
	}
	if l := j.List(); !strings.HasPrefix(l, "Job 1 exited 3: echo first") {
		t.Errorf("list %q", l)
	}
}

func TestBackgroundFailsAtOnce(t *testing.T) {
	j := newTestJobs(t, 5*time.Second)
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "echo typo; exit 2", "background": true}, j)
	if err == nil || out != "typo\n" || j.List() != "No background jobs." {
		t.Errorf("%q %v, %s", out, err, j.List())
	}
	if _, err := ExecuteBash(t.Context(), map[string]any{"command": "true", "background": true}, nil); err == nil {
		t.Error("ran in the background with no jobs to keep it")
	}
}

// A model used to `cmd &` writes it here too: the shell would exit at once, and the job with it.
func TestTrailingAmpIsDropped(t *testing.T) {
	j := newTestJobs(t, 50*time.Millisecond)
	ExecuteBash(t.Context(), map[string]any{"command": "sleep 30 &", "background": true}, j)
	if j.Running() != 1 {
		t.Errorf("%s", j.List())
	}
	for in, want := range map[string]string{"a & ": "a", "a && b": "a && b", `echo \&`: `echo \&`, "a": "a", "a &&": "a &&"} {
		if got := withoutTrailingAmp(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// Ctrl+B: the call returns, the command goes on past its timeout, and its end is reported.
func TestRunningCommandGoesToTheBackground(t *testing.T) {
	j := newTestJobs(t, time.Minute)
	if j.Background(ByKey) {
		t.Error("sent nothing to the background")
	}
	go func() {
		for !j.Background(ByKey) {
			time.Sleep(5 * time.Millisecond)
		}
	}()
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 1.5; echo done", "timeout": float64(1)}, j)
	if err != nil || !strings.Contains(out, "The user sent this command to the background") {
		t.Fatalf("%q %v", out, err)
	}
	waitEnded(t, j)
	if news := j.TakeNews(); !strings.Contains(news, "exited 0") || !strings.Contains(news, "\ndone") {
		t.Errorf("news %q", news)
	}
}

func TestStopAndClose(t *testing.T) {
	j := newTestJobs(t, 20*time.Millisecond)
	dir := t.TempDir()
	start := func(name string) int {
		file := filepath.Join(dir, name)
		ExecuteBash(t.Context(), map[string]any{"command": "sleep 60 & echo $! > " + file + "; wait", "background": true}, j)
		return waitPID(t, file)
	}
	byModel, byUser, left := start("a"), start("b"), start("c")

	if s, err := ExecuteJobs(map[string]any{"id": float64(1), "stop": true}, j); err != nil || !strings.Contains(s, "Job 1 stopped by you") {
		t.Errorf("%q %v", s, err)
	}
	wantGone(t, byModel)
	if j.HasNews() || j.TakeNews() != "" {
		t.Error("the model is told of its own stop")
	}
	if s, err := j.StopByUser(2); err != nil || !strings.Contains(s, "stopped by the user") {
		t.Errorf("%q %v", s, err)
	}
	wantGone(t, byUser)
	if j.HasNews() {
		t.Error("the user's stop starts a turn")
	}
	if n := j.TakeNews(); !strings.Contains(n, "Job 2 stopped by the user") {
		t.Errorf("the model isn't told with the next message: %q", n)
	}
	for _, in := range []map[string]any{{"id": float64(9)}, {"stop": true}, {"id": float64(9), "stop": true}} {
		if _, err := ExecuteJobs(in, j); err == nil {
			t.Errorf("%v: no error", in)
		}
	}

	log := j.list[2].out.Name()
	j.Close()
	wantGone(t, left)
	if _, err := os.Stat(log); err == nil {
		t.Error("the output file stays behind")
	}
	if _, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 60", "background": true}, j); err == nil {
		t.Error("started a job after Close")
	}
}

// The end of a long output, cut on a whole character, with where the rest is.
func TestJobOutputIsItsEnd(t *testing.T) {
	j := newTestJobs(t, time.Nanosecond)
	ExecuteBash(t.Context(), map[string]any{"command": "sleep 0.2; printf 'é%.0s' $(seq 5000); echo END", "background": true}, j)
	waitEnded(t, j)
	news := j.TakeNews()
	if !strings.HasSuffix(news, "éEND") || !strings.Contains(news, j.list[0].out.Name()) || len(news) > jobNoteSize+500 || strings.Contains(news, "�") {
		t.Errorf("%d bytes: %.300q", len(news), news)
	}
}

// A command that runs on past handOver becomes a job instead of being killed; a shorter timeout
// still kills, and without jobs the timeout is all there is.
func TestLongCommandIsHandedOver(t *testing.T) {
	j := newTestJobs(t, time.Minute)
	old := handOver
	handOver = 100 * time.Millisecond
	defer func() { handOver = old }()
	out, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 0.5; echo done"}, j)
	if err != nil || !strings.Contains(out, "It has run for 100ms") || !strings.Contains(out, "job 1") {
		t.Fatalf("%q %v", out, err)
	}
	waitEnded(t, j)
	if news := j.TakeNews(); !strings.Contains(news, "exited 0") || !strings.Contains(news, "\ndone") {
		t.Errorf("news %q", news)
	}
	if out, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 0.5; echo done"}, nil); err != nil || out != "done\n" {
		t.Errorf("without jobs: %q %v", out, err)
	}
	handOver = time.Minute
	if _, err := ExecuteBash(t.Context(), map[string]any{"command": "sleep 30", "timeout": float64(1)}, j); err == nil || !strings.Contains(err.Error(), "timed out after 1s") {
		t.Errorf("a short timeout: %v", err)
	}
	if d := BackgroundBashTool().Description; strings.Contains(d, longJobHint) || strings.Contains(d, shellBackgroundHint) || !strings.Contains(d, "after 60 seconds") {
		t.Errorf("description: %s", d)
	}
}

// A progress bar is its last state, and colours go: a copy's output was hundreds of bars in a row.
func TestProgressBarsAreTheirLastState(t *testing.T) {
	for in, want := range map[string]string{
		"a\nb\n": "a\nb\n",
		"start\n\r\x1b[K 1%\r\x1b[K 50%\r\x1b[K100%\nok": "start\n100%\nok",
		"10%\r20%\r":           "20%",
		"dos\r\nline\r\n":      "dos\nline\n",
		"\x1b[31mred\x1b[0m é": "red é",
	} {
		if got := plainOutput(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	cmd := `printf 'go\n'; sleep 0.2; for i in $(seq 1 900); do printf '\r\033[K%d of 900' $i; done; printf '\nsaved\n'`
	if out, err := ExecuteBash(t.Context(), map[string]any{"command": cmd}, nil); err != nil || out != "go\n900 of 900\nsaved\n" {
		t.Errorf("%q %v", out, err)
	}
	j := newTestJobs(t, time.Nanosecond)
	ExecuteBash(t.Context(), map[string]any{"command": cmd, "background": true}, j)
	waitEnded(t, j)
	if news := j.TakeNews(); !strings.HasSuffix(news, "\n900 of 900\nsaved") {
		t.Errorf("news %q", news)
	}
}

func TestWaits(t *testing.T) {
	for cmd, want := range map[string]bool{
		"sleep 45; timeout 30 ssh host 'ls'": true, "sleep 300": true, "  sleep 90 && cat log": true, "sleep 5m; date": true,
		"sleep 2; curl localhost": false, "echo sleep 300": false, "make; sleep 60": false, "sleepy 300": false,
	} {
		if got := Waits(map[string]any{"command": cmd}); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
	if Waits(map[string]any{"command": "sleep 300", "background": true}) {
		t.Error("a wait in the background holds nobody up")
	}
}

func TestJobsAreMeasured(t *testing.T) {
	old := jobGrace
	jobGrace = 20 * time.Millisecond
	defer func() { jobGrace = old }()
	j := NewJobs()
	var mu sync.Mutex
	var got []JobStats
	j.OnEnd = func(s JobStats) { mu.Lock(); got = append(got, s); mu.Unlock() }
	run := func(cmd string) { ExecuteBash(t.Context(), map[string]any{"command": cmd, "background": true}, j) }
	run("sleep 0.2; echo four; exit 4")
	waitEnded(t, j)
	run("sleep 60; echo")
	j.StopByUser(2)
	run("cat /dev/zero | sleep 60")
	j.Close() // waits for the last to be measured
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("%d measured, want 3: %+v", len(got), got)
	}
	a, b, c := got[0], got[1], got[2]
	if a.How != ByModel || a.Exit != 4 || a.Stopped != "" || a.Bytes != 5 || a.Took < 200*time.Millisecond || a.Sleeps {
		t.Errorf("the first: %+v", a)
	}
	if b.Stopped != "user" || b.Exit != -1 || !b.Sleeps || c.Stopped != "exit" || c.Exit != -1 {
		t.Errorf("the stopped ones: %+v %+v", b, c)
	}
}
