// Package mcpserver is the MCP server that `mcp serve` runs for a project
// folder: JSON-RPC 2.0 over stdio, with the read, write, git and go tools
// that the old generated .mcp/server.py had. It uses only the standard
// library.
package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// LatestProtocolVersion is the newest MCP revision this server implements.
const LatestProtocolVersion = "2025-11-25"

// protocolVersions are the revisions with the initialize handshake that this
// server speaks. Tool calls look the same in all of them.
var protocolVersions = map[string]bool{
	"2025-11-25": true,
	"2025-06-18": true,
	"2025-03-26": true,
	"2024-11-05": true,
}

// maxLine is the largest message accepted, so a stream without newlines
// can't use up all memory.
const maxLine = 64 << 20

// Default resource bounds on a Server; fields on Server so tests can lower them.
const (
	defaultMaxFileBytes   = 16 << 20 // largest file read_file, edit_file or search_content loads
	defaultMaxRunBytes    = 1 << 20  // max stdout or stderr buffered per external command
	maxConcurrentRuns     = 4        // max external commands running at once
	defaultMaxReadLines   = 500
	defaultMaxListEntries = 200
	defaultMaxSearchHits  = 100
	maxSearchLineRunes    = 250
)

// JSON-RPC error codes.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
)

type activeCall struct {
	cancel    context.CancelFunc
	cancelled bool
}

// Server serves one project folder.
type Server struct {
	name, version  string
	base           string // the folder, as given (absolute)
	realBase       string // the folder with symlinks resolved
	root           *os.Root
	tools          []*Tool
	log            io.Writer
	maxLine        int
	maxFileBytes   int64
	maxRunBytes    int
	maxReadLines   int
	maxListEntries int
	maxSearchHits  int

	fsMu   sync.RWMutex  // serializes file writes against reads and git_commit
	gitMu  sync.Mutex    // serializes git commands so .git/index.lock never races
	runSem chan struct{} // bounds concurrent external commands

	outMu sync.Mutex
	out   io.Writer

	callsMu sync.Mutex
	calls   map[string][]*activeCall // running tools/call by request id
}

// New opens dir and makes a server with the tools in groups ("read",
// "git_read", "write", "git", "go", "python", "js"). name and version are shown to
// the app. log gets diagnostics (the apps put a server's stderr in their MCP
// logs).
func New(dir, name, version string, groups []string, log io.Writer) (*Server, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	tools, err := toolsFor(groups)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	return &Server{
		name: name, version: version,
		base: abs, realBase: real, root: root,
		tools: tools, log: log,
		maxLine:        maxLine,
		maxFileBytes:   defaultMaxFileBytes,
		maxRunBytes:    defaultMaxRunBytes,
		maxReadLines:   defaultMaxReadLines,
		maxListEntries: defaultMaxListEntries,
		maxSearchHits:  defaultMaxSearchHits,
		runSem:         make(chan struct{}, maxConcurrentRuns),
		calls:          map[string][]*activeCall{},
	}, nil
}

// Close releases the folder.
func (s *Server) Close() error { return s.root.Close() }

// ToolNames lists the tools this server offers, in order.
func (s *Server) ToolNames() []string {
	names := make([]string, len(s.tools))
	for i, t := range s.tools {
		names[i] = t.Name
	}
	return names
}

func (s *Server) logf(format string, a ...any) {
	if s.log != nil {
		fmt.Fprintf(s.log, "mcp serve: "+format+"\n", a...)
	}
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

var nullID = json.RawMessage("null")

// Serve reads requests from in and writes responses to out until in ends or
// ctx is cancelled. Tool calls run concurrently; when in ends they are
// cancelled and waited for.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	s.out = out
	var wg sync.WaitGroup
	finish := func() {
		cancel()
		wg.Wait()
	}

	lines := make(chan []byte)
	errc := make(chan error, 1)
	go func() {
		r := bufio.NewReaderSize(in, 64<<10)
		for {
			line, err := readLine(r, s.maxLine)
			if errors.Is(err, errTooLong) {
				s.sendError(nullID, codeParseError, "message too long")
				continue
			}
			if len(line) > 0 {
				select {
				case lines <- line:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				errc <- err
				return
			}
		}
	}()

	for {
		select {
		case line := <-lines:
			s.handle(ctx, line, &wg)
		case err := <-errc:
			finish()
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case <-ctx.Done():
			finish()
			return ctx.Err()
		}
	}
}

var errTooLong = errors.New("message too long")

// readLine reads one line without its newline and surrounding space. A line
// longer than max is skipped and gives errTooLong.
func readLine(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if len(buf)+len(chunk) > max {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = r.ReadSlice('\n')
			}
			if err != nil {
				return nil, err
			}
			return nil, errTooLong
		}
		buf = append(buf, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimSpace(buf), err
	}
}

