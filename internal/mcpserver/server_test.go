package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// client talks to a Server over pipes, like an app does over stdio.
type client struct {
	t     *testing.T
	srv   *Server
	in    *io.PipeWriter
	lines chan string
	done  chan error
}

func start(t *testing.T, dir string, groups []string, setup ...func(*Server)) *client {
	t.Helper()
	s, err := New(dir, "test-server", "v9.9.9", groups, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range setup {
		f(s)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{t: t, srv: s, in: inW, lines: make(chan string, 100), done: make(chan error, 1)}
	go func() {
		c.done <- s.Serve(context.Background(), inR, outW)
		outW.Close()
	}()
	go func() {
		r := bufio.NewReader(outR)
		for {
			line, err := r.ReadString('\n')
			if line != "" {
				c.lines <- line
			}
			if err != nil {
				close(c.lines)
				return
			}
		}
	}()
	t.Cleanup(func() {
		inW.Close()
		select {
		case <-c.done:
		case <-time.After(10 * time.Second):
			t.Error("server did not stop after stdin closed")
		}
		s.Close()
	})
	return c
}

func (c *client) sendRaw(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) send(v any) {
	c.t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		c.t.Fatal(err)
	}
	c.sendRaw(string(raw))
}

func (c *client) request(id any, method string, params any) {
	c.t.Helper()
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	c.send(m)
}

func (c *client) notify(method string, params any) {
	c.t.Helper()
	c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// recv returns the next message as raw JSON fields.
func (c *client) recv() map[string]json.RawMessage {
	c.t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			c.t.Fatal("server closed its output")
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			c.t.Fatalf("bad JSON from server: %v: %s", err, line)
		}
		if string(m["jsonrpc"]) != `"2.0"` {
			c.t.Fatalf("missing jsonrpc 2.0: %s", line)
		}
		return m
	case <-time.After(10 * time.Second):
		c.t.Fatal("no response from server")
	}
	return nil
}

