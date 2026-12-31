package voice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/alixanderthegreat/gordi/internal/paths"
)

// live.go: a live conversation with a model that hears and speaks at once, over the endpoint's /realtime: a WebSocket
// with the events of OpenAI's live sessions, as goin has them. The model hears the microphone all the time, and decides
// itself when to speak.

const (
	liveMicRate   = 16000 // samples a second, 16-bit mono, each way
	liveSpeakRate = 24000

	livePiece = 100 * time.Millisecond // of the microphone's sound in a message
	liveTick  = 20 * time.Millisecond  // of sound that goes to the loudspeaker at once
	liveAhead = 60 * time.Millisecond  // that the loudspeaker is given sound early
	liveHeld  = 300 * time.Millisecond // that a reply waits, as its first piece is shorter than the wait for the second
	liveEcho  = 500 * time.Millisecond // that a room still sounds
)

// ErrNotLive is an endpoint whose model can't hold a live conversation.
var ErrNotLive = errors.New("the model at this endpoint doesn't talk live")

// LiveTool is a function the live model may call, as OpenAI's live sessions have it.
type LiveTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// LiveSetup is what a live conversation starts with.
type LiveSetup struct {
	Model        string // empty is the server's own
	Instructions string
	Tools        []LiveTool
	// Headphones says the model can't hear itself, so it hears the user while it speaks and can be talked over. Without
	// them the microphone counts for nothing while it is heard.
	Headphones bool
}

// LiveEvent is something the model did: one of its fields is set.
type LiveEvent struct {
	Said    string    // a whole reply, once it was made
	Call    *LiveCall // to answer with Answer
	Problem string    // the server refused something, and the conversation goes on
}

// LiveCall is a function the model called.
type LiveCall struct{ ID, Name, Arguments string }

// Live is a live conversation under way.
type Live struct {
	s      *socket
	deaf   bool
	mouth  earpiece
	events chan LiveEvent
	out    chan any // events to send that nobody waits for
	cancel context.CancelFunc
	ended  chan struct{} // closed when all of it has stopped
	err    error         // why, once ended is closed; nil after Close
}

// Live starts a live conversation with the default microphone and speakers. ctx is for the start alone; Close ends it.
func (c *Client) Live(ctx context.Context, setup LiveSetup) (*Live, error) {
	s, err := c.dialLive(ctx, setup)
	if err != nil {
		return nil, err
	}
	d, err := openDevices() // last, so the microphone isn't opened for a server that can't
	if err != nil {
		s.close()
		return nil, err
	}
	return startLive(s, setup, d.mic, d.speaker, d.close), nil
}

// dialLive opens the conversation, and returns once the server has taken its instructions and tools.
func (c *Client) dialLive(ctx context.Context, setup LiveSetup) (*socket, error) {
	at := c.endpoint("/realtime")
	if setup.Model != "" {
		at += "?model=" + url.QueryEscape(setup.Model)
	}
	header := http.Header{}
	if c.APIKey != "" {
		header.Set("Authorization", "Bearer "+c.APIKey)
	}
	if paths.NamesItselfTo(c.BaseURL) {
		header.Set("X-Client", paths.Name)
	}
	s, err := dialSocket(ctx, at, header)
	var no *refusal
	if errors.As(err, &no) {
		switch no.status {
		case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return nil, ErrNotLive
		case http.StatusTooManyRequests:
			return nil, errors.New("another live conversation is under way there")
		}
	}
	if err != nil {
		return nil, err
	}
	tools := setup.Tools
	if tools == nil {
		tools = []LiveTool{}
	}
	stop := context.AfterFunc(ctx, func() { s.c.Close() })
	defer stop()
	err = sendEvent(s, map[string]any{"type": "session.update", "session": map[string]any{
		"type": "realtime", "instructions": setup.Instructions, "tools": tools,
		"audio": map[string]any{"input": map[string]any{"format": map[string]any{"type": "audio/pcm", "rate": liveMicRate}}},
	}})
	for err == nil {
		var x liveMessage
		if x, err = receiveEvent(s); err != nil {
			break
		}
		switch x.Type {
		case "session.updated":
			return s, nil
		case "error":
			err = errors.New(x.Error.Message)
		}
	}
	s.close()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return nil, err
}

// liveMessage is what is read of the server's events.
type liveMessage struct {
	Type      string
	Delta     string
	CallID    string `json:"call_id"`
	Name      string
	Arguments string
	Error     struct{ Message string }
}

func receiveEvent(s *socket) (x liveMessage, err error) {
	data, err := s.receive()
	if err != nil {
		return x, err
	}
	if err := json.Unmarshal(data, &x); err != nil {
		return x, fmt.Errorf("the server sent what isn't an event: %w", err)
	}
	return x, nil
}

func sendEvent(s *socket, event any) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return s.send(wsText, data)
}

// startLive runs the conversation over s until something ends it, then release.
func startLive(s *socket, setup LiveSetup, mic io.Reader, speaker io.Writer, release func()) *Live {
	ctx, cancel := context.WithCancel(context.Background())
	l := &Live{s: s, deaf: !setup.Headphones, events: make(chan LiveEvent, 16), out: make(chan any, 64), cancel: cancel, ended: make(chan struct{})}
	parts := []func(context.Context) error{
		l.follow,
		l.tell,
		func(context.Context) error { return l.hear(mic) },
		func(ctx context.Context) error { return l.speak(ctx, speaker) },
	}
	over := make(chan error, len(parts))
	var running sync.WaitGroup
	for _, part := range parts {
		running.Go(func() { over <- part(ctx) })
	}
	go func() {
		select {
		case err := <-over:
			if ctx.Err() == nil { // not our own Close
				l.err = err
			}
		case <-ctx.Done():
		}
		cancel()
		s.close()
		release()
		running.Wait()
		close(l.events)
		close(l.ended)
	}()
	return l
}

