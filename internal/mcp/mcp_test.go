package mcp

// Tests for the MCP client.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/alixanderthegreat/gordi/internal/version"
)

// fakeTransport answers each method from a table and records what was sent.
type fakeTransport struct {
	mu       sync.Mutex
	answers  map[string]Response
	sendErr  error
	closeErr error
	sent     []Request
	notified []Notification
	closed   bool
}

func (f *fakeTransport) Send(req Request) (Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, req)
	if f.sendErr != nil {
		return Response{}, f.sendErr
	}
	r := f.answers[req.Method]
	r.JSONRPC, r.ID = "2.0", req.ID
	return r, nil
}

func (f *fakeTransport) Notify(n Notification) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notified = append(f.notified, n)
	return nil
}

func (f *fakeTransport) Close() error {
	f.closed = true
	return f.closeErr
}

// asJSON round-trips v through JSON into a generic value, as a server would see it.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func server(tools ...map[string]any) *fakeTransport {
	list := make([]any, len(tools))
	for i, tl := range tools {
		list[i] = tl
	}
	return &fakeTransport{answers: map[string]Response{
		"initialize": {Result: map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
			"serverInfo": map[string]any{"name": "srv", "version": "9"}}},
		"tools/list": {Result: map[string]any{"tools": list}},
		"tools/call": {Result: map[string]any{"content": []any{map[string]any{"type": "text", "text": "hi"}}}},
	}}
}

func TestClientHandshakeAndCalls(t *testing.T) {
	ft := server(map[string]any{"name": "echo", "description": "Echo it", "inputSchema": map[string]any{"type": "object"}})
	c := NewClient(ft)
	if err := c.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	if si := c.ServerInfo(); si.Name != "srv" || si.Version != "9" {
		t.Errorf("server info %+v", si)
	}
	init := asJSON(t, ft.sent[0]).(map[string]any)
	wantParams := map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "gordi", "version": version.String()}}
	if init["jsonrpc"] != "2.0" || init["method"] != "initialize" || init["id"] != float64(1) || fmt.Sprint(init["params"]) != fmt.Sprint(wantParams) {
		t.Errorf("initialize request %v", init)
	}
	if len(ft.notified) != 1 {
		t.Fatalf("notifications %v", ft.notified)
	}
	note := asJSON(t, ft.notified[0]).(map[string]any)
	if note["method"] != "notifications/initialized" || note["jsonrpc"] != "2.0" {
		t.Errorf("initialized notification %v", note)
	}
	if _, has := note["id"]; has {
		t.Error("a notification carries an id")
	}
	if _, has := note["params"]; has {
		t.Error("initialized notification carries params")
	}

	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" || tools[0].Description != "Echo it" {
		t.Fatalf("tools %+v %v", tools, err)
	}
	list := asJSON(t, ft.sent[1]).(map[string]any)
	if list["method"] != "tools/list" || list["id"] != float64(2) {
		t.Errorf("tools/list request %v", list)
	}
	if _, has := list["params"]; has {
		t.Error("tools/list carries params")
	}

	res, err := c.CallTool(context.Background(), "echo", map[string]any{"text": "hi"})
	if err != nil || len(res.Content) != 1 || res.Content[0].Text != "hi" || res.Content[0].Type != "text" || res.IsError {
		t.Fatalf("call %+v %v", res, err)
	}
	call := asJSON(t, ft.sent[2]).(map[string]any)
	if call["method"] != "tools/call" || call["id"] != float64(3) ||
		fmt.Sprint(call["params"]) != fmt.Sprint(map[string]any{"name": "echo", "arguments": map[string]any{"text": "hi"}}) {
		t.Errorf("tools/call request %v", call)
	}

	if err := c.Close(); err != nil || !ft.closed {
		t.Errorf("close: %v %v", err, ft.closed)
	}
}

