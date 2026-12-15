package mcpadd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestScriptPath(t *testing.T) {
	cases := []struct {
		name  string
		entry string
		want  string
		ours  bool
	}{
		{"mcp add", `{"command":"/usr/bin/python3","args":["/r/.mcp/server.py"]}`, "/r/.mcp/server.py", true},
		{"mcp add wsl", `{"command":"wsl.exe","args":["-d","Ubuntu","-e","/usr/bin/python3","/r/.mcp/server.py"]}`, "/r/.mcp/server.py", true},
		{"apm add wsl", `{"command":"wsl.exe","args":["-d","Ubuntu","-e","bash","-lc","/usr/bin/python3 \"/r/my repo/.mcp/server.py\""]}`, "/r/my repo/.mcp/server.py", true},
		{"windows", `{"command":"python","args":["C:\\r\\.mcp\\server.py"]}`, `C:\r\.mcp\server.py`, true},
		{"npx", `{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]}`, "", false},
		{"other script", `{"command":"python","args":["/r/server.py"]}`, "", false},
		{"no args", `{"command":"node"}`, "", false},
	}
	for _, c := range cases {
		var e any
		if err := json.Unmarshal([]byte(c.entry), &e); err != nil {
			t.Fatal(err)
		}
		got, ours := ScriptPath(e)
		if got != c.want || ours != c.ours {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", c.name, got, ours, c.want, c.ours)
		}
	}
}

// fixture: a repo with .mcp/, a client config with the repo's entry, a stale
// entry for a deleted repo, and an npx entry that must never be touched.
type fixture struct {
	root, repo, config string
	opts               Options
}

func newFixture(t *testing.T, registerRepo bool) fixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir()) // keep saved settings out of the test
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".mcp", "__pycache__"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".mcp", "server.py"), ServerPy(repo, "repo", Template{}))
	writeFile(t, filepath.Join(repo, ".mcp", "config.json"), "{}")

	servers := map[string]any{
		"gone":   map[string]any{"command": "python", "args": []string{filepath.Join(root, "deleted", ".mcp", "server.py")}},
		"github": map[string]any{"command": "npx", "args": []string{"-y", "server-github"}},
	}
	if registerRepo {
		servers["repo"] = map[string]any{"command": "python", "args": []string{filepath.Join(repo, ".mcp", "server.py")}}
	}
	data, _ := json.Marshal(map[string]any{"mcpServers": servers, "theme": "dark"})
	config := filepath.Join(root, "claude.json")
	writeFile(t, config, string(data))
	return fixture{root, repo, config, Options{Dir: repo, ConfigPath: config}}
}

func (f fixture) servers(t *testing.T) map[string]any {
	t.Helper()
	cfg := readJSON(t, f.config)
	if cfg["theme"] != "dark" {
		t.Error("other config keys were lost")
	}
	return cfg["mcpServers"].(map[string]any)
}

func TestRemove(t *testing.T) {
	f := newFixture(t, true)
	if err := Remove(f.opts, testUI("y\n")); err != nil {
		t.Fatal(err)
	}
	s := f.servers(t)
	if s["repo"] != nil {
		t.Error("repo entry not removed")
	}
	if s["gone"] == nil || s["github"] == nil {
		t.Error("remove touched other entries")
	}
	if dirExists(filepath.Join(f.repo, ".mcp")) {
		t.Error(".mcp/ not removed")
	}
}

func TestRemoveDeclined(t *testing.T) {
	f := newFixture(t, true)
	before, _ := os.ReadFile(f.config)
	if err := Remove(f.opts, testUI("")); err != ErrAborted {
		t.Fatalf("want ErrAborted, got %v", err)
	}
	if after, _ := os.ReadFile(f.config); string(after) != string(before) {
		t.Error("config changed")
	}
	if !fileExists(filepath.Join(f.repo, ".mcp", "server.py")) {
		t.Error(".mcp/server.py deleted")
	}
}

