package mcpadd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
