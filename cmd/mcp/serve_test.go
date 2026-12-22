package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

// legacyGroupTools are the tools a server.py from mcp 0.2 had in group.
func legacyGroupTools(group string) []string {
	if group == "write" {
		return []string{"write_file", "edit_file"}
	}
	return mcpserver.GroupTools(group)
}

// legacyPy is a .mcp/server.py like older versions of mcp add wrote, with
// the tools of groups (only the parts mcp reads from it).
func legacyPy(groups ...string) string {
	var b strings.Builder
	b.WriteString("from mcp.server.fastmcp import FastMCP\n\nmcp = FastMCP(\"x\")\n")
	for _, g := range groups {
		for _, tool := range legacyGroupTools(g) {
			fmt.Fprintf(&b, "\n\n@mcp.tool()\ndef %s() -> str:\n    return ''\n", tool)
		}
	}
	b.WriteString("\n\nif __name__ == \"__main__\":\n    mcp.run()\n")
	return b.String()
}

// serveSession starts `mcp serve dir`, sends the requests (one JSON object
// per line), closes stdin and returns the responses by id and what went to
// stderr.
func serveSession(t *testing.T, dir string, requests ...string) (map[string]json.RawMessage, string, int) {
	t.Helper()
	in := strings.NewReader(strings.Join(requests, "\n") + "\n")
	var out, errOut bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- runServe(context.Background(), []string{dir}, in, &out, &errOut) }()
	var code int
	select {
	case code = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("mcp serve did not stop at end of input")
	}
	results := map[string]json.RawMessage{}
	sc := bufio.NewScanner(&out)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("stdout must be JSON-RPC only, got %q", sc.Text())
		}
		if m["error"] != nil {
			results[string(m["id"])] = m["error"]
		} else {
			results[string(m["id"])] = m["result"]
		}
	}
	return results, errOut.String(), code
}

const (
	reqInit = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
	reqList = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
)

func toolNames(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var res struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatalf("tools/list: %v: %s", err, raw)
	}
	names := []string{}
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestServeWithGroupsInConfig(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".mcp", "config.json"), `{"version": 2, "name": "proj", "groups": ["read"]}`)
	writeFile(t, filepath.Join(dir, "hello.txt"), "hi from the folder")

	res, stderr, code := serveSession(t, dir, reqInit, reqList,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_file","arguments":{"path":"hello.txt"}}}`)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct{ Name, Version string }
	}
	if err := json.Unmarshal(res["1"], &init); err != nil || init.ServerInfo.Name != "proj" || init.ProtocolVersion != "2025-06-18" {
		t.Errorf("initialize: %s", res["1"])
	}
	if got := strings.Join(toolNames(t, res["2"]), ","); got != "read_file,list_directory,search_content" {
		t.Errorf("tools: %s", got)
	}
	if !strings.Contains(string(res["3"]), "hi from the folder") {
		t.Errorf("read_file: %s", res["3"])
	}
	if !strings.Contains(stderr, `initialize from "test"`) {
		t.Errorf("stderr should log the client: %q", stderr)
	}
}

func TestServeOldPythonServer(t *testing.T) {
	dir := t.TempDir()
	py := legacyPy("read", "write", "git")
	writeFile(t, filepath.Join(dir, ".mcp", "server.py"), py)
	writeFile(t, filepath.Join(dir, ".mcp", "config.json"),
		`{"version": "1.0", "servers": {"old": {"command": "python3", "args": ["x/.mcp/server.py"]}}}`)

	res, stderr, code := serveSession(t, dir, reqInit, reqList)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	want := "read_file,list_directory,search_content,write_file,edit_file,move_file,delete_file,git_status,git_diff,git_log,git_commit,git_branch"
	if got := strings.Join(toolNames(t, res["2"]), ","); got != want {
		t.Errorf("tools from server.py: %s", got)
	}
	if !strings.Contains(string(res["1"]), `"name":"old"`) {
		t.Errorf("name from v1 config: %s", res["1"])
	}
}

func TestServeLeavesOutIncompleteAndCustomTools(t *testing.T) {
	dir := t.TempDir()
	py := legacyPy("read", "write")
	py = strings.Replace(py, "def edit_file(", "def _no_edit(", 1) // write group no longer complete
	py += "\n@mcp.tool()\ndef my_tool() -> str:\n    return 'x'\n"
	writeFile(t, filepath.Join(dir, ".mcp", "server.py"), py)

	res, stderr, code := serveSession(t, dir, reqList)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got := strings.Join(toolNames(t, res["2"]), ","); got != "read_file,list_directory,search_content" {
		t.Errorf("tools: %s", got)
	}
	if !strings.Contains(stderr, "write_file, _no_edit, my_tool") {
		t.Errorf("stderr should name what was left out: %q", stderr)
	}
}

func TestServeErrors(t *testing.T) {
	empty := t.TempDir()
	for _, tc := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{empty}, 1, "Run mcp add there first"},
		{[]string{filepath.Join(empty, "missing")}, 1, "not a directory"},
		{[]string{"a", "b"}, 2, "too many arguments"},
		{[]string{"--help"}, 2, "usage: mcp serve"},
	} {
		var out, errOut bytes.Buffer
		code := runServe(context.Background(), tc.args, strings.NewReader(""), &out, &errOut)
		if code != tc.code || !strings.Contains(errOut.String(), tc.msg) {
			t.Errorf("%v: exit %d, stderr %q", tc.args, code, errOut.String())
		}
		if out.Len() != 0 {
			t.Errorf("%v: wrote to stdout: %q", tc.args, out.String())
		}
	}

	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, ".mcp", "config.json"), `{"groups": ["read", "shell"]}`)
	var errOut bytes.Buffer
	if code := runServe(context.Background(), []string{bad}, strings.NewReader(""), io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), `unknown tool group "shell"`) {
		t.Errorf("unknown group: %d %q", code, errOut.String())
	}
}

func TestServeRefusesHomeFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(home, ".mcp", "config.json"), `{"groups": ["read"]}`)
	var errOut bytes.Buffer
	if code := runServe(context.Background(), []string{home}, strings.NewReader(""), io.Discard, &errOut); code != 1 || !strings.Contains(errOut.String(), "home folder") {
		t.Errorf("home: %d %q", code, errOut.String())
	}
}
