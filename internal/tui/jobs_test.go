package tui

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/alixanderthegreat/gordi/internal/api"
	"github.com/alixanderthegreat/gordi/internal/runtime"
	"github.com/alixanderthegreat/gordi/internal/tools"
)

// jobClient starts input in bash on its first request, and answers every other one.
type jobClient struct {
	mu    sync.Mutex
	input map[string]any
	last  []string // the last message of each request, its text and results
}

func (c *jobClient) StreamResponse(_ context.Context, req api.CreateMessageRequest) (<-chan api.StreamEvent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var sb strings.Builder
	for _, b := range req.Messages[len(req.Messages)-1].Content {
		sb.WriteString(b.Text + "\n")
		for _, in := range b.Content {
			sb.WriteString(in.Text + "\n")
		}
	}
	c.last = append(c.last, sb.String())
	ch := make(chan api.StreamEvent, 5)
	defer close(ch)
	if len(c.last) == 1 {
		raw, _ := json.Marshal(c.input)
		ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "tool_use", ID: "c1", Name: "bash"}}
		ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "input_json_delta", PartialJSON: string(raw)}}
		ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "tool_use"}
		return ch, nil
	}
	ch <- api.StreamEvent{Type: api.EventContentBlockStart, ContentBlock: api.ContentBlockInfo{Type: "text"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockDelta, Delta: api.Delta{Type: "text_delta", Text: "ok"}}
	ch <- api.StreamEvent{Type: api.EventContentBlockStop}
	ch <- api.StreamEvent{Type: api.EventMessageDelta, StopReason: "end_turn"}
	return ch, nil
}

func (c *jobClient) sent() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.last...)
}

// pump runs the model as Bubble Tea does - each command on its own goroutine, its message back to
// Update - until done says so.
func pump(t *testing.T, m Model, msgs chan tea.Msg, first tea.Cmd, done func(Model) bool) Model {
	t.Helper()
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			if msg := c(); msg != nil {
				msgs <- msg
			}
		}()
	}
	run(first)
	deadline := time.After(15 * time.Second)
	for !done(m) {
		select {
		case msg := <-msgs:
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, c := range batch {
					run(c)
				}
				continue
			}
			next, cmd := m.Update(msg)
			m = next.(Model)
			run(cmd)
		case <-deadline:
			t.Fatalf("gave up waiting; the screen:\n%s", m.View())
		}
	}
	return m
}

func jobModel(t *testing.T, input map[string]any) (Model, *jobClient) {
	client := &jobClient{input: input}
	cfg := &runtime.Config{Model: "m", MaxTokens: 100, ContextWindow: 32768}
	loop := runtime.NewConversationLoop(cfg, client)
	loop.EnableJobs()
	t.Cleanup(loop.Jobs.Close)
	m := NewModel(cfg, loop)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	return next.(Model), client
}

// The whole of it: the model starts a long command, ends its turn, the user has the box back, and
// when the command ends the model hears of it without anyone typing.
func TestAJobsEndStartsATurn(t *testing.T) {
	m, client := jobModel(t, map[string]any{"command": "sleep 2; echo all of it landed", "background": true})
	msgs := make(chan tea.Msg, 256)
	next, cmd := m.submitText("copy the disc")
	m = pump(t, next.(Model), msgs, tea.Batch(m.Init(), cmd), func(m Model) bool { return m.state == stateInput && len(client.sent()) == 2 })
	if m.loop.Jobs.Running() != 1 || !strings.Contains(m.renderStatusBar(), "1 job running") || !strings.Contains(strings.Join(m.panelInfo(), "\n"), "1 job running") {
		t.Errorf("idle, with the job running: %s", m.renderStatusBar())
	}
	if !strings.Contains(m.viewBuf, "bash (background): sleep 2") {
		t.Errorf("the call doesn't say it's in the background:\n%s", m.viewBuf)
	}
	m = pump(t, m, msgs, nil, func(m Model) bool { return m.state == stateInput && len(client.sent()) == 3 })
	if got := client.sent()[2]; !strings.Contains(got, "Job 1 exited 0") || !strings.Contains(got, "all of it landed") {
		t.Errorf("the model was told:\n%s", got)
	}
	if strings.Contains(m.renderStatusBar(), "running") {
		t.Errorf("status: %s", m.renderStatusBar())
	}
}

