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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// liveServer is the model's side of a conversation: serve speaks for it, once the WebSocket is there.
func liveServer(t *testing.T, serve func(r *http.Request, s *socket)) *Client {
	t.Helper()
	return liveServerThat(t, "{}", serve)
}

// liveServerThat says of itself what it can do.
func liveServerThat(t *testing.T, can string, serve func(r *http.Request, s *socket)) *Client {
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
		sendEvent(s, map[string]any{"type": "session.created", "session": json.RawMessage(can)})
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
	s, terms, err := c.dialLive(t.Context(), setup)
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
	l := startLive(s, terms, false, noise{}, out, func() { released = true })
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
		s, terms, err := c.dialLive(t.Context(), setup)
		if err != nil {
			t.Fatal(err)
		}
		l := startLive(s, terms, headphones, noise{}, io.Discard, func() {})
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
	s, terms, err := c.dialLive(t.Context(), LiveSetup{})
	if err != nil {
		t.Fatal(err)
	}
	out := &heard{}
	l := startLive(s, terms, false, noise{}, out, func() {})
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
		s, terms, err := c.dialLive(t.Context(), LiveSetup{})
		if err != nil {
			t.Fatal(err)
		}
		released := make(chan bool, 1)
		l := startLive(s, terms, false, x.mic, io.Discard, func() { released <- true })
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
		_, _, err := NewClient(srv.URL, "", "").dialLive(t.Context(), LiveSetup{})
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
	if _, _, err := c.dialLive(t.Context(), LiveSetup{}); err == nil || err.Error() != "tools: no" {
		t.Errorf("refused tools: %v", err)
	}
	// One that says nothing is given up with the context.
	c = liveServer(t, func(_ *http.Request, s *socket) { read(s); read(s) })
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := c.dialLive(ctx, LiveSetup{}); !errors.Is(err, context.DeadlineExceeded) {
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
	s.receive() // session.created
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

// room is a microphone in a room with the speakers: it hears what they play, and whoever talks.
type room struct {
	mu      sync.Mutex
	playing time.Time // when a sound last came out of the speakers
	person  bool
}

func (r *room) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if loudness(p) > 0 {
		r.playing = time.Now()
	}
	return len(p), nil
}

func (r *room) Read(p []byte) (int, error) {
	time.Sleep(time.Duration(len(p)) * time.Second / (2 * liveMicRate))
	r.mu.Lock()
	defer r.mu.Unlock()
	level := byte(20) // the room by itself
	if time.Since(r.playing) < 100*time.Millisecond || r.person {
		level = 0
		for i := 1; i < len(p); i += 2 {
			p[i-1], p[i] = 0, 8 // 2048
		}
	}
	if level > 0 {
		for i := 1; i < len(p); i += 2 {
			p[i-1], p[i] = level, 0
		}
	}
	return len(p), nil
}

// TestLiveOnlyYou: a server that keeps to one voice gets the sample, and hears the microphone while it speaks. When it takes
// its own echo for the user the reply waits and goes on; when it is the user, it stops.
func TestLiveOnlyYou(t *testing.T) {
	for _, person := range []bool{false, true} {
		t.Run(map[bool]string{false: "echo", true: "user"}[person], func(t *testing.T) {
			t.Parallel()
			around := &room{}
			var update map[string]any
			cancelled := make(chan bool, 1)
			c := liveServerThat(t, `{"audio":{"input":{"speaker":null},"output":{"voice":"default","voices":["default","ada"]}}}`, func(_ *http.Request, s *socket) {
				update = read(s)
				sendEvent(s, map[string]any{"type": "session.updated", "session": json.RawMessage(`{"audio":{"input":{"speaker":{"set":true}},"output":{"voice":"ada"}}}`)})
				sendEvent(s, map[string]any{"type": "response.created"})
				sendEvent(s, map[string]any{"type": "response.output_audio.delta", "delta": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0, 9}, 24000*3))})
				for range 8 {
					read(s)
				}
				around.mu.Lock()
				around.person = person
				around.mu.Unlock()
				sendEvent(s, map[string]any{"type": "input_audio_buffer.speech_started"})
				cancelled <- next(s)["type"] == "response.cancel"
			})
			s, terms, err := c.dialLive(t.Context(), LiveSetup{Sample: []byte{1, 2}, Voice: "ada"})
			if err != nil {
				t.Fatal(err)
			}
			if !terms.CanKnowYou || !terms.OnlyYou || terms.Voice != "ada" || len(terms.Voices) != 2 {
				t.Errorf("terms %+v", terms)
			}
			if x := string(must(json.Marshal(update))); !strings.Contains(x, `"speaker":{"sample":"AQI="}`) || !strings.Contains(x, `"output":{"voice":"ada"}`) {
				t.Errorf("sent %s", x)
			}
			l := startLive(s, terms, false, around, around, func() {})
			defer l.Close()
			held := func() bool { l.mouth.mu.Lock(); defer l.mouth.mu.Unlock(); return l.mouth.held }
			eventually(t, "it waits", held)
			eventually(t, "it is settled", func() bool { return !held() })
			if l.Speaking() == person {
				t.Errorf("speaking on: %v", l.Speaking())
			}
			if person && !<-cancelled {
				t.Error("the server wasn't told to stop")
			}
		})
	}
}