func (s *Server) handle(ctx context.Context, line []byte, wg *sync.WaitGroup) {
	if line[0] == '[' {
		s.sendError(nullID, codeInvalidRequest, "batches are not supported")
		return
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		s.sendError(nullID, codeParseError, "parse error: "+err.Error())
		return
	}
	if req.Method == "" {
		if len(req.Result) > 0 || len(req.Error) > 0 {
			return // a response from the client: never answered
		}
		id := nullID
		if len(req.ID) > 0 {
			id = req.ID
		}
		s.sendError(id, codeInvalidRequest, "invalid request: missing method")
		return
	}
	if len(req.ID) == 0 { // notification: never answered
		if req.Method == "notifications/cancelled" {
			s.cancelCall(req.Params)
		}
		return
	}

	switch req.Method {
	case "initialize":
		s.sendResult(req.ID, s.initialize(req.Params))
	case "ping":
		s.sendResult(req.ID, struct{}{})
	case "tools/list":
		s.sendResult(req.ID, s.listTools())
	case "tools/call":
		s.callTool(ctx, req, wg)
	default:
		s.sendError(req.ID, codeMethodNotFound, "method not found: "+req.Method)
	}
}

func (s *Server) initialize(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(params, &p)
	v := LatestProtocolVersion
	if protocolVersions[p.ProtocolVersion] {
		v = p.ProtocolVersion
	}
	s.logf("initialize from %q %q, protocol %q, answering %q (%d tools)",
		p.ClientInfo.Name, p.ClientInfo.Version, p.ProtocolVersion, v, len(s.tools))
	return map[string]any{
		"protocolVersion": v,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": s.name, "version": s.version},
	}
}

func (s *Server) listTools() any {
	tools := make([]map[string]any, 0, len(s.tools))
	for _, t := range s.tools {
		tools = append(tools, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.schema(),
		})
	}
	return map[string]any{"tools": tools}
}

func (s *Server) callTool(ctx context.Context, req request, wg *sync.WaitGroup) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		s.sendError(req.ID, codeInvalidParams, "invalid params: "+err.Error())
		return
	}
	var tool *Tool
	for _, t := range s.tools {
		if t.Name == p.Name {
			tool = t
		}
	}
	if tool == nil {
		s.sendError(req.ID, codeInvalidParams, "unknown tool: "+p.Name)
		return
	}

	key := idKey(req.ID)
	cctx, ccancel := context.WithCancel(ctx)
	ac := &activeCall{cancel: ccancel}
	s.callsMu.Lock()
	s.calls[key] = append(s.calls[key], ac)
	s.callsMu.Unlock()

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer ccancel()
		res := s.safeCall(cctx, tool, p.Arguments)

		s.callsMu.Lock()
		list := s.calls[key]
		for i, c := range list {
			if c == ac {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(s.calls, key)
		} else {
			s.calls[key] = list
		}
		cancelled := ac.cancelled
		s.callsMu.Unlock()
		if cancelled {
			return // the client cancelled it: no response
		}
		s.sendResult(req.ID, map[string]any{
			"content": []map[string]any{{"type": "text", "text": res.Text}},
			"isError": res.IsError,
		})
	}()
}

func (s *Server) safeCall(ctx context.Context, t *Tool, args json.RawMessage) (res Result) {
	defer func() {
		if r := recover(); r != nil {
			s.logf("panic in %s: %v", t.Name, r)
			res = errorf("Error: internal error in %s: %v", t.Name, r)
		}
	}()
	return t.call(ctx, s, args)
}

// cancelCall handles notifications/cancelled.
func (s *Server) cancelCall(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	key := idKey(p.RequestID)
	s.callsMu.Lock()
	list := s.calls[key]
	delete(s.calls, key)
	for _, ac := range list {
		ac.cancelled = true
	}
	s.callsMu.Unlock()
	for _, ac := range list {
		ac.cancel()
	}
}

// idKey makes a map key of a request id, which may be a number or a string.
func idKey(id json.RawMessage) string { return string(bytes.TrimSpace(id)) }

func (s *Server) sendResult(id json.RawMessage, result any) {
	raw, err := marshal(result)
	if err != nil {
		s.sendError(id, codeInvalidParams, "could not encode result: "+err.Error())
		return
	}
	s.send(response{JSONRPC: "2.0", ID: id, Result: raw})
}

func (s *Server) sendError(id json.RawMessage, code int, msg string) {
	s.send(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (s *Server) send(r response) {
	raw, err := marshal(r)
	if err != nil {
		s.logf("could not encode response: %v", err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if _, err := s.out.Write(append(raw, '\n')); err != nil {
		s.logf("write: %v", err)
	}
}

// marshal is json.Marshal without HTML escaping, so <, > and & stay as they
// are in file contents.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