// Ctrl+B while a command runs gives the turn back to the model, with the command still going.
func TestCtrlBSendsTheCommandToTheBackground(t *testing.T) {
	m, client := jobModel(t, map[string]any{"command": "sleep 60"})
	msgs := make(chan tea.Msg, 256)
	next, cmd := m.submitText("wait for it")
	m = pump(t, next.(Model), msgs, cmd, func(m Model) bool { return strings.Contains(m.act.text, "Running") })
	m = pump(t, m, msgs, nil, func(m Model) bool {
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlB})
		return m.loop.Jobs.Running() == 1
	})
	m = pump(t, m, msgs, nil, func(m Model) bool { return m.state == stateInput })
	if got := client.sent(); len(got) != 2 || !strings.Contains(got[1], "The user sent this command to the background") {
		t.Errorf("the model was sent %q", got)
	}

	next, _ = m.submitText("/jobs")
	m = next.(Model)
	if !strings.Contains(plain(m.viewBuf), "Job 1 running: sleep 60") {
		t.Errorf("/jobs:\n%s", plain(m.viewBuf))
	}
	next, _ = m.submitText("/jobs stop 1")
	m = next.(Model)
	if m.loop.Jobs.Running() != 0 || !strings.Contains(plain(m.viewBuf), "Job 1 stopped by the user") {
		t.Errorf("/jobs stop 1:\n%s", plain(m.viewBuf))
	}
	for _, bad := range []string{"/jobs stop 7", "/jobs stop x", "/jobs what"} {
		if next, _ := m.submitText(bad); len(next.(Model).viewBuf) <= len(m.viewBuf) {
			t.Errorf("%s said nothing", bad)
		}
	}
}

// A message typed while a command runs is read now: the command goes on in the background.
func TestTypingOverACommandSendsItToTheBackground(t *testing.T) {
	m, client := jobModel(t, map[string]any{"command": "sleep 60"})
	msgs := make(chan tea.Msg, 256)
	next, cmd := m.submitText("wait for it")
	m = pump(t, next.(Model), msgs, cmd, func(m Model) bool { return strings.Contains(m.act.text, "Running") })
	time.Sleep(200 * time.Millisecond) // the command is announced just before it starts
	m = typeText(m, "what's 17 times 23?")
	next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	began := time.Now()
	m = pump(t, next.(Model), msgs, cmd, func(m Model) bool { return m.state == stateInput })
	got := client.sent()
	if len(got) != 2 || !strings.Contains(got[1], "The user wrote to you") || !strings.Contains(got[1], "17 times 23") || time.Since(began) > 3*time.Second {
		t.Errorf("after %s the model was sent %q", time.Since(began), got)
	}
	if m.loop.Jobs.Running() != 1 {
		t.Error("the command didn't go on")
	}
}

func TestPermissionSaysItsInTheBackground(t *testing.T) {
	m := readyModel(t)
	next, _ := m.Update(streamPermAskMsg{name: "bash", input: "x", args: map[string]any{"command": "x", "background": true}})
	if s := plain(next.(Model).View()); !strings.Contains(s, "Allow bash (background)?") {
		t.Errorf("%s", s)
	}
}

// Esc stops a "!" command too, and no turn starts for it.
func TestEscStopsAShellCommand(t *testing.T) {
	m, client := jobModel(t, nil)
	msgs := make(chan tea.Msg, 256)
	next, cmd := m.submitText("!sleep 60")
	m = next.(Model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	began := time.Now()
	m = pump(t, next.(Model), msgs, cmd, func(m Model) bool { return m.state == stateInput })
	if time.Since(began) > 2*time.Second || len(client.sent()) != 0 || m.turn.cancelled {
		t.Errorf("stopped after %s, %d requests, cancelled still %v", time.Since(began), len(client.sent()), m.turn.cancelled)
	}
}

// The bottom line fits an ordinary window, with a job running and voice aside; the keys are on the line above.
func TestBottomLinesFit(t *testing.T) {
	m, _ := jobModel(t, nil)
	m.cfg.ProviderName = "openai"
	m.counts.calls, m.counts.in, m.counts.cached, m.counts.lastIn, m.counts.lastCached = 53, 3400000, 3380000, 76000, 75900
	m.gaugeSnap = runtime.ContextGauge{Tokens: 76000, CompactAt: 100000}
	m.state = stateBusy
	go tools.ExecuteBash(t.Context(), map[string]any{"command": "sleep 60"}, m.loop.Jobs)
	for !m.loop.Jobs.Background(tools.ByKey) {
		time.Sleep(5 * time.Millisecond)
	}
	for m.loop.Jobs.Running() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	m.width = 100
	want := "default  │  context 76k / 100k  │  this turn: 53 calls, 99% cached  │  1 job running  │  [openai] m"
	if got := plain(m.renderStatusBar()); got != want {
		t.Errorf("the status line\n got %q\nwant %q", got, want)
	}
	if v := plain(m.View()); !strings.Contains(v, "Esc=stop  Enter=tell Gordi now  Ctrl+B=command to background") || strings.Contains(v, hintLine) {
		t.Errorf("the keys while busy:\n%s", v)
	}
}

func TestAStartedJobIsOneLine(t *testing.T) {
	long := "It's running as job 19, its output going to /tmp/gordi-bash-22.log. You'll be told when it ends, even after your turn is over."
	for in, want := range map[string]string{long: "in the background as job 19", "The user sent this command to the background. " + long: "in the background as job 19", "ordinary": "ordinary"} {
		if got := shownResult("bash", in); got != want {
			t.Errorf("%q", got)
		}
	}
	if shownResult("read_file", long) != long {
		t.Error("another tool's result was changed")
	}
}
