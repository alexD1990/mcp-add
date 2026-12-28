//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	readTools  = "read_file list_directory search_content"
	writeTools = " write_file edit_file move_file delete_file"
	gitRead    = " git_status git_diff git_log"
	gitTools   = gitRead + " git_commit git_branch"

	goMod    = "module example.com/x\n\ngo 1.21\n"
	goTest   = "package x\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"wrong sum\")\n\t}\n}\n"
	goGood   = "package x\n\nfunc Add(a, b int) int { return a + b }\n"
	goBad    = "package x\n\nfunc Add(a, b int) int { return a - b }\n"
	pyTest   = "def test_add():\n    assert 1 + 2 == 3\n"
	jsPkg    = `{"name": "x", "scripts": {"test": "node --test", "lint": "node -e \"console.log('lint ran')\""}}`
	jsTest   = "const test = require('node:test'), assert = require('assert');\ntest('adds', () => assert.equal(require('./add.js')(1, 2), 3));\n"
	jsGood   = "module.exports = (a, b) => a + b;\n"
	jsBad    = "module.exports = (a, b) => a - b;\n"
	lintTool = `{"version": 1, "tools": [{"name": "lint", "description": "Lint.", "command": ["npm", "run", "lint"]}]}`
)

func TestE2E(t *testing.T) {
	t.Run("01 add in a git repo is read-only", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"go.mod": goMod, "package.json": jsPkg})
		m.mcp("new", dir, "", "add")
		s := m.serve(dir)
		equal(t, "tools", s.tools(), readTools+gitRead)
		if _, isErr := s.call("write_file", args{"path": "x", "content": "x"}); !isErr || exists(filepath.Join(dir, "x")) {
			t.Error("write_file works without -w")
		}
	})

	t.Run("02 add -w finds the language", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		for name, c := range map[string]struct {
			files map[string]string
			tools string
			run   string
			want  string
		}{
			"go":     {map[string]string{"go.mod": goMod, "x.go": goGood, "x_test.go": goTest}, " go_build go_test", "go_test", "ok"},
			"python": {map[string]string{"pyproject.toml": "", "test_x.py": pyTest}, " pytest", "pytest", "1 passed"},
			"js":     {map[string]string{"package.json": jsPkg, "add.js": jsGood, "x.test.js": jsTest}, " js_test", "js_test", "pass 1"},
			"none":   {nil, "", "git_status", "## main"},
		} {
			dir := m.project(name, c.files)
			m.mcp("new", dir, "", "add", "-w")
			s := m.serve(dir)
			equal(t, name, s.tools(), readTools+writeTools+gitTools+c.tools)
			s.ok(c.run, args{}, c.want)
		}
	})

	t.Run("03 add -w with all languages", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"go.mod": goMod, "pyproject.toml": "", "package.json": jsPkg})
		contains(t, "add", m.mcp("new", dir, "", "add", "-w"), "change files and run this project's tests")
		equal(t, "tools", m.serve(dir).tools(), readTools+writeTools+gitTools+" go_build go_test pytest js_test")
	})

	t.Run("04 the whole flow", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"go.mod": goMod, "old.go": goBad, "x_test.go": goTest, "junk.txt": "x\n", ".gitignore": ".mcp/\n"})
		m.mcp("new", dir, "", "add", "-w")
		s := m.serve(dir)
		s.ok("search_content", args{"query": "func Add", "path": "."}, "old.go")
		s.ok("read_file", args{"path": "old.go"}, "a - b")
		if text, _ := s.call("go_test", args{}); !strings.HasPrefix(text, "exit code 1") || !strings.Contains(text, "wrong sum") {
			t.Errorf("failing test: %s", text)
		}
		s.ok("git_branch", args{"action": "create", "name": "fix"}, "")
		s.ok("edit_file", args{"path": "old.go", "old_text": "a - b", "new_text": "a + b"}, "")
		s.ok("move_file", args{"from": "old.go", "to": "add.go"}, "Moved")
		s.ok("delete_file", args{"path": "junk.txt"}, "Deleted")
		s.ok("write_file", args{"path": "docs/notes.md", "content": "æøå\n"}, "")
		s.ok("go_test", args{}, "ok")
		s.ok("git_commit", args{"message": "Fix Add", "paths": []string{"old.go", "add.go", "junk.txt", "docs"}}, "Fix Add")
		s.ok("git_log", args{}, "Fix Add")
		equal(t, "files in git", m.git(dir, "ls-files"), ".gitignore\nREADME.md\nadd.go\ndocs/notes.md\ngo.mod\nx_test.go")
		equal(t, "uncommitted", m.git(dir, "status", "--porcelain"), "")
		equal(t, "branch", m.git(dir, "branch", "--show-current"), "fix")
		equal(t, "add.go", m.read(filepath.Join(dir, "add.go")), goGood)
		equal(t, "notes", m.read(filepath.Join(dir, "docs", "notes.md")), "æøå\n")
	})

	t.Run("05 js_test green and red", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"package.json": jsPkg, "add.js": jsGood, "x.test.js": jsTest})
		m.mcp("new", dir, "", "add", "-w")
		s := m.serve(dir)
		s.ok("js_test", args{}, "pass 1")
		m.write(filepath.Join(dir, "add.js"), jsBad)
		if text, _ := s.call("js_test", args{}); !strings.HasPrefix(text, "exit code 1") || !strings.Contains(text, "adds") || !strings.Contains(text, "fail 1") {
			t.Errorf("red: %s", text)
		}
	})

	t.Run("06 nothing outside the project or in .git and .mcp", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		secret := filepath.Join(m.home, "secret.txt")
		m.write(secret, "TOPSECRET")
		dir := m.project("p", map[string]string{"a.txt": "a"})
		m.mcp("new", dir, "", "add", "-w")
		m.write(filepath.Join(dir, ".mcp", "tools.json"), lintTool)
		if err := os.Symlink(m.home, filepath.Join(dir, "out")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(".mcp", filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		s := m.serve(dir)
		before := snapshot(t, m.home)
		refuse := func(tool string, a args) {
			t.Helper()
			if text, isErr := s.call(tool, a); !isErr || strings.Contains(text, "TOPSECRET") {
				t.Errorf("%s %v was not refused: %s", tool, a, text)
			}
		}
		for _, p := range []string{"../../secret.txt", "out/secret.txt", "x/../../../secret.txt"} {
			refuse("read_file", args{"path": p})
		}
		for _, p := range []string{"..", "../..", "out", "out/projects", m.home} {
			refuse("list_directory", args{"path": p})
			refuse("search_content", args{"query": "TOPSECRET", "path": p})
		}
		for _, p := range []string{"../../secret.txt", "out/secret.txt", "out/new.txt", ".mcp/config.json", ".mcp/tools.json", ".MCP/config.json",
			"link/tools.json", ".git/config", ".git/hooks/pre-commit", "sub/.git/config"} {
			refuse("write_file", args{"path": p, "content": "x"})
			refuse("edit_file", args{"path": p, "old_text": "e", "new_text": "x"})
			refuse("delete_file", args{"path": p})
			refuse("move_file", args{"from": p, "to": "b.txt"})
			refuse("move_file", args{"from": "a.txt", "to": p})
		}
		refuse("git_commit", args{"message": "x", "paths": []string{".mcp"}})
		m.write(filepath.Join(dir, "a.txt"), "TOPSECRET too")
		if text, isErr := s.call("search_content", args{"query": "TOPSECRET", "path": "."}); isErr || !strings.Contains(text, "a.txt") || strings.Contains(text, "secret.txt") {
			t.Errorf("search should find a.txt and nothing outside: %s", text)
		}
		m.write(filepath.Join(dir, "a.txt"), "a")
		equal(t, "files", snapshot(t, m.home), before)
	})

	t.Run("07 custom tools", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"package.json": jsPkg})
		file := filepath.Join(dir, ".mcp", "tools.json")
		if out, code := m.tryMCP("new", dir, "", "custom"); code != 1 || !strings.Contains(out, "Run mcp add") {
			t.Errorf("before add: %d %s", code, out)
		}
		m.mcp("new", dir, "", "add")
		contains(t, "first run", m.mcp("new", dir, "", "custom"), "Created "+file)
		m.write(file, lintTool)
		contains(t, "no answer", m.mcp("new", dir, "", "custom"), "npm run lint", "Not approved")
		equal(t, "not approved", m.serve(dir).tools(), readTools+gitRead)
		contains(t, "yes", m.mcp("new", dir, "y\n", "custom"), "Approved.")
		s := m.serve(dir)
		equal(t, "approved", s.tools(), readTools+gitRead+" lint")
		s.ok("lint", args{}, "lint ran")
		contains(t, "status", m.mcp("new", dir, "", "status", "-v"), "custom", "lint", "All in sync")
		m.write(file, strings.Replace(lintTool, "Lint.", "Lint!", 1))
		equal(t, "changed", m.serve(dir).tools(), readTools+gitRead)
		if _, code := m.tryMCP("new", dir, "", "custom", "-y"); code != 2 {
			t.Errorf("custom -y: exit code %d", code)
		}

		// Cloned with a tools.json: off, also with -w.
		clone := m.project("clone", map[string]string{"package.json": jsPkg, ".mcp/tools.json": lintTool})
		contains(t, "clone", m.mcp("new", clone, "", "add", "-w"), "off until")
		if tools := m.serve(clone).tools(); strings.Contains(tools, "lint") {
			t.Errorf("clone: %s", tools)
		}
	})

	t.Run("08 node only in the nvm folder", func(t *testing.T) {
		node, err := exec.LookPath("node")
		if err != nil {
			t.Fatal(err)
		}
		if node, err = filepath.EvalSymlinks(node); err != nil {
			t.Fatal(err)
		}
		m := newMachine(t)
		m.write(m.claude, "{}")
		m.path = basicPath
		check := exec.Command("sh", "-c", "command -v node npm")
		check.Env = m.env()
		if out, _ := check.Output(); len(out) > 0 {
			t.Skipf("node is in %s here: %s", basicPath, out)
		}
		nvm := filepath.Join(m.home, ".nvm", "versions", "node", "v99.0.0")
		if err := os.MkdirAll(filepath.Dir(nvm), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Dir(filepath.Dir(node)), nvm); err != nil {
			t.Fatal(err)
		}
		dir := m.project("p", map[string]string{"package.json": jsPkg, "add.js": jsGood, "x.test.js": jsTest})
		m.mcp("new", dir, "", "add", "-w")
		m.write(filepath.Join(dir, ".mcp", "tools.json"), lintTool)
		m.mcp("new", dir, "y\n", "custom")
		s := m.serve(dir)
		s.ok("js_test", args{}, "pass 1")
		s.ok("lint", args{}, "lint ran")
	})

	t.Run("09 project from 0.4.0", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", map[string]string{"go.mod": goMod, "x.go": goGood, "x_test.go": goTest, "package.json": jsPkg, "add.js": jsGood, "x.test.js": jsTest})
		m.mcp("v0.4.0", dir, "", "add", "-w")
		cfg := filepath.Join(dir, ".mcp", "config.json")
		config, claude := m.read(cfg), m.read(m.claude)
		s := m.start(bins["new"], "serve", dir) // mcp was upgraded in place
		// 0.4.0 did not record an out-of-tree approval, so write/test groups
		// are restricted to read-only until mcp add -w is run.
		equal(t, "tools", s.tools(), readTools)
		contains(t, "status", m.mcp("new", dir, "", "status"), "write tools not approved (run mcp add -w)")
		equal(t, "config.json", m.read(cfg), config)
		equal(t, "Claude's config", m.read(m.claude), claude)

		m.mcp("new", dir, "", "add", "-w")
		s = m.serve(dir)
		equal(t, "after add -w", s.tools(), readTools+writeTools+gitTools+" go_build go_test js_test")
		s.ok("go_test", args{}, "ok")
		s.ok("js_test", args{}, "pass 1")

		// Documented in the changelog: 0.4.0 doesn't know the js group.
		if out, code := m.tryMCP("v0.4.0", "/", "", "serve", dir); code != 1 || !strings.Contains(out, `unknown tool group "js"`) {
			t.Errorf("0.4.0 with js: %d %s", code, out)
		}
	})

	t.Run("10 Python server from 0.2.0", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		// 0.2.0 asks Python for the MCP SDK; this one says it is there.
		python := filepath.Join(m.home, "bin", "python3")
		m.write(python, "#!/bin/sh\necho \"$0\"\n")
		if err := os.Chmod(python, 0o755); err != nil {
			t.Fatal(err)
		}
		m.path = filepath.Dir(python) + ":" + m.path
		dir := m.project("p", nil)
		m.mcp("v0.2.0", dir, "y\ny\ny\n", "add", "-w", "-y")
		py := filepath.Join(dir, ".mcp", "server.py")
		script := m.read(py)
		contains(t, "server.py", script, "def write_file", "def edit_file")

		out := m.mcp("new", dir, "", "add")
		contains(t, "upgrade", out, "Switched from .mcp/server.py")
		if strings.Contains(out, "leave out") {
			t.Errorf("says that tools are lost:\n%s", out)
		}
		equal(t, "old file", m.read(py+".old"), script)
		if exists(py) {
			t.Error("server.py is still there")
		}
		// Without -w, upgrading an unapproved legacy server.py keeps only
		// read-only tools; -w turns write tools back on.
		equal(t, "tools", m.serve(dir).tools(), readTools+gitRead)
		m.mcp("new", dir, "", "add", "-w")
		equal(t, "tools after -w", m.serve(dir).tools(), readTools+writeTools+gitTools)
	})

	t.Run("11 three apps", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, `{"theme": "dark", "mcpServers": {"other": {"command": "x", "args": ["<a&b>"]}}}`)
		m.write(m.ag, `{"mcpServers": {"remote": {"serverUrl": "https://example.com"}}}`)
		m.write(m.opencd, `{"model": "m", "mcp": {"timeout": {"startup": 5}, "servers": {"other": {"type": "remote", "url": "https://example.com"}}}}`)
		dir := m.project("p", nil)
		m.mcp("new", dir, "", "add", "--client", "all")

		want := map[string]any{"command": bins["new"], "args": []any{"serve", dir}, "env": map[string]any{"MCP_ADD": "1"}}
		wantOC := map[string]any{"type": "local", "command": []any{bins["new"], "serve", dir}, "environment": map[string]any{"MCP_ADD": "1"}}
		check := func(what string, got, want any) {
			t.Helper()
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(want)
			equal(t, what, string(g), string(w))
		}
		check("Claude", m.json(m.claude, "mcpServers", "p"), want)
		check("Antigravity", m.json(m.ag, "mcpServers", "p"), want)
		oc, _ := m.json(m.opencd, "mcp", "servers", "p").(map[string]any)
		delete(oc, "disabled")
		check("OpenCode", oc, wantOC)
		contains(t, "status", m.mcp("new", dir, "", "status"), "Claude Desktop  config:", "Antigravity  config:", "OpenCode  config:", "All in sync")

		m.mcp("new", dir, "y\n", "remove")
		check("Claude after remove", m.json(m.claude), map[string]any{"theme": "dark", "mcpServers": map[string]any{"other": map[string]any{"command": "x", "args": []any{"<a&b>"}}}})
		check("Antigravity after remove", m.json(m.ag), map[string]any{"mcpServers": map[string]any{"remote": map[string]any{"serverUrl": "https://example.com"}}})
		check("OpenCode after remove", m.json(m.opencd), map[string]any{"model": "m", "mcp": map[string]any{"timeout": map[string]any{"startup": 5},
			"servers": map[string]any{"other": map[string]any{"type": "remote", "url": "https://example.com"}}}})
	})

	t.Run("12 OpenCode config with comments", func(t *testing.T) {
		m := newMachine(t)
		original := "// mine\n{\n  \"model\": \"https://a//b\", /* keep */\n}\n"
		m.write(m.opencd, original)
		dir := m.project("p", nil)
		contains(t, "add", m.mcp("new", dir, "", "add"), m.opencd+".bak")
		equal(t, "backup", m.read(m.opencd+".bak"), original)
		if m.json(m.opencd, "mcp", "servers", "p") == nil || m.json(m.opencd, "model") != "https://a//b" {
			t.Errorf("config: %s", m.read(m.opencd))
		}
		m.mcp("new", dir, "y\n", "remove")
		if m.json(m.opencd, "mcp", "servers", "p") != nil {
			t.Error("still there after remove")
		}
		equal(t, "backup after remove", m.read(m.opencd+".bak"), original)
		if exists(m.opencd + ".bak.2") {
			t.Error("a second backup, of a file without comments")
		}
	})

	t.Run("13 remove", func(t *testing.T) {
		m := newMachine(t)
		m.write(m.claude, "{}")
		dir := m.project("p", nil)
		dotMCP := filepath.Join(dir, ".mcp")
		m.mcp("new", dir, "", "add")
		contains(t, "no answer", m.mcp("new", dir, "", "remove"), "Aborted")
		if !exists(dotMCP) || m.json(m.claude, "mcpServers", "p") == nil {
			t.Error("removed without a yes")
		}
		m.mcp("new", dir, "y\n", "remove")
		if exists(dotMCP) || m.json(m.claude, "mcpServers", "p") != nil {
			t.Error("without tools.json: something is left")
		}

		m.mcp("new", dir, "", "add")
		m.write(filepath.Join(dotMCP, "tools.json"), lintTool)
		m.mcp("new", dir, "y\n", "custom")
		contains(t, "with tools.json", m.mcp("new", dir, "y\n", "remove"), "but not tools.json", "Kept .mcp/tools.json")
		equal(t, "tools.json", m.read(filepath.Join(dotMCP, "tools.json")), lintTool)
		if exists(filepath.Join(dotMCP, "config.json")) {
			t.Error("config.json is left")
		}
		m.mcp("new", dir, "", "add")
		if tools := m.serve(dir).tools(); strings.Contains(tools, "lint") {
			t.Errorf("still approved after remove and add: %s", tools)
		}
	})
	// Scenario 14, only JSON-RPC on stdout, is checked by every session.
}
