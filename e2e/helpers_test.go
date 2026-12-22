//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// bins are the programs under test: this version, and older ones by tag.
var bins = map[string]string{}

const basicPath = "/usr/bin:/bin"

func TestMain(m *testing.M) { os.Exit(testMain(m)) }

func testMain(m *testing.M) int {
	fail := func(a ...any) int { fmt.Fprintln(os.Stderr, a...); return 1 }
	version, _ := os.ReadFile("/proc/version")
	if runtime.GOOS != "linux" || strings.Contains(strings.ToLower(string(version)), "microsoft") {
		return fail("e2e tests run on Linux only, and not in WSL")
	}
	tmp, err := os.MkdirTemp("", "mcp-e2e-")
	if err != nil {
		return fail(err)
	}
	defer os.RemoveAll(tmp)
	build := func(name, src string) error {
		bins[name] = filepath.Join(tmp, "mcp-"+name)
		cmd := exec.Command("go", "build", "-o", bins[name], "./cmd/mcp")
		cmd.Dir = src
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("building %s: %v\n%s", name, err, out)
		}
		return nil
	}
	if err := build("new", ".."); err != nil {
		return fail(err)
	}
	for _, tag := range []string{"v0.2.0", "v0.4.0"} {
		src := filepath.Join(tmp, "src-"+tag)
		if err := os.Mkdir(src, 0o755); err != nil {
			return fail(err)
		}
		cmd := exec.Command("sh", "-c", `git archive "$0" | tar x -C "$1"`, tag, src)
		cmd.Dir = ".."
		if out, err := cmd.CombinedOutput(); err != nil {
			return fail("reading", tag, "(git fetch --tags?):", err, string(out))
		}
		if err := build(tag, src); err != nil {
			return fail(err)
		}
	}
	return m.Run()
}

// machine is a home folder with apps in it, and the PATH that things run with.
type machine struct {
	t                  *testing.T
	home, path         string
	claude, ag, opencd string // the apps' config files
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	h, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, home: h, path: os.Getenv("PATH"),
		claude: filepath.Join(h, ".config", "Claude", "claude_desktop_config.json"),
		ag:     filepath.Join(h, ".gemini", "config", "mcp_config.json"),
		opencd: filepath.Join(h, ".config", "opencode", "opencode.jsonc"),
	}
	return m
}

func (m *machine) env() []string {
	return []string{"HOME=" + m.home, "PATH=" + m.path, "NO_COLOR=1", "GOCACHE=" + goCache, "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com"}
}

var goCache = func() string {
	out, _ := exec.Command("go", "env", "GOCACHE").Output()
	return strings.TrimSpace(string(out))
}()

func (m *machine) write(path, text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) read(path string) string {
	m.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		m.t.Fatal(err)
	}
	return string(data)
}

// json reads a file that must be plain JSON, and returns the value at keys.
func (m *machine) json(path string, keys ...string) any {
	m.t.Helper()
	var v any
	if err := json.Unmarshal([]byte(m.read(path)), &v); err != nil {
		m.t.Fatalf("%s is not plain JSON: %v", path, err)
	}
	for _, k := range keys {
		o, _ := v.(map[string]any)
		v = o[k]
	}
	return v
}

// project makes ~/projects/name with files in it, as a git repo with one commit.
func (m *machine) project(name string, files map[string]string) string {
	m.t.Helper()
	dir := filepath.Join(m.home, "projects", name)
	m.write(filepath.Join(dir, "README.md"), "# "+name+"\n")
	for f, text := range files {
		m.write(filepath.Join(dir, f), text)
	}
	m.git(dir, "init", "-q", "-b", "main")
	m.git(dir, "add", ".")
	m.git(dir, "commit", "-q", "-m", "first")
	return dir
}

