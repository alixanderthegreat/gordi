package voice

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// socket.go: the little of WebSocket (RFC 6455) that a live conversation needs.

// The kinds of a WebSocket's frames.
const (
	wsMore   = 0
	wsText   = 1
	wsBinary = 2
	wsClose  = 8
	wsPing   = 9
	wsPong   = 10
)

const (
	wsMost    = 16 << 20 // bytes in a message
	wsPatient = 30 * time.Second
	wsDial    = 10 * time.Second
)

var errSocketClosed = errors.New("the server ended the conversation")

// socket is one end of a WebSocket. One goroutine may read while others write.
type socket struct {
	c      net.Conn
	r      *bufio.Reader
	client bool // this end masks what it sends; the tests' server doesn't

	mu sync.Mutex // for writing
}

// wsAccept is the answer to a client's key.
func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// refusal is a server's answer other than a WebSocket.
type refusal struct {
	status int
	body   string
}

func (e *refusal) Error() string {
	return strings.TrimSpace(fmt.Sprintf("the server answered %d %s", e.status, e.body))
}

// dialSocket opens a WebSocket to an http or https address.
func dialSocket(ctx context.Context, at string, header http.Header) (*socket, error) {
	ctx, cancel := context.WithTimeout(ctx, wsDial)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, at, nil)
	if err != nil {
		return nil, err
	}
	port := map[string]string{"http": "80", "https": "443"}[r.URL.Scheme]
	if port == "" || r.URL.Host == "" {
		return nil, fmt.Errorf("%q isn't an http address", at)
	}
	if p := r.URL.Port(); p != "" {
		port = p
	}
	var nonce [16]byte
	binary.NativeEndian.PutUint64(nonce[:], rand.Uint64())
	binary.NativeEndian.PutUint64(nonce[8:], rand.Uint64())
	key := base64.StdEncoding.EncodeToString(nonce[:])
	r.Header = header.Clone()
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	r.Header.Set("Sec-WebSocket-Version", "13")
	r.Header.Set("Sec-WebSocket-Key", key)

	var dialer interface {
		DialContext(context.Context, string, string) (net.Conn, error)
	} = &net.Dialer{}
	if r.URL.Scheme == "https" {
		dialer = &tls.Dialer{}
	}
	c, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(r.URL.Hostname(), port))
	if err != nil {
		return nil, err
	}
	unhook := context.AfterFunc(ctx, func() { c.SetDeadline(time.Now()) }) // ends a wait for the answer
	s := &socket{c: c, r: bufio.NewReader(c), client: true}
	answer, err := func() (*http.Response, error) {
		if err := r.Write(c); err != nil {
			return nil, err
		}
		return http.ReadResponse(s.r, r)
	}()
	if !unhook() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		c.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("the server didn't take the conversation: %w", ctx.Err())
		}
		return nil, err
	}
	if answer.StatusCode != http.StatusSwitchingProtocols {
		defer c.Close()
		c.SetDeadline(time.Now().Add(time.Second))
		why, _ := io.ReadAll(io.LimitReader(answer.Body, 500))
		return nil, &refusal{answer.StatusCode, string(bytes.TrimSpace(why))}
	}
	if answer.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		c.Close()
		return nil, errors.New("the server's WebSocket answer doesn't fit")
	}
	return s, nil
}

// send writes a whole message.
func (s *socket) send(kind byte, data []byte) error { return s.sendWithin(wsPatient, kind, data) }

func (s *socket) sendWithin(d time.Duration, kind byte, data []byte) error {
	frame := []byte{0x80 | kind}
	switch n := len(data); {
	case n < 126:
		frame = append(frame, byte(n))
	case n < 1<<16:
		frame = binary.BigEndian.AppendUint16(append(frame, 126), uint16(n))
	default:
		frame = binary.BigEndian.AppendUint64(append(frame, 127), uint64(n))
	}
	start := len(frame)
	if s.client {
		frame[1] |= 0x80
		frame = binary.NativeEndian.AppendUint32(frame, rand.Uint32())
		start = len(frame)
	}
	frame = append(frame, data...)
	if s.client {
		wsMask(frame[start:], frame[start-4:start])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.c.SetWriteDeadline(time.Now().Add(d))
	_, err := s.c.Write(frame)
	return err
}

// close says goodbye, and ends the connection.
func (s *socket) close() {
	s.c.SetWriteDeadline(time.Now().Add(time.Second))                            // one that is stuck gives up too
	s.sendWithin(time.Second, wsClose, binary.BigEndian.AppendUint16(nil, 1000)) //nolint:errcheck // it is over either way
	s.c.Close()
}

// receive gives the next message. It answers pings, and pings itself when nothing comes for a while.
func (s *socket) receive() ([]byte, error) {
	var kind byte
	var data []byte
	for {
		first, body, err := s.frame(wsMost - len(data))
		if err != nil {
			return nil, err
		}
		last, op := first&0x80 != 0, first&0x0f
		switch {
		case first&0x70 != 0:
			return nil, errors.New("a frame with an extension nobody asked for")
		case op >= wsClose && (!last || len(body) > 125):
			return nil, errors.New("a control frame in parts")
		case op == wsClose:
			if len(body) > 2 {
				return nil, fmt.Errorf("%w: %s", errSocketClosed, body[2:])
			}
			return nil, errSocketClosed
		case op == wsPing:
			if err := s.send(wsPong, body); err != nil {
				return nil, err
			}
			continue
		case op == wsPong:
			continue
		case op == wsText || op == wsBinary:
			if kind != 0 {
				return nil, errors.New("a message inside another")
			}
			kind = op
		case op != wsMore || kind == 0:
			return nil, fmt.Errorf("a frame of kind %d", op)
		}
		if data = append(data, body...); !last {
			continue
		}
		if kind == wsText && !utf8.Valid(data) {
			return nil, errors.New("text that isn't UTF-8")
		}
		return data, nil
	}
}

// frame reads one frame of at most so many bytes.
func (s *socket) frame(most int) (first byte, body []byte, err error) {
	for waited := false; ; waited = true {
		s.c.SetReadDeadline(time.Now().Add(wsPatient))
		_, err := s.r.Peek(1)
		if err == nil {
			break
		}
		if e, ok := err.(net.Error); !ok || !e.Timeout() || waited {
			return 0, nil, err
		}
		if err := s.send(wsPing, nil); err != nil {
			return 0, nil, err
		}
	}
	var head [14]byte
	if _, err := io.ReadFull(s.r, head[:2]); err != nil {
		return 0, nil, err
	}
	masked := head[1]&0x80 != 0
	if masked == s.client {
		return 0, nil, errors.New("a frame masked the wrong way round")
	}
	n := uint64(head[1] & 0x7f)
	if more := map[uint64]int{126: 2, 127: 8}[n]; more > 0 {
		if _, err := io.ReadFull(s.r, head[2:2+more]); err != nil {
			return 0, nil, err
		}
		n = 0
		for _, b := range head[2 : 2+more] {
			n = n<<8 | uint64(b)
		}
	}
	if n > uint64(most) {
		return 0, nil, errors.New("the message is too long")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(s.r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	body = make([]byte, n)
	if _, err := io.ReadFull(s.r, body); err != nil {
		return 0, nil, err
	}
	wsMask(body, mask[:])
	return head[0], body, nil
}

// wsMask puts a mask on data, or takes it off.
func wsMask(data, mask []byte) {
	for i := range data {
		data[i] ^= mask[i%4]
	}
}