func field[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

type callResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

// call runs a tool and returns its text and isError.
func (c *client) call(name string, args any) (string, bool) {
	c.t.Helper()
	c.request(1, "tools/call", map[string]any{"name": name, "arguments": args})
	m := c.recv()
	if m["error"] != nil {
		c.t.Fatalf("%s: protocol error %s", name, m["error"])
	}
	r := field[callResult](c.t, m["result"])
	if len(r.Content) != 1 || r.Content[0].Type != "text" {
		c.t.Fatalf("%s: want one text content, got %s", name, m["result"])
	}
	return r.Content[0].Text, r.IsError
}

type initResult struct {
	ProtocolVersion string `json:"protocolVersion"`
	Capabilities    struct {
		Tools struct {
			ListChanged *bool `json:"listChanged"`
		} `json:"tools"`
	} `json:"capabilities"`
	ServerInfo struct{ Name, Version string } `json:"serverInfo"`
}

type listResult struct {
	Tools []struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"inputSchema"`
	} `json:"tools"`
}

var allGroups = []string{"read", "write", "git", "go", "python", "js"}

func TestInitializeVersions(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})
	for _, tc := range []struct{ asked, want string }{
		{"2025-11-25", "2025-11-25"},
		{"2025-06-18", "2025-06-18"},
		{"2025-03-26", "2025-03-26"},
		{"2024-11-05", "2024-11-05"},
		{"2026-07-28", "2025-11-25"}, // stateless revision: we answer with ours
		{"1999-01-01", "2025-11-25"},
		{"", "2025-11-25"},
	} {
		c.request(1, "initialize", map[string]any{
			"protocolVersion": tc.asked,
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test", "version": "1"},
		})
		res := field[initResult](t, c.recv()["result"])
		if res.ProtocolVersion != tc.want {
			t.Errorf("asked %q: got %q, want %q", tc.asked, res.ProtocolVersion, tc.want)
		}
		if res.Capabilities.Tools.ListChanged == nil || *res.Capabilities.Tools.ListChanged {
			t.Errorf("capabilities.tools.listChanged should be false")
		}
		if res.ServerInfo.Name != "test-server" || res.ServerInfo.Version != "v9.9.9" {
			t.Errorf("serverInfo = %+v", res.ServerInfo)
		}
	}
}

func TestIDsAndPing(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})
	c.sendRaw(`{"jsonrpc":"2.0","id":"req-1","method":"ping"}`)
	m := c.recv()
	if string(m["id"]) != `"req-1"` || string(m["result"]) != `{}` {
		t.Errorf("string id: %v", m)
	}
	c.sendRaw(`{"jsonrpc":"2.0","id":42,"method":"ping"}`)
	if m := c.recv(); string(m["id"]) != `42` {
		t.Errorf("number id: id = %s", m["id"])
	}
}

func TestNotificationsAreNeverAnswered(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})
	c.notify("notifications/initialized", map[string]any{})
	c.notify("notifications/roots/list_changed", map[string]any{})
	c.notify("something/unknown", nil)
	c.notify("notifications/cancelled", map[string]any{"requestId": 999})
	c.request(5, "ping", nil)
	if m := c.recv(); string(m["id"]) != "5" {
		t.Fatalf("first answer should be the ping, got %v", m)
	}
}

func TestUnknownMethodAndDiscover(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})
	// A 2026-07-28 client probes with server/discover, then falls back.
	c.request(1, "server/discover", map[string]any{})
	m := c.recv()
	e := field[rpcError](t, m["error"])
	if e.Code != codeMethodNotFound || string(m["id"]) != "1" {
		t.Fatalf("server/discover: got %v", m)
	}
	c.request(2, "initialize", map[string]any{"protocolVersion": "2025-11-25"})
	if m := c.recv(); m["result"] == nil {
		t.Fatalf("initialize after discover failed: %v", m)
	}
}

func TestParseErrorsKeepServing(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})
	c.sendRaw(`{not json`)
	m := c.recv()
	if e := field[rpcError](t, m["error"]); e.Code != codeParseError || string(m["id"]) != "null" {
		t.Errorf("parse error: %v", m)
	}
	c.sendRaw(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`)
	if e := field[rpcError](t, c.recv()["error"]); e.Code != codeInvalidRequest {
		t.Errorf("batch: code %d", e.Code)
	}
	c.sendRaw("")    // empty lines are skipped
	c.sendRaw("   ") // and blank ones
	c.request(3, "ping", nil)
	if m := c.recv(); string(m["id"]) != "3" {
		t.Errorf("after errors: %v", m)
	}
}

func TestToolsList(t *testing.T) {
	for _, tc := range []struct {
		groups []string
		want   []string
	}{
		{[]string{"read"}, []string{"read_file", "list_directory", "search_content"}},
		{[]string{"read", "git_read"}, []string{"read_file", "list_directory", "search_content", "git_status", "git_diff", "git_log"}},
		{[]string{"git_read", "git"}, []string{"git_status", "git_diff", "git_log", "git_commit", "git_branch"}},
		{allGroups, []string{"read_file", "list_directory", "search_content", "write_file", "edit_file", "move_file", "delete_file",
			"git_status", "git_diff", "git_log", "git_commit", "git_branch", "go_build", "go_test", "pytest", "js_test"}},
		{nil, []string{}},
	} {
		c := start(t, t.TempDir(), tc.groups)
		c.request(1, "tools/list", map[string]any{})
		raw := c.recv()["result"]
		if !strings.Contains(string(raw), `"tools":[`) {
			t.Fatalf("tools must be a list, never null: %s", raw)
		}
		res := field[listResult](t, raw)
		got := []string{}
		for _, tool := range res.Tools {
			got = append(got, tool.Name)
			if tool.Description == "" {
				t.Errorf("%s has no description", tool.Name)
			}
			if tool.InputSchema["type"] != "object" {
				t.Errorf("%s: schema type %v", tool.Name, tool.InputSchema["type"])
			}
			if _, ok := tool.InputSchema["properties"].(map[string]any); !ok {
				t.Errorf("%s: schema needs properties, even when empty", tool.Name)
			}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("groups %v: tools %v, want %v", tc.groups, got, tc.want)
		}
	}
}

func TestUnknownGroup(t *testing.T) {
	if _, err := New(t.TempDir(), "x", "v", []string{"read", "shell"}, nil); err == nil {
		t.Fatal("want an error for an unknown group")
	}
}

func TestToolCallErrors(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})

	c.request(1, "tools/call", map[string]any{"name": "write_file", "arguments": map[string]any{}})
	if e := field[rpcError](t, c.recv()["error"]); e.Code != codeInvalidParams {
		t.Errorf("tool not in this server: code %d", e.Code)
	}

	// Bad arguments are a tool error the model can read, not a protocol error.
	for _, args := range []any{nil, map[string]any{}, map[string]any{"path": nil}} {
		text, isErr := c.call("read_file", args)
		if !isErr || text != "Error: missing argument: path" {
			t.Errorf("args %v: %q %v", args, text, isErr)
		}
	}
	if text, isErr := c.call("read_file", map[string]any{"path": 3}); !isErr || !strings.HasPrefix(text, "Error: invalid arguments") {
		t.Errorf("wrong type: %q", text)
	}
	if text, isErr := c.call("read_file", []string{"x"}); !isErr || text != "Error: arguments must be an object" {
		t.Errorf("array args: %q", text)
	}
}