// Events is what the model does. It is closed when the conversation is over.
func (l *Live) Events() <-chan LiveEvent { return l.events }

// Err says why the conversation ended, once Events is closed: nil if it was by Close.
func (l *Live) Err() error {
	<-l.ended
	return l.err
}

// Close ends the conversation, and returns when the microphone is closed.
func (l *Live) Close() {
	l.cancel()
	<-l.ended
}

// Speaking reports whether the model can be heard.
func (l *Live) Speaking() bool { return l.mouth.sounds(time.Now(), 0) }

// Hush cuts short what the model is saying.
func (l *Live) Hush() {
	if l.mouth.hush() { // else all of it had been made, and it only stops being played
		l.send(map[string]any{"type": "response.cancel"})
	}
}

// Answer gives a call's result.
func (l *Live) Answer(id, output string) {
	l.item(map[string]any{"type": "function_call_output", "call_id": id, "output": output})
}

// News tells the model something that no call asked for.
func (l *Live) News(text string) {
	l.item(map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}})
}

func (l *Live) item(item map[string]any) {
	l.send(map[string]any{"type": "conversation.item.create", "item": item})
}

// send leaves an event for tell: the caller may be drawing the screen, and never waits for the network. A line of 64 means
// a connection that is stuck, and that ends the conversation by itself.
func (l *Live) send(event any) {
	select {
	case l.out <- event:
	default:
	}
}

// tell sends what waits, in order.
func (l *Live) tell(ctx context.Context) error {
	for {
		select {
		case event := <-l.out:
			if err := sendEvent(l.s, event); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// hear passes on the microphone's sound.
func (l *Live) hear(mic io.Reader) error {
	piece := make([]byte, 2*liveMicRate*int(livePiece/time.Millisecond)/1000)
	for {
		if _, err := io.ReadFull(mic, piece); err != nil {
			return fmt.Errorf("the microphone stopped: %w", err)
		}
		if l.deaf && l.mouth.sounds(time.Now(), liveEcho) {
			clear(piece) // and not left out: the model keeps time by the sound it gets
		}
		if err := sendEvent(l.s, map[string]any{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(piece)}); err != nil {
			return err
		}
	}
}

// speak keeps the loudspeaker going, with silence when there is nothing to say.
func (l *Live) speak(ctx context.Context, speaker io.Writer) error {
	tick := time.NewTicker(liveTick)
	defer tick.Stop()
	piece := make([]byte, 2*liveSpeakRate*int(liveTick/time.Millisecond)/1000)
	for given := time.Now(); ; {
		now := time.Now()
		if now.Sub(given) > time.Second { // the machine slept
			given = now
		}
		for ; given.Before(now.Add(liveAhead)); given = given.Add(liveTick) {
			l.mouth.next(now, piece)
			if _, err := speaker.Write(piece); err != nil {
				return fmt.Errorf("the speakers stopped: %w", err)
			}
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// follow does what the server's events say.
func (l *Live) follow(ctx context.Context) error {
	said := ""
	for {
		x, err := receiveEvent(l.s)
		if err != nil {
			return err
		}
		var e LiveEvent
		switch x.Type {
		case "response.created":
			l.mouth.begin()
			said = ""
		case "response.output_audio.delta":
			sound, err := base64.StdEncoding.DecodeString(x.Delta)
			if err != nil {
				return fmt.Errorf("the server sent sound that isn't in base64: %w", err)
			}
			l.mouth.add(time.Now(), sound)
		case "response.output_audio_transcript.delta":
			said += x.Delta
		case "response.done":
			l.mouth.end()
			e.Said, said = said, ""
		case "response.function_call_arguments.done":
			e.Call = &LiveCall{x.CallID, x.Name, x.Arguments}
		case "error":
			e.Problem = x.Error.Message
		}
		if e == (LiveEvent{}) {
			continue
		}
		select {
		case l.events <- e:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// earpiece is the sound that waits for the loudspeaker.
type earpiece struct {
	mu      sync.Mutex
	waiting []byte
	since   time.Time // when the first of it came
	last    time.Time // when some went to the loudspeaker
	coming  bool      // more of the reply is to come
	open    bool      // the reply is being heard
	hushed  bool      // the rest of the reply isn't wanted
}

func (m *earpiece) begin() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.coming, m.hushed = true, false
}

func (m *earpiece) add(now time.Time, sound []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hushed {
		return
	}
	if len(m.waiting) == 0 {
		m.since = now
	}
	m.waiting = append(m.waiting, sound...)
}

func (m *earpiece) end() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.coming = false
}

// hush drops the reply, and tells whether the server is still at it.
func (m *earpiece) hush() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.waiting, m.open, m.hushed = nil, false, true
	return m.coming
}

// sounds tells whether the model can be heard, or could within the time before now that a room goes on sounding.
func (m *earpiece) sounds(now time.Time, after time.Duration) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.open && len(m.waiting) > 0 || !m.last.IsZero() && now.Sub(m.last) < after
}

// next fills piece with what is to be heard now.
func (m *earpiece) next(now time.Time, piece []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.open && len(m.waiting) > 0 && (!m.coming || now.Sub(m.since) >= liveHeld) {
		m.open = true
	}
	n := 0
	if m.open {
		if n = copy(piece, m.waiting); n > 0 {
			m.waiting, m.last = m.waiting[n:], now
		}
		m.open = m.coming || len(m.waiting) > 0
	}
	clear(piece[n:])
}
