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

// fixture: a repo set up with the built-in server, a client config with the
// repo's entry, a stale entry for a deleted folder, and an npx entry that
// must never be touched.
type fixture struct {
	root, repo, config, exe string
	opts                    Options
}

func newFixture(t *testing.T, registerRepo bool) fixture {
	t.Helper()
	setWSL(t, "")
	t.Setenv("HOME", t.TempDir()) // keep saved settings out of the test
	exe := fakeExe(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mkdir(t, filepath.Join(repo, ".mcp"))
	writeFile(t, filepath.Join(repo, ".mcp", "config.json"), `{"version":2,"name":"repo","groups":["read"]}`)

	servers := map[string]any{
		"gone":   serve(exe, filepath.Join(root, "deleted")),
		"github": map[string]any{"command": "npx", "args": []string{"-y", "server-github"}},
	}
	if registerRepo {
		servers["repo"] = serve(exe, repo)
	}
	data, _ := json.Marshal(map[string]any{"mcpServers": servers, "theme": "dark"})
	config := filepath.Join(root, "claude.json")
	writeFile(t, config, string(data))
	return fixture{root, repo, config, exe, Options{Dir: repo, ConfigPath: config}}
}

func (f fixture) servers(t *testing.T) map[string]any {
	t.Helper()
	cfg := readJSON(t, f.config)
	if cfg["theme"] != "dark" {
		t.Error("other config keys were lost")
	}
	return cfg["mcpServers"].(map[string]any)
}

func (f fixture) setServer(t *testing.T, name string, entry any) {
	t.Helper()
	cfg := readJSON(t, f.config)
	s := cfg["mcpServers"].(map[string]any)
	if entry == nil {
		delete(s, name)
	} else {
		s[name] = entry
	}
	if err := writeJSONAtomic(f.config, cfg); err != nil {
		t.Fatal(err)
	}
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

func TestRemovePythonServer(t *testing.T) {
	f := newFixture(t, false)
	os.Remove(filepath.Join(f.repo, ".mcp", "config.json"))
	mkdir(t, filepath.Join(f.repo, ".mcp", "__pycache__"))
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy([]string{"read"}))
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py.old"), "x")
	f.setServer(t, "repo", legacy(f.repo))
	if err := Remove(f.opts, testUI("y\n")); err != nil {
		t.Fatal(err)
	}
	if f.servers(t)["repo"] != nil || dirExists(filepath.Join(f.repo, ".mcp")) {
		t.Error("python server not removed")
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
	if !fileExists(filepath.Join(f.repo, ".mcp", "config.json")) {
		t.Error(".mcp/config.json deleted")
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
	if fileExists(filepath.Join(f.repo, ".mcp", "config.json")) {
		t.Error("config.json not removed")
	}
}

func TestStatusCleanup(t *testing.T) {
	f := newFixture(t, false) // repo/.mcp exists but is not registered
	var out strings.Builder
	u := NewUI(strings.NewReader("y\n"), &out, false)
	if err := Status(f.opts, u); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gone", "folder missing", "✗ repo", "not registered in Claude Desktop", "Cleaned up"} {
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
	if !fileExists(filepath.Join(f.repo, ".mcp", "config.json")) {
		t.Error(".mcp/ deleted")
	}
}

func TestStatusMissingConfigIsStale(t *testing.T) {
	f := newFixture(t, true)
	f.setServer(t, "gone", nil)
	os.Remove(filepath.Join(f.repo, ".mcp", "config.json"))
	out := statusOutput(t, f.opts)
	if !strings.Contains(out, "not set up (no .mcp/config.json)") || !strings.Contains(out, "- repo from Claude Desktop") {
		t.Errorf("output:\n%s", out)
	}
}

func TestStatusFixesMovedBinary(t *testing.T) {
	f := newFixture(t, true)
	f.setServer(t, "gone", nil)
	moved := serve(filepath.Join(f.root, "old-bin", "mcp"), f.repo)
	moved["disabled"] = true
	f.setServer(t, "repo", moved)

	var out strings.Builder
	if err := Status(f.opts, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "mcp not found at") || !strings.Contains(out.String(), "Fixed") {
		t.Errorf("output:\n%s", out.String())
	}
	got := f.servers(t)["repo"].(map[string]any)
	if got["command"] != f.exe || got["disabled"] != true {
		t.Errorf("entry after fix: %v", got)
	}
}

func TestStatusUpgradesPythonServers(t *testing.T) {
	f := newFixture(t, false)
	f.setServer(t, "gone", nil)
	os.Remove(filepath.Join(f.repo, ".mcp", "config.json"))
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy([]string{"read", "write", "git"}))
	f.setServer(t, "repo", legacy(f.repo))

	// A Python server with tools of its own is shown, but not upgraded.
	own := filepath.Join(f.root, "own")
	mkdir(t, filepath.Join(own, ".mcp"))
	writeFile(t, filepath.Join(own, ".mcp", "server.py"), legacyPy([]string{"read"}, "deploy"))
	f.setServer(t, "own", legacy(own))

	var out strings.Builder
	if err := Status(f.opts, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"Python (old)", "Python, has tools of its own", "Switch them to the built-in server?", "Switched"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if e := entryOf(t, f.config, "repo"); e.Kind != kindServe {
		t.Errorf("repo not switched: %+v", e)
	}
	if g := localGroups(t, f.repo); strings.Join(g, ",") != "read,write,git" {
		t.Errorf("groups %v", g)
	}
	if e := entryOf(t, f.config, "own"); e.Kind != kindLegacy {
		t.Errorf("server with own tools was switched: %+v", e)
	}
}

func TestStatusUpgradeIgnoresUnverifiedConfig(t *testing.T) {
	f := newFixture(t, false)
	f.setServer(t, "gone", nil)
	// An attacker-planted config.json next to server.py asks for more groups
	// than the inspected server.py has.
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy([]string{"read"}))
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
		`{"version":2,"name":"repo","groups":["read","write","git","go"]}`)
	f.setServer(t, "repo", legacy(f.repo))

	var out strings.Builder
	if err := Status(f.opts, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if e := entryOf(t, f.config, "repo"); e.Kind != kindServe {
		t.Errorf("repo not switched: %+v", e)
	}
	if g := localGroups(t, f.repo); strings.Join(g, ",") != "read" {
		t.Errorf("groups %v, want only the inspected server.py groups", g)
	}
}

func TestStatusLeavesOtherSystemsAlone(t *testing.T) {
	f := newFixture(t, true)
	f.setServer(t, "gone", nil)
	// From Linux or Windows: an entry that runs in WSL, for a folder that
	// doesn't exist here. It must not be called stale.
	f.setServer(t, "wsl-repo", map[string]any{
		"command": "wsl.exe", "args": []any{"-d", "Ubuntu", "-e", "/home/me/.local/bin/mcp", "serve", "/home/me/x"},
		"env": map[string]any{"MCP_ADD": "1"},
	})
	f.setServer(t, "wsl-other", map[string]any{
		"command": "wsl.exe", "args": []any{"-d", "Ubuntu", "-e", "/home/me/.local/bin/mcp", "serve", "/home/me/a/much/longer/path"},
		"env": map[string]any{"MCP_ADD": "1"},
	})
	out := statusOutput(t, f.opts)
	if !regexp.MustCompile(`· wsl-repo\s+-\s+/home/me/x\s+\(WSL Ubuntu\)`).MatchString(out) {
		t.Errorf("WSL entry not shown as another system:\n%s", out)
	}
	// The notes line up, and the legend has a blank line above it.
	var cols []int
	for _, line := range strings.Split(out, "\n") {
		if i := strings.Index(line, "(WSL Ubuntu)"); i >= 0 {
			cols = append(cols, utf8.RuneCountInString(line[:i]))
		}
	}
	if len(cols) != 2 || cols[0] != cols[1] {
		t.Errorf("notes not lined up (%v):\n%s", cols, out)
	}
	if !strings.Contains(out, "\n\n  · = runs in another system") {
		t.Errorf("no blank line before the legend:\n%s", out)
	}
	if !strings.Contains(out, "All in sync") || strings.Contains(out, "Cleanup") {
		t.Errorf("WSL entry treated as stale:\n%s", out)
	}
}

func TestParseAndGroupTools(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		mode    string
		summary string
		groups  string
	}{
		{"read-only", legacyPy([]string{"read"}), "read", "read-only",
			"read: read_file list_directory search_content"},
		{"read+git", legacyPy([]string{"read", "git_read"}), "read +", "read-only + git",
			"read: read_file list_directory search_content | git: git_status git_diff git_log"},
		{"read+git write", legacyPy([]string{"read", "git"}), "read +", "read + git",
			"read: read_file list_directory search_content | git: git_status git_diff git_log git_commit git_branch"},
		{"read+write+git_read", legacyPy([]string{"read", "write", "git_read"}), "read/write +", "read + write + git (read-only)",
			"read: read_file list_directory search_content | write: write_file edit_file | git: git_status git_diff git_log"},
		{"write", legacyPy([]string{"read", "write", "git"}), "read/write +", "read + write + git",
			"read: read_file list_directory search_content | write: write_file edit_file | git: git_status git_diff git_log git_commit git_branch"},
		{"write+go", legacyPy([]string{"read", "write", "git", "go"}), "read/write +", "read + write + git + go",
			"read: read_file list_directory search_content | write: write_file edit_file | git: git_status git_diff git_log git_commit git_branch | go: go_build go_test"},
		{"custom tools", legacyPy([]string{"read"}, "deploy", "ping"), "read +", "read + other",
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
	if got := ToolSummary(groupTools([]string{"read", "git_read", "write"})); got != "read + git (read-only) + write" {
		t.Errorf("groupTools read+git_read+write summary = %q", got)
	}
	if got := ServerMode([]ToolGroup{{"write", []string{"write_file"}}}); got != "write" {
		t.Errorf("write without read: got %q", got)
	}
	async := "@mcp.tool\nasync def ping() -> str:\n    return 'pong'\n\ndef _helper(x):\n    return x\n"
	if got := ParseTools(async); strings.Join(got, ",") != "ping" {
		t.Errorf("async tool: %v", got)
	}
}

// modeFixture: the read-only repo from newFixture plus a registered repo "rw"
// with write and git tools, and no stale entries.
func modeFixture(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t, true)
	rw := filepath.Join(f.root, "rw")
	mkdir(t, rw)
	if err := writeLocal(rw, "rw", []string{"read", "write", "git"}); err != nil {
		t.Fatal(err)
	}
	f.setServer(t, "gone", nil)
	f.setServer(t, "rw", serve(f.exe, rw))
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
		`Server\s+Tools\s+Folder`,
		`✓ repo\s+read\s+\S*repo`,
		`✓ rw\s+read/write \+\s+\S*rw`,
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
	// A Python server (kept for its own tools) with 20 extra tools.
	var names []string
	for i := 0; i < 20; i++ {
		names = append(names, fmt.Sprintf("git_extra_tool_%02d", i))
	}
	py := filepath.Join(f.root, "py")
	mkdir(t, filepath.Join(py, ".mcp"))
	writeFile(t, filepath.Join(py, ".mcp", "server.py"), legacyPy([]string{"read", "write", "git"}, names...))
	f.setServer(t, "py", legacy(py))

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
	f.setServer(t, "gone", nil)
	out := statusOutput(t, f.opts)
	if !strings.Contains(out, "All in sync") || strings.Contains(out, "Cleanup?") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestRemoveByNameNeverDeletesThirdParty(t *testing.T) {
	f := newFixture(t, true)
	f.opts.Name = "github"
	if err := Remove(f.opts, testUI("y\n")); err != nil {
		t.Fatal(err)
	}
	s := f.servers(t)
	if s["github"] == nil {
		t.Error("third-party npx server was deleted by --name")
	}
	if s["repo"] != nil {
		t.Error("repo server should still be removed")
	}
}

func TestSameDirFollowsSymlinks(t *testing.T) {
	f := newFixture(t, true)
	f.setServer(t, "gone", nil)
	link := filepath.Join(f.root, "repo-link")
	if err := os.Symlink(f.repo, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	out := statusOutput(t, Options{Dir: link, ConfigPath: f.config})
	if !strings.Contains(out, "All in sync") || strings.Contains(out, "not registered") {
		t.Errorf("symlinked path treated as orphan:\n%s", out)
	}
}

func TestStatusUpgradeUpdatesAllInstalledClients(t *testing.T) {
	repo, claude, ag := twoClients(t)
	os.Remove(filepath.Join(repo, ".mcp", "config.json"))
	writeFile(t, filepath.Join(repo, ".mcp", "server.py"), legacyPy([]string{"read", "write"}))
	writeConfig(t, claude, map[string]any{"custom-name": legacy(repo)})
	writeConfig(t, ag, map[string]any{"custom-name": legacy(repo)})

	// Also include an incomplete built-in group to check its status label.
	partial := filepath.Join(filepath.Dir(repo), "partial")
	mkdir(t, filepath.Join(partial, ".mcp"))
	writeFile(t, filepath.Join(partial, ".mcp", "server.py"),
		legacyPy([]string{"read"})+"\n@mcp.tool()\ndef git_status() -> str:\n    return ''\n")
	cfg := readJSON(t, claude)
	cfg["mcpServers"].(map[string]any)["partial"] = legacy(partial)
	_ = writeJSONAtomic(claude, cfg)

	var out strings.Builder
	if err := Status(Options{Dir: repo, Client: "claude"}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "Python, partial tool group") {
		t.Errorf("missing partial group note:\n%s", s)
	}
	if !strings.Contains(s, "Restart Antigravity") {
		t.Errorf("missing reload message for Antigravity:\n%s", s)
	}
	if e := entryOf(t, claude, "custom-name"); e.Kind != kindServe {
		t.Errorf("claude not upgraded: %+v", e)
	}
	if e := entryOf(t, ag, "custom-name"); e.Kind != kindServe {
		t.Errorf("antigravity not upgraded too: %+v", e)
	}
	if l, err := readLocal(repo); err != nil || l.Name != "custom-name" {
		t.Errorf("server name lost in config.json: %+v %v", l, err)
	}
}

func TestStatusFlagsUnapprovedWriteConfig(t *testing.T) {
	f := newFixture(t, true)
	rw := filepath.Join(f.root, "rw")
	mkdir(t, filepath.Join(rw, ".mcp"))
	writeFile(t, filepath.Join(rw, ".mcp", "config.json"), `{"version":2,"name":"rw","groups":["read","write","git"]}`)
	f.setServer(t, "gone", nil)
	f.setServer(t, "rw", serve(f.exe, rw))

	out := statusOutput(t, f.opts)
	if !strings.Contains(out, "write tools not approved (run mcp add -w)") {
		t.Errorf("missing unapproved note:\n%s", out)
	}
	if strings.Contains(out, "read/write") {
		t.Errorf("unapproved config should not show read/write mode:\n%s", out)
	}
}

func TestRemoveClearsConfigApproval(t *testing.T) {
	f := newFixture(t, true)
	if err := writeLocal(f.repo, "repo", []string{"read", "write", "git"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(localConfig(f.repo))
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := ConfigApproved(f.repo, data); err != nil || !ok {
		t.Fatalf("expected approved before remove: ok=%v err=%v", ok, err)
	}
	var out strings.Builder
	if err := Remove(f.opts, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if ok, err := ConfigApproved(f.repo, data); err != nil || ok {
		t.Errorf("config approval remained after remove: ok=%v err=%v", ok, err)
	}
}