// TestLiveTerms: a server that can't keep to one voice isn't sent it, nor a voice it doesn't have.
func TestLiveTerms(t *testing.T) {
	for can, want := range map[string]LiveTerms{
		`{}`: {},
		`{"audio":{"input":{"speaker":null},"output":{"voice":"default","voices":["default"]}}}`: {CanKnowYou: true, Voices: []string{"default"}},
	} {
		sample := []byte{1, 2}
		if want.CanKnowYou {
			sample = nil
		}
		c := liveServerThat(t, can, func(_ *http.Request, s *socket) {
			if x := string(must(json.Marshal(read(s)))); strings.Contains(x, "speaker") || strings.Contains(x, "output") {
				t.Errorf("a server that can %s was sent %s", can, x)
			}
			sendEvent(s, map[string]any{"type": "session.updated", "session": json.RawMessage(can)})
		})
		s, terms, err := c.dialLive(t.Context(), LiveSetup{Sample: sample, Voice: "ada"})
		if err != nil {
			t.Fatal(err)
		}
		s.close()
		if terms.CanKnowYou != want.CanKnowYou || terms.OnlyYou || len(terms.Voices) != len(want.Voices) {
			t.Errorf("%s: %+v", can, terms)
		}
	}
}

// TestSample: a recording is kept for the user alone, a poor one is refused and leaves the old one, and it can be deleted.
func TestSample(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME")) // Windows' name for it
	if pcm, err := Sample(); pcm != nil || err != nil {
		t.Fatalf("none yet: %d bytes, %v", len(pcm), err)
	}
	file := func(pcm []byte) string {
		p := t.TempDir() + "/r.wav"
		os.WriteFile(p, makeWAV(micFormat(), pcm), 0o600)
		return p
	}
	speech := bytes.Repeat([]byte{0, 8}, micRate*5)
	if err := KeepSample(file(speech)); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string][]byte{"silence": make([]byte, micRate*20), "short": speech[:micRate*4]} {
		if err := KeepSample(file(bad)); err == nil {
			t.Errorf("%s was kept", name)
		}
	}
	if pcm, err := Sample(); err != nil || !bytes.Equal(pcm, speech) {
		t.Errorf("kept %d bytes, %v", len(pcm), err)
	}
	if fi, err := os.Stat(samplePath()); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("others can read it: %v %v", fi.Mode(), err)
	}
	if had, err := ForgetSample(); !had || err != nil {
		t.Errorf("forget: %v %v", had, err)
	}
	if had, err := ForgetSample(); had || err != nil {
		t.Errorf("forget again: %v %v", had, err)
	}
	if left, _ := os.ReadDir(filepath.Dir(samplePath())); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