func TestRemoveKeepsOtherFilesInMcpDir(t *testing.T) {
	f := newFixture(t, true)
	notes := filepath.Join(f.repo, ".mcp", "notes.txt")
	writeFile(t, notes, "mine")
	if err := Remove(f.opts, testUI("y\n")); err != nil {
		t.Fatal(err)
	}
	if !fileExists(notes) {
		t.Error("user file in .mcp/ was deleted")
	}
	if fileExists(filepath.Join(f.repo, ".mcp", "server.py")) {
		t.Error("server.py not removed")
	}
}

func TestStatusCleanup(t *testing.T) {
	f := newFixture(t, false) // repo/.mcp exists but is not registered
	var out strings.Builder
	u := NewUI(strings.NewReader("y\n"), &out, false)
	if err := Status(f.opts, u); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gone", "script missing", "✗ repo", "not registered in Claude Desktop", "Cleaned up"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "github") {
		t.Error("status listed an npx server")
	}
	s := f.servers(t)
	if s["gone"] != nil {
		t.Error("stale entry not removed")
	}
	if s["github"] == nil {
		t.Error("npx entry removed")
	}
	if dirExists(filepath.Join(f.repo, ".mcp")) {
		t.Error("orphan .mcp/ not removed")
	}
}

func TestStatusDeclinedChangesNothing(t *testing.T) {
	f := newFixture(t, false)
	before, _ := os.ReadFile(f.config)
	if err := Status(f.opts, testUI("n\n")); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(f.config); string(after) != string(before) {
		t.Error("config changed")
	}
	if !fileExists(filepath.Join(f.repo, ".mcp", "server.py")) {
		t.Error(".mcp/ deleted")
	}
}

func TestParseAndGroupTools(t *testing.T) {
	custom := ServerPy("/r", "r", Template{}) + `

@mcp.tool()
def deploy(env: str) -> str:
    return env


@mcp.tool
async def ping() -> str:
    return "pong"


def _helper(x):  # not a tool
    return x
`
	cases := []struct {
		name    string
		src     string
		mode    string
		summary string
		groups  string
	}{
		{"read-only", ServerPy("/r", "r", Template{}), "read", "read-only",
			"read: read_file list_directory search_content"},
		{"write", ServerPy("/r", "r", Template{Write: true}), "read/write +", "read + write + git",
			"read: read_file list_directory search_content | write: write_file edit_file | git: git_status git_diff git_log git_commit"},
		{"write+go", ServerPy("/r", "r", Template{Write: true, Go: true}), "read/write +", "read + write + git + go",
			"read: read_file list_directory search_content | write: write_file edit_file | git: git_status git_diff git_log git_commit | go: go_build go_test"},
		{"custom tools", custom, "read +", "read + other",
			"read: read_file list_directory search_content | other: deploy ping"},
		{"no tools", "print('hi')", "none", "", ""},
	}
	for _, c := range cases {
		groups := GroupTools(ParseTools(c.src))
		var parts []string
		for _, g := range groups {
			parts = append(parts, g.Name+": "+strings.Join(g.Tools, " "))
		}
		if got := strings.Join(parts, " | "); got != c.groups {
			t.Errorf("%s: groups = %q, want %q", c.name, got, c.groups)
		}
		if got := ServerMode(groups); got != c.mode {
			t.Errorf("%s: mode = %q, want %q", c.name, got, c.mode)
		}
		if got := ToolSummary(groups); got != c.summary {
			t.Errorf("%s: summary = %q, want %q", c.name, got, c.summary)
		}
	}
	if got := ServerMode([]ToolGroup{{"write", []string{"write_file"}}}); got != "write" {
		t.Errorf("write without read: got %q", got)
	}
}