func TestClientErrors(t *testing.T) {
	ft := server()
	ft.answers["tools/call"] = Response{Result: map[string]any{"content": []any{map[string]any{"type": "text", "text": "bad input"}}, "isError": true}}
	c := NewClient(ft)
	res, err := c.CallTool(context.Background(), "echo", nil)
	if err != nil || !res.IsError || res.Content[0].Text != "bad input" {
		t.Errorf("isError result: %+v %v", res, err)
	}

	ft.answers["tools/call"] = Response{Error: &RPCError{Code: -32601, Message: "no such tool"}}
	_, err = c.CallTool(context.Background(), "nope", nil)
	if err == nil || !strings.Contains(err.Error(), "-32601") || !strings.Contains(err.Error(), "no such tool") ||
		!strings.Contains(err.Error(), "nope") || !strings.HasPrefix(err.Error(), "mcp") {
		t.Errorf("rpc error: %v", err)
	}

	ft.answers["tools/list"] = Response{Result: map[string]any{"tools": "not a list"}}
	if _, err := c.ListTools(context.Background()); err == nil {
		t.Error("undecodable tools/list: no error")
	}

	ft.sendErr = errors.New("pipe broke")
	if err := c.Initialize(context.Background()); err == nil || !strings.Contains(err.Error(), "pipe broke") {
		t.Errorf("transport failure: %v", err)
	}
}

func TestRegistry(t *testing.T) {
	a := server(
		map[string]any{"name": "read", "description": "Read a thing", "inputSchema": map[string]any{
			"type": "object", "required": []any{"path"},
			"properties": map[string]any{"path": map[string]any{"type": "string", "description": "Where"}, "raw": "boolean", "odd": 7.0},
		}},
		map[string]any{"name": "shared", "inputSchema": map[string]any{}},
	)
	b := server(map[string]any{"name": "shared", "description": "b's", "inputSchema": map[string]any{"type": "object"}})
	r := NewRegistry()
	if names := r.ServerNames(); names == nil || len(names) != 0 {
		t.Errorf("empty registry names %#v", names)
	}
	if err := r.AddServer(context.Background(), "a", a); err != nil {
		t.Fatal(err)
	}
	if err := r.AddServer(context.Background(), "b", b); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.ServerNames(), ","); got != "a,b" {
		t.Errorf("names %q", got)
	}
	var names []string
	for _, tl := range r.AllTools() {
		names = append(names, tl.Name)
	}
	if strings.Join(names, ",") != "read,shared,shared" {
		t.Errorf("all tools %v", names)
	}
	if c, tl, ok := r.FindTool("shared"); !ok || tl.Description != "" || c == nil {
		t.Errorf("first server wins: %+v %v", tl, ok)
	}
	if _, _, ok := r.FindTool("missing"); ok {
		t.Error("found a missing tool")
	}
	if len(r.ServerTools("b")) != 1 || r.ServerTools("zzz") != nil {
		t.Error("server tools")
	}

	api := r.AllAPITools()
	if len(api) != 3 {
		t.Fatalf("api tools %d", len(api))
	}
	read := api[0]
	if read.Name != "read" || read.Description != "Read a thing" || read.InputSchema.Type != "object" ||
		strings.Join(read.InputSchema.Required, ",") != "path" {
		t.Errorf("read %+v", read)
	}
	if p := read.InputSchema.Properties["path"]; p.Type != "string" || p.Description != "Where" {
		t.Errorf("path property %+v", p)
	}
	if p := read.InputSchema.Properties["raw"]; p.Type != "boolean" {
		t.Errorf("bare-string property %+v", p)
	}
	if p, ok := read.InputSchema.Properties["odd"]; !ok || p.Type != "" || p.Description != "" {
		t.Errorf("odd property %+v %v", p, ok)
	}
	if s := api[1]; s.Description != `Tool "shared" from MCP server` || s.InputSchema.Type != "object" {
		t.Errorf("defaults %+v", s)
	}

	if err := r.Disconnect("a"); err != nil || !a.closed {
		t.Errorf("disconnect: %v", err)
	}
	if got := strings.Join(r.ServerNames(), ","); got != "b" {
		t.Errorf("after disconnect %q", got)
	}
	if err := r.Disconnect("a"); err == nil || !strings.Contains(err.Error(), `a`) {
		t.Errorf("unknown server: %v", err)
	}
	b.closeErr = errors.New("stuck")
	if err := r.Disconnect("b"); err == nil || len(r.ServerNames()) != 1 {
		t.Errorf("failed close keeps the server: %v %v", err, r.ServerNames())
	}

	bad := server()
	bad.answers["initialize"] = Response{Error: &RPCError{Code: 1, Message: "no"}}
	if err := r.AddServer(context.Background(), "bad", bad); err == nil || !strings.Contains(err.Error(), "bad") {
		t.Errorf("failed handshake: %v", err)
	}
	if strings.Join(r.ServerNames(), ",") != "b" {
		t.Errorf("a failed server was kept: %v", r.ServerNames())
	}
}