func TestArgumentsMayBeMissingForToolsWithoutParams(t *testing.T) {
	dir := t.TempDir()
	c := start(t, dir, []string{"read"}, func(s *Server) {
		s.tools = append(s.tools, &Tool{Name: "noargs", call: func(_ context.Context, _ *Server, args json.RawMessage) Result {
			var a struct{}
			if msg := decodeArgs(args, &a); msg != "" {
				return errorf("%s", msg)
			}
			return textResult("fine")
		}})
	})
	for _, params := range []string{
		`{"name":"noargs"}`,
		`{"name":"noargs","arguments":null}`,
		`{"name":"noargs","arguments":{}}`,
	} {
		c.sendRaw(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + params + `}`)
		r := field[callResult](t, c.recv()["result"])
		if r.IsError || r.Content[0].Text != "fine" {
			t.Errorf("%s: %+v", params, r)
		}
	}
}

// slowTool blocks until its call is cancelled (or a long time passes) and
// reports on stopped when it returns.
func slowTool(stopped chan<- string) func(*Server) {
	return func(s *Server) {
		s.tools = append(s.tools, &Tool{Name: "slow", call: func(ctx context.Context, _ *Server, _ json.RawMessage) Result {
			select {
			case <-ctx.Done():
				stopped <- "cancelled"
			case <-time.After(30 * time.Second):
				stopped <- "timeout"
			}
			return textResult("done")
		}})
	}
}

func TestPingWhileToolRuns(t *testing.T) {
	stopped := make(chan string, 1)
	c := start(t, t.TempDir(), nil, slowTool(stopped))
	c.request(1, "tools/call", map[string]any{"name": "slow"})
	c.request(2, "ping", nil)
	if m := c.recv(); string(m["id"]) != "2" {
		t.Fatalf("ping should answer while the tool runs, got %v", m)
	}
}

