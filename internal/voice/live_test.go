package voice

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// liveServer is the model's side of a conversation: serve speaks for it, once the WebSocket is there.
func liveServer(t *testing.T, serve func(r *http.Request, s *socket)) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
			wsAccept(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n"))
		s := &socket{c: c, r: rw.Reader}
		defer c.Close()
		serve(r, s)
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL+"/v1", "k", "")
}

func read(s *socket) map[string]any {
	data, err := s.receive()
	if err != nil {
		return nil
	}
	var x map[string]any
	json.Unmarshal(data, &x)
	return x
}

// next is the next event that isn't the microphone's.
func next(s *socket) map[string]any {
	for {
		x := read(s)
		if x == nil || x["type"] != "input_audio_buffer.append" {
			return x
		}
	}
}

// noise is a microphone that always hears something, at about the speed of sound going by.
type noise struct{}

func (noise) Read(p []byte) (int, error) {
	time.Sleep(5 * time.Millisecond)
	for i := range p {
		p[i] = 1
	}
	return len(p), nil
}

type heard struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (h *heard) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.b.Write(p)
}

func (h *heard) has(sound []byte) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return bytes.Contains(h.b.Bytes(), sound)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

// TestLive is a whole conversation: what is sent to begin with, a spoken reply that is heard, a call and its answer, news,
// a refusal that ends nothing, and the end.
func TestLive(t *testing.T) {
	sound := bytes.Repeat([]byte{7, 9}, 24000) // a second
	var asked *http.Request
	var session map[string]any
	got := make(chan map[string]any, 8)
	c := liveServer(t, func(r *http.Request, s *socket) {
		asked = r
		sendEvent(s, map[string]any{"type": "session.created"})
		session = read(s)
		sendEvent(s, map[string]any{"type": "session.updated"})
		got <- read(s) // the microphone
		sendEvent(s, map[string]any{"type": "response.created"})
		sendEvent(s, map[string]any{"type": "response.output_audio_transcript.delta", "delta": "On "})
		sendEvent(s, map[string]any{"type": "response.output_audio_transcript.delta", "delta": "it."})
		sendEvent(s, map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(sound)})
		sendEvent(s, map[string]any{"type": "response.done"})
		sendEvent(s, map[string]any{"type": "response.function_call_arguments.done", "call_id": "c1", "name": "give_task", "arguments": `{"task":"x"}`})
		got <- next(s)
		got <- next(s)
		sendEvent(s, map[string]any{"type": "error", "error": map[string]any{"message": "no such call"}})
		for read(s) != nil {
		}
	})
	setup := LiveSetup{Model: "local/chat", Instructions: "be brief", Tools: []LiveTool{{Type: "function", Name: "give_task"}}}
	s, err := c.dialLive(t.Context(), setup)
	if err != nil {
		t.Fatal(err)
	}
	if asked.URL.String() != "/v1/realtime?model=local%2Fchat" || asked.Header.Get("Authorization") != "Bearer k" || asked.Header.Get("X-Client") != "gordi" {
		t.Errorf("asked %s with %v", asked.URL, asked.Header)
	}
	in, _ := session["session"].(map[string]any)
	if session["type"] != "session.update" || in["instructions"] != "be brief" || len(in["tools"].([]any)) != 1 {
		t.Errorf("session %v", session)
	}
	out, released := &heard{}, false
	l := startLive(s, setup, noise{}, out, func() { released = true })
	if x := <-got; x["type"] != "input_audio_buffer.append" || len(x["audio"].(string)) != base64.StdEncoding.EncodedLen(3200) {
		t.Errorf("microphone: %v", x)
	}
	if e := <-l.Events(); e.Said != "On it." {
		t.Errorf("said %+v", e)
	}
	e := <-l.Events()
	if e.Call == nil || *e.Call != (LiveCall{"c1", "give_task", `{"task":"x"}`}) {
		t.Fatalf("call %+v", e)
	}
	l.Answer("c1", "started")
	l.News("done")
	if x := <-got; x["item"].(map[string]any)["call_id"] != "c1" || x["item"].(map[string]any)["output"] != "started" {
		t.Errorf("answer %v", x)
	}
	if x := <-got; !strings.Contains(string(must(json.Marshal(x))), `"text":"done"`) {
		t.Errorf("news %v", x)
	}
	if e := <-l.Events(); e.Problem != "no such call" {
		t.Errorf("problem %+v", e)
	}
	eventually(t, "the whole second is played", func() bool { return out.has(sound) })
	l.Close()
	if _, more := <-l.Events(); more || l.Err() != nil || !released {
		t.Errorf("after Close: more %v, err %v, devices released %v", more, l.Err(), released)
	}
}

func must(b []byte, _ error) []byte { return b }

// TestLiveDoesNotHearItself: with speakers the microphone is silence while the voice is heard; with headphones it isn't.
func TestLiveDoesNotHearItself(t *testing.T) {
	for _, headphones := range []bool{false, true} {
		quiet := make(chan bool, 1)
		c := liveServer(t, func(_ *http.Request, s *socket) {
			read(s)
			sendEvent(s, map[string]any{"type": "session.updated"})
			sendEvent(s, map[string]any{"type": "response.created"})
			sendEvent(s, map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(make([]byte, 96000))})
			sendEvent(s, map[string]any{"type": "response.done"})
			silent := false
			for range 40 {
				x := read(s)
				if x == nil {
					break
				}
				raw, _ := base64.StdEncoding.DecodeString(x["audio"].(string))
				silent = silent || bytes.Equal(raw, make([]byte, len(raw)))
			}
			quiet <- silent
		})
		setup := LiveSetup{Headphones: headphones}
		s, err := c.dialLive(t.Context(), setup)
		if err != nil {
			t.Fatal(err)
		}
		l := startLive(s, setup, noise{}, io.Discard, func() {})
		if got := <-quiet; got == headphones {
			t.Errorf("headphones %v: the microphone was silenced: %v", headphones, got)
		}
		l.Close()
	}
}