// TestHelperMCPServer is not a test: run as a child by TestStdio, it is a tiny MCP server
// on stdin/stdout - it answers each request with its method and id, and logs to stderr.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("MCP_HELPER") != "1" {
		t.Skip("helper process")
	}
	fmt.Fprintln(os.Stderr, "helper starting "+os.Getenv("MCP_EXTRA"))
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 1<<25)
	for in.Scan() { // ends with stdin; the server just exits
		var m map[string]any
		json.Unmarshal(in.Bytes(), &m) //nolint:errcheck
		if _, has := m["id"]; !has {
			continue // a notification
		}
		result := map[string]any{"method": m["method"]}
		if m["method"] == "big" {
			result["blob"] = strings.Repeat("x", 3<<20)
		}
		if m["method"] == "quit" {
			os.Exit(0)
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m["id"], "result": result})
		fmt.Println(string(b))
	}
	os.Exit(0)
}

type lockedBuffer struct {
	mu sync.Mutex
	sb strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sb.String()
}

func TestStdio(t *testing.T) {
	logs := &lockedBuffer{}
	StderrLog = logs
	defer func() { StderrLog = nil }()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tr, err := NewStdioTransport(self, []string{"-test.run=^TestHelperMCPServer$"}, []string{"MCP_HELPER=1", "MCP_EXTRA=from-env"})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.Send(Request{JSONRPC: "2.0", ID: 1, Method: "ping"})
	if err != nil || fmt.Sprint(resp.Result) != "map[method:ping]" {
		t.Fatalf("send: %+v %v", resp, err)
	}
	if err := tr.Notify(Notification{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		t.Fatal(err)
	}
	resp, err = tr.Send(Request{JSONRPC: "2.0", ID: 2, Method: "big"})
	if err != nil || len(fmt.Sprint(resp.Result)) < 3<<20 {
		t.Fatalf("a 3 MB line: %v", err)
	}
	if _, err := tr.Send(Request{JSONRPC: "2.0", ID: 3, Method: "quit"}); err == nil {
		t.Error("server gone: no error")
	}
	tr.Close() //nolint:errcheck

	got := logs.String()
	base := filepath.Base(self)
	if !strings.Contains(got, "["+base+"] helper starting from-env\n") {
		t.Errorf("stderr log %q", got)
	}
	if _, err := NewStdioTransport("/no/such/program", nil, nil); err == nil {
		t.Error("missing program: no error")
	}
}

func TestHTTP(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Content-Type")+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Accept")+" "+string(body))
		mu.Unlock()
		if strings.Contains(string(body), `"fail"`) {
			http.Error(w, "nope", http.StatusTeapot)
			return
		}
		if strings.Contains(string(body), `"id"`) {
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"ok":true}}`)
		}
	}))
	defer srv.Close()

	tr := NewHTTPTransport(srv.URL+"//", "Bearer abc")
	resp, err := tr.Send(Request{JSONRPC: "2.0", ID: 1, Method: "ping"})
	if err != nil || fmt.Sprint(resp.Result) != "map[ok:true]" {
		t.Fatalf("send %+v %v", resp, err)
	}
	if err := tr.Notify(Notification{JSONRPC: "2.0", Method: "notifications/initialized"}); err != nil {
		t.Fatal(err)
	}
	_, err = tr.Send(Request{JSONRPC: "2.0", ID: 2, Method: "fail"})
	if err == nil || !strings.Contains(err.Error(), "418") || !strings.Contains(err.Error(), "nope") || !strings.HasPrefix(err.Error(), "mcp") {
		t.Errorf("non-2xx: %v", err)
	}
	if err := tr.Close(); err != nil {
		t.Error(err)
	}
	if NewHTTPTransport(srv.URL, "").Notify(Notification{JSONRPC: "2.0", Method: "x"}) != nil {
		t.Error("notify without auth")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(seen[0], "POST /message application/json Bearer abc application/json {") ||
		!strings.HasPrefix(seen[1], "POST /message application/json Bearer abc") {
		t.Errorf("requests %q", seen)
	}
	if !strings.HasPrefix(seen[len(seen)-1], "POST /message application/json  ") {
		t.Errorf("no auth header expected: %q", seen[len(seen)-1])
	}
}