func TestCancelledCallGetsNoResponse(t *testing.T) {
	stopped := make(chan string, 1)
	c := start(t, t.TempDir(), nil, slowTool(stopped))
	c.request("abc", "tools/call", map[string]any{"name": "slow"})
	time.Sleep(50 * time.Millisecond)
	c.notify("notifications/cancelled", map[string]any{"requestId": "abc", "reason": "user"})
	select {
	case how := <-stopped:
		if how != "cancelled" {
			t.Fatalf("tool %s", how)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool was not cancelled")
	}
	c.request(2, "ping", nil)
	if m := c.recv(); string(m["id"]) != "2" {
		t.Fatalf("cancelled call must not be answered, got %v", m)
	}
}

func TestEOFCancelsRunningCalls(t *testing.T) {
	stopped := make(chan string, 1)
	c := start(t, t.TempDir(), nil, slowTool(stopped))
	c.request(1, "tools/call", map[string]any{"name": "slow"})
	time.Sleep(50 * time.Millisecond)
	c.in.Close()
	select {
	case how := <-stopped:
		if how != "cancelled" {
			t.Fatalf("tool %s", how)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tool kept running after stdin closed")
	}
	select {
	case err := <-c.done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
		c.done <- nil // for cleanup
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return")
	}
}

func TestPanicInToolIsAnError(t *testing.T) {
	c := start(t, t.TempDir(), nil, func(s *Server) {
		s.tools = append(s.tools, &Tool{Name: "boom", call: func(context.Context, *Server, json.RawMessage) Result {
			panic("kaboom")
		}})
	})
	text, isErr := c.call("boom", nil)
	if !isErr || !strings.Contains(text, "kaboom") {
		t.Errorf("%q %v", text, isErr)
	}
	c.request(2, "ping", nil) // still alive
	c.recv()
}

func TestBigMessage(t *testing.T) {
	dir := t.TempDir()
	c := start(t, dir, allGroups, func(s *Server) { s.maxReadLines = -1 })
	content := strings.Repeat("æøå <&> \"x\"\n", 200_000) // ~2.4 MB, needs escaping
	text, isErr := c.call("write_file", map[string]any{"path": "big.txt", "content": content})
	if isErr {
		t.Fatal(text)
	}
	got, err := os.ReadFile(filepath.Join(dir, "big.txt"))
	if err != nil || string(got) != content {
		t.Fatalf("big file not written correctly (%d bytes, %v)", len(got), err)
	}
	text, _ = c.call("read_file", map[string]any{"path": "big.txt"})
	if text != content {
		t.Fatal("big file not read back correctly")
	}
}

func TestTooLongMessage(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"}, func(s *Server) { s.maxLine = 1000 })
	c.sendRaw(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("a", 5000) + `"}}`)
	if e := field[rpcError](t, c.recv()["error"]); e.Code != codeParseError {
		t.Errorf("code %d", e.Code)
	}
	c.request(2, "ping", nil)
	if m := c.recv(); string(m["id"]) != "2" {
		t.Errorf("after too long message: %v", m)
	}
}

func TestConcurrentCallsDontInterleave(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte(strings.Repeat("line\n", 50_000)), 0o644); err != nil {
		t.Fatal(err)
	}
	c := start(t, dir, []string{"read"})
	for i := 0; i < 20; i++ {
		c.request(i, "tools/call", map[string]any{"name": "read_file", "arguments": map[string]any{"path": "f.txt"}})
	}
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		m := c.recv() // fails on a broken line
		seen[string(m["id"])] = true
	}
	for i := 0; i < 20; i++ {
		if !seen[fmt.Sprint(i)] {
			t.Errorf("no answer for %d", i)
		}
	}
}

func TestDuplicateRequestIDBothAnswered(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{}, 2)
	n := 0
	var mu sync.Mutex
	c := start(t, t.TempDir(), nil, func(s *Server) {
		s.tools = append(s.tools, &Tool{Name: "gated", call: func(_ context.Context, _ *Server, _ json.RawMessage) Result {
			mu.Lock()
			n++
			first := n == 1
			mu.Unlock()
			entered <- struct{}{}
			if first {
				<-gate
				return textResult("first")
			}
			return textResult("second")
		}})
	})

	c.request(77, "tools/call", map[string]any{"name": "gated"})
	<-entered
	c.request(77, "tools/call", map[string]any{"name": "gated"})
	<-entered
	close(gate)

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		m := c.recv()
		if string(m["id"]) != "77" {
			t.Fatalf("unexpected id: %s", m["id"])
		}
		r := field[callResult](t, m["result"])
		got[r.Content[0].Text] = true
	}
	if !got["first"] || !got["second"] {
		t.Fatalf("lost response on duplicate id: %v", got)
	}
}

func TestMissingMethodIsInvalidRequest(t *testing.T) {
	c := start(t, t.TempDir(), []string{"read"})

	c.sendRaw(`{"jsonrpc":"2.0","id":9}`)
	m := c.recv()
	if e := field[rpcError](t, m["error"]); e.Code != codeInvalidRequest || string(m["id"]) != "9" {
		t.Errorf("missing method with id: %v", m)
	}

	c.sendRaw(`{"jsonrpc":"2.0"}`)
	m = c.recv()
	if e := field[rpcError](t, m["error"]); e.Code != codeInvalidRequest || string(m["id"]) != "null" {
		t.Errorf("missing method without id: %v", m)
	}

	// A JSON-RPC response from the client (has result or error) is ignored.
	c.sendRaw(`{"jsonrpc":"2.0","id":99,"result":{}}`)
	c.request(10, "ping", nil)
	if m := c.recv(); string(m["id"]) != "10" {
		t.Errorf("client response was answered: %v", m)
	}
}