// TestLiveHush: cutting a reply short stops it at the server too, and what still comes of it isn't heard.
func TestLiveHush(t *testing.T) {
	cancelled := make(chan bool, 1)
	late := bytes.Repeat([]byte{5, 6}, 2400)
	c := liveServer(t, func(_ *http.Request, s *socket) {
		read(s)
		sendEvent(s, map[string]any{"type": "session.updated"})
		sendEvent(s, map[string]any{"type": "response.created"})
		sendEvent(s, map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(make([]byte, 480000))})
		cancelled <- next(s)["type"] == "response.cancel"
		sendEvent(s, map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(late)})
		sendEvent(s, map[string]any{"type": "response.output_audio_transcript.delta", "delta": "cut"})
		sendEvent(s, map[string]any{"type": "response.done"})
		for read(s) != nil {
		}
	})
	s, err := c.dialLive(t.Context(), LiveSetup{})
	if err != nil {
		t.Fatal(err)
	}
	out := &heard{}
	l := startLive(s, LiveSetup{}, noise{}, out, func() {})
	defer l.Close()
	eventually(t, "it speaks", l.Speaking)
	l.Hush()
	if !<-cancelled {
		t.Error("the server wasn't told")
	}
	<-l.Events()
	time.Sleep(50 * time.Millisecond)
	if l.Speaking() || out.has(late) {
		t.Error("it went on speaking")
	}
}

// TestLiveEnds: a server that hangs up and a microphone that stops both end it with the reason, and free the devices.
func TestLiveEnds(t *testing.T) {
	for name, x := range map[string]struct {
		mic  io.Reader
		hang bool
		want string
	}{
		"server":     {noise{}, true, "the server ended the conversation: an hour is the most"},
		"microphone": {strings.NewReader("ab"), false, "the microphone stopped"},
	} {
		c := liveServer(t, func(_ *http.Request, s *socket) {
			read(s)
			sendEvent(s, map[string]any{"type": "session.updated"})
			if x.hang {
				s.send(wsClose, append([]byte{3, 232}, "an hour is the most"...))
			}
			for read(s) != nil {
			}
		})
		s, err := c.dialLive(t.Context(), LiveSetup{})
		if err != nil {
			t.Fatal(err)
		}
		released := make(chan bool, 1)
		l := startLive(s, LiveSetup{}, x.mic, io.Discard, func() { released <- true })
		for range l.Events() {
		}
		if <-released; l.Err() == nil || !strings.Contains(l.Err().Error(), x.want) {
			t.Errorf("%s: %v, want %q", name, l.Err(), x.want)
		}
	}
}

// TestLiveRefused: what a server says instead of a conversation.
func TestLiveRefused(t *testing.T) {
	for status, want := range map[int]string{404: ErrNotLive.Error(), 501: ErrNotLive.Error(), 429: "under way", 502: "502 no server"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no server", status) }))
		_, err := NewClient(srv.URL, "", "").dialLive(t.Context(), LiveSetup{})
		if err == nil || !strings.Contains(err.Error(), want) || errors.Is(err, ErrNotLive) != (want == ErrNotLive.Error()) {
			t.Errorf("%d: %v", status, err)
		}
		srv.Close()
	}
	// Instructions or tools it won't have: no conversation without them.
	c := liveServer(t, func(_ *http.Request, s *socket) {
		read(s)
		sendEvent(s, map[string]any{"type": "error", "error": map[string]any{"message": "tools: no"}})
		read(s)
	})
	if _, err := c.dialLive(t.Context(), LiveSetup{}); err == nil || err.Error() != "tools: no" {
		t.Errorf("refused tools: %v", err)
	}
	// One that says nothing is given up with the context.
	c = liveServer(t, func(_ *http.Request, s *socket) { read(s); read(s) })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.dialLive(ctx, LiveSetup{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a silent server: %v", err)
	}
}

// TestSocketSizes: messages of every length form, both ways, and one in parts with a ping between.
func TestSocketSizes(t *testing.T) {
	c := liveServer(t, func(_ *http.Request, s *socket) {
		for range 3 {
			data, err := s.receive()
			if err != nil {
				t.Error(err)
				return
			}
			s.send(wsText, data)
		}
		s.c.Write([]byte{wsText, 2, 'a', 'b', 0x80 | wsPing, 0, 0x80 | wsMore, 1, 'c'})
		s.receive()
	})
	s, err := dialSocket(t.Context(), c.endpoint("/realtime"), http.Header{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	for _, n := range []int{5, 300, 70000} {
		want := bytes.Repeat([]byte("x"), n)
		s.send(wsText, want)
		if got, err := s.receive(); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%d bytes: got %d, %v", n, len(got), err)
		}
	}
	if got, err := s.receive(); string(got) != "abc" {
		t.Errorf("in parts: %q, %v", got, err)
	}
}