// modeFixture: the read-only repo from newFixture plus a registered repo "rw"
// with write tools, and no stale entries.
func modeFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, true)
	rw := filepath.Join(f.root, "rw")
	if err := os.MkdirAll(filepath.Join(rw, ".mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(rw, ".mcp", "server.py"), ServerPy(rw, "rw", Template{Write: true}))
	cfg := readJSON(t, f.config)
	s := cfg["mcpServers"].(map[string]any)
	delete(s, "gone")
	s["rw"] = map[string]any{"command": "python", "args": []string{filepath.Join(rw, ".mcp", "server.py")}}
	if err := writeJSONAtomic(f.config, cfg); err != nil {
		t.Fatal(err)
	}
	return f
}

func statusOutput(t *testing.T, opts Options) string {
	t.Helper()
	var out strings.Builder
	if err := Status(opts, NewUI(strings.NewReader(""), &out, false)); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestStatusShowsMode(t *testing.T) {
	f := modeFixture(t)
	out := statusOutput(t, f.opts)
	for _, re := range []string{
		`Server\s+Tools\s+Script`,
		`✓ repo\s+read\s+\S*server\.py`,
		`✓ rw\s+read/write \+\s+\S*server\.py`,
		`\+ = more tools \(git\)\. Run mcp status -v`,
	} {
		if !regexp.MustCompile(re).MatchString(out) {
			t.Errorf("output does not match %q:\n%s", re, out)
		}
	}
	if strings.Contains(out, "git_commit") || strings.Contains(out, "─") {
		t.Errorf("tool names or separator shown without -v:\n%s", out)
	}
}

func TestStatusVerbose(t *testing.T) {
	f := modeFixture(t)
	f.opts.Verbose = true
	out := statusOutput(t, f.opts)
	for _, want := range []string{
		"read   read_file, list_directory, search_content",
		"write  write_file, edit_file",
		"git    git_status, git_diff, git_log, git_commit",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "+ = more tools") {
		t.Errorf("legend shown with -v:\n%s", out)
	}
	if n := strings.Count(out, "\n  ─"); n != 1 {
		t.Errorf("want 1 separator between 2 servers, got %d:\n%s", n, out)
	}
}

func TestWrapList(t *testing.T) {
	got := wrapList([]string{"aaa", "bbb", "ccc", "dddddddddd", "e"}, 10)
	want := []string{"aaa, bbb,", "ccc,", "dddddddddd,", "e"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStatusVerboseWrapsLongToolLists(t *testing.T) {
	f := modeFixture(t)
	f.opts.Verbose = true
	// give rw 20 extra git-like tools
	var extra strings.Builder
	var names []string
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("git_extra_tool_%02d", i)
		names = append(names, name)
		extra.WriteString("\n\n@mcp.tool()\ndef " + name + "() -> str:\n    return ''\n")
	}
	rwPy := filepath.Join(f.root, "rw", ".mcp", "server.py")
	writeFile(t, rwPy, ServerPy(filepath.Join(f.root, "rw"), "rw", Template{Write: true})+extra.String())

	out := statusOutput(t, f.opts)
	sepW := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "  ─") {
			sepW = utf8.RuneCountInString(line)
		}
	}
	if sepW == 0 {
		t.Fatalf("no separator:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "      ") && utf8.RuneCountInString(line) > sepW {
			t.Errorf("tool line wider than separator (%d):\n%q", sepW, line)
		}
	}
	for _, n := range names {
		if !strings.Contains(out, n) {
			t.Errorf("tool %s missing:\n%s", n, out)
		}
	}
}

func TestStatusInSync(t *testing.T) {
	f := newFixture(t, true)
	// drop the stale entry so everything is in sync
	cfg := readJSON(t, f.config)
	delete(cfg["mcpServers"].(map[string]any), "gone")
	if err := writeJSONAtomic(f.config, cfg); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := Status(f.opts, NewUI(strings.NewReader(""), &out, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "All in sync") || strings.Contains(out.String(), "Cleanup?") {
		t.Errorf("unexpected output:\n%s", out.String())
	}
}
