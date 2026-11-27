package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// StderrLog, when set, receives each line a stdio server writes to its stderr, as
// "TIMESTAMP [NAME] LINE\n". When nil, those lines go to the standard log package. Set it before
// starting servers.
var StderrLog io.Writer

// maxLine is the longest line a server may send on stdout.
const maxLine = 32 << 20

// StdioTransport runs a server as a child process and speaks newline-delimited JSON on its
// stdin and stdout.
type StdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
	name   string        // base name of the command, for the stderr log
	logged chan struct{} // closed once stderr has been read to its end

	mu sync.Mutex // one exchange on the pipes at a time
}

// NewStdioTransport starts command with args. env holds KEY=VALUE pairs added to the inherited
// environment.
func NewStdioTransport(command string, args []string, env []string) (*StdioTransport, error) {
	cmd := exec.Command(command, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdio %s: %w", command, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdio %s: %w", command, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdio %s: %w", command, err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("mcp stdio %s: starting: %w", command, err)
	}

	out := bufio.NewScanner(stdout)
	out.Buffer(make([]byte, 64<<10), maxLine)
	t := &StdioTransport{
		cmd:    cmd,
		stdin:  stdin,
		stdout: out,
		name:   filepath.Base(command),
		logged: make(chan struct{}),
	}
	go t.logStderr(stderr)
	return t, nil
}

// logStderr copies the child's stderr, line by line, to StderrLog or the log package, so the
// child never blocks on a full pipe and nothing reaches the terminal.
func (t *StdioTransport) logStderr(r io.Reader) {
	defer close(t.logged)
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 4<<10), 1<<20)
	for lines.Scan() {
		if w := StderrLog; w != nil {
			fmt.Fprintf(w, "%s [%s] %s\n", time.Now().Format(time.RFC3339), t.name, lines.Text())
		} else {
			log.Printf("[%s] %s", t.name, lines.Text())
		}
	}
	// A line too long to scan stops the logging; drain the rest so the child doesn't block.
	io.Copy(io.Discard, r) //nolint:errcheck
}

// writeLine sends v as one line of JSON. The caller holds t.mu.
func (t *StdioTransport) writeLine(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = t.stdin.Write(append(b, '\n'))
	return err
}

// Send writes req and reads the next line from the server as its response.
func (t *StdioTransport) Send(req Request) (Response, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.writeLine(req); err != nil {
		return Response{}, fmt.Errorf("mcp stdio %s: writing %s: %w", t.name, req.Method, err)
	}
	if !t.stdout.Scan() {
		if err := t.stdout.Err(); err != nil {
			return Response{}, fmt.Errorf("mcp stdio %s: reading %s: %w", t.name, req.Method, err)
		}
		return Response{}, errors.New("mcp stdio " + t.name + ": server closed the connection")
	}
	var resp Response
	if err := json.Unmarshal(t.stdout.Bytes(), &resp); err != nil {
		return Response{}, fmt.Errorf("mcp stdio %s: decoding %s response: %w", t.name, req.Method, err)
	}
	return resp, nil
}

// Notify writes n; nothing is read back.
func (t *StdioTransport) Notify(n Notification) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.writeLine(n); err != nil {
		return fmt.Errorf("mcp stdio %s: writing %s: %w", t.name, n.Method, err)
	}
	return nil
}

// Close closes the child's stdin, which tells it to exit, and waits for it.
func (t *StdioTransport) Close() error {
	t.stdin.Close() //nolint:errcheck // the wait says how the child ended
	<-t.logged      // all stderr read before Wait closes the pipe
	return t.cmd.Wait()
}