func (m *machine) git(dir string, args ...string) string {
	m.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, m.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		m.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// mcp runs a version of mcp with input on stdin. It must succeed.
func (m *machine) mcp(version, dir, input string, args ...string) string {
	m.t.Helper()
	out, code := m.tryMCP(version, dir, input, args...)
	if code != 0 {
		m.t.Fatalf("mcp %v: exit code %d\n%s", args, code, out)
	}
	return out
}

func (m *machine) tryMCP(version, dir, input string, args ...string) (string, int) {
	m.t.Helper()
	cmd := exec.Command(bins[version], args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, m.env(), strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		m.t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

// session is a running server, started from the entry in an app's config.
type session struct {
	m      *machine
	in     io.WriteCloser
	lines  chan string
	stderr bytes.Buffer
	cmd    *exec.Cmd
	id     int
}

// start runs a server the way an app does: the command in its config, in
// another folder than the project, and without a shell.
func (m *machine) start(command ...string) *session {
	m.t.Helper()
	s := &session{m: m, lines: make(chan string, 100), cmd: exec.Command(command[0], command[1:]...)}
	s.cmd.Dir, s.cmd.Env, s.cmd.Stderr = "/", append(m.env(), "MCP_ADD=1"), &s.stderr
	var err error
	if s.in, err = s.cmd.StdinPipe(); err != nil {
		m.t.Fatal(err)
	}
	out, err := s.cmd.StdoutPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	if err := s.cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			s.lines <- sc.Text()
		}
	}()
	m.t.Cleanup(func() { s.stop() })
	s.request("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	fmt.Fprintln(s.in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return s
}

// serve starts this version's server for dir as Claude Desktop would.
func (m *machine) serve(dir string) *session {
	m.t.Helper()
	servers, _ := m.json(m.claude, "mcpServers").(map[string]any)
	for _, raw := range servers {
		e, _ := raw.(map[string]any)
		args, _ := e["args"].([]any)
		if len(args) == 2 && args[0] == "serve" && args[1] == dir {
			return m.start(e["command"].(string), "serve", dir)
		}
	}
	m.t.Fatalf("no server for %s in %s", dir, m.read(m.claude))
	return nil
}

// request sends one request. Everything on stdout must be JSON-RPC.
func (s *session) request(method string, params any) map[string]any {
	s.m.t.Helper()
	s.id++
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": s.id, "method": method, "params": params})
	fmt.Fprintln(s.in, string(msg))
	select {
	case line, ok := <-s.lines:
		var r map[string]any
		if !ok {
			s.m.t.Fatalf("%s: the server stopped\n%s", method, s.stderr.String())
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil || r["jsonrpc"] != "2.0" || r["id"] != float64(s.id) {
			s.m.t.Fatalf("%s: not the JSON-RPC response on stdout: %s", method, line)
		}
		return r
	case <-time.After(90 * time.Second):
		s.m.t.Fatalf("%s: no answer", method)
	}
	return nil
}

func (s *session) tools() string {
	s.m.t.Helper()
	res, _ := s.request("tools/list", map[string]any{})["result"].(map[string]any)
	list, _ := res["tools"].([]any)
	var names []string
	for _, t := range list {
		names = append(names, t.(map[string]any)["name"].(string))
	}
	return strings.Join(names, " ")
}

type args = map[string]any

func (s *session) call(tool string, a args) (text string, isErr bool) {
	s.m.t.Helper()
	r := s.request("tools/call", map[string]any{"name": tool, "arguments": a})
	res, ok := r["result"].(map[string]any)
	if !ok {
		return fmt.Sprint(r["error"]), true
	}
	isErr, _ = res["isError"].(bool)
	return res["content"].([]any)[0].(map[string]any)["text"].(string), isErr
}

// ok calls a tool that must work and have want in its result.
func (s *session) ok(tool string, a args, want string) {
	s.m.t.Helper()
	if text, isErr := s.call(tool, a); isErr || strings.HasPrefix(text, "exit code") || !strings.Contains(text, want) {
		s.m.t.Errorf("%s %v: error %v, want %q in:\n%s", tool, a, isErr, want, text)
	}
}

// stop ends the session as an app does, by closing stdin. The server must
// exit by itself, without having written anything else to stdout.
func (s *session) stop() {
	if s.cmd.ProcessState != nil {
		return
	}
	s.in.Close()
	kill := time.AfterFunc(20*time.Second, func() { s.m.t.Error("the server didn't stop"); _ = s.cmd.Process.Kill() })
	defer kill.Stop()
	for line := range s.lines {
		s.m.t.Errorf("unexpected on stdout: %s", line)
	}
	if err := s.cmd.Wait(); err != nil {
		s.m.t.Errorf("the server ended with %v\n%s", err, s.stderr.String())
	}
}

// snapshot is every file under dir with its content.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		out = append(out, p+"\n"+string(data))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func contains(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s: missing %q in:\n%s", what, w, text)
		}
	}
}

func equal(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n got %s\nwant %s", what, got, want)
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return err == nil }
