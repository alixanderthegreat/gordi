// Package acp lets another program hold a conversation with Gordi: an editor or a chat window
// starts `gordi acp` and speaks the Agent Client Protocol (https://agentclientprotocol.com),
// version 1, over its stdin and stdout.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// conn.go: JSON-RPC 2.0, one message a line, with requests going both ways.

// JSON-RPC's error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// rpcError is an error as the other side reads it.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

func errorf(code int, format string, args ...any) *rpcError {
	return &rpcError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// message is any line: a request (method and id), a notification (method alone) or an answer (id alone).
type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *rpcError       `json:"error"`
}

// conn writes messages whole, and matches the answers to its own requests.
type conn struct {
	writeMu sync.Mutex
	out     io.Writer

	mu      sync.Mutex
	next    int
	waiting map[string]chan message
}

func newConn(out io.Writer) *conn {
	return &conn{out: out, waiting: map[string]chan message{}}
}

func (c *conn) write(v any) {
	data, err := json.Marshal(v)
	if err != nil { // a value of ours that has no JSON: nothing sent is better than half a line
		return
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.out.Write(append(data, '\n')) //nolint:errcheck // a client that is gone closes stdin too, and that ends us
}

func (c *conn) notify(method string, params any) {
	c.write(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// reply answers the request id, with err when there is one.
func (c *conn) reply(id json.RawMessage, result any, err error) {
	if err == nil {
		c.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		return
	}
	var re *rpcError
	if !errors.As(err, &re) {
		re = &rpcError{Code: codeInternal, Message: err.Error()}
	}
	c.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": re})
}

// call sends a request and waits for its answer, which goes into result, or for ctx to end.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	c.mu.Lock()
	c.next++
	id := fmt.Sprintf(`"gordi-%d"`, c.next)
	answer := make(chan message, 1)
	c.waiting[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()

	c.write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(id), "method": method, "params": params})
	select {
	case m := <-answer:
		if m.Error != nil {
			return m.Error
		}
		return json.Unmarshal(m.Result, result)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// answered hands an answer to the call waiting for it; one that nothing waits for is dropped.
func (c *conn) answered(m message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ch := c.waiting[string(m.ID)]; ch != nil {
		delete(c.waiting, string(m.ID))
		ch <- m
	}
}

// read passes each request and notification to handle, in order, until in ends.
func (c *conn) read(in io.Reader, handle func(message)) error {
	r := bufio.NewReader(in)
	for {
		line, err := r.ReadBytes('\n') // no limit on a line: a message may carry a whole file
		if line = bytes.TrimSpace(line); len(line) > 0 {
			var m message
			switch {
			case json.Unmarshal(line, &m) != nil:
				c.reply(json.RawMessage("null"), nil, errorf(codeParse, "not a JSON-RPC message"))
			case m.Method != "":
				handle(m)
			case len(m.ID) > 0:
				c.answered(m)
			default:
				c.reply(json.RawMessage("null"), nil, errorf(codeInvalidRequest, "neither a request nor an answer"))
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
