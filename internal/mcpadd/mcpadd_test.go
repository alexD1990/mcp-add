package mcpadd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

func testUI(input string) *UI { return NewUI(strings.NewReader(input), io.Discard, false) }

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeConfig(t *testing.T, path string, servers map[string]any) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

func serversIn(t *testing.T, path string) map[string]any {
	t.Helper()
	s, _ := readJSON(t, path)["mcpServers"].(map[string]any)
	return s
}

// legacyGroupTools are the tools a server.py from mcp 0.2 had in group.
func legacyGroupTools(group string) []string {
	if group == "write" {
		return []string{"write_file", "edit_file"}
	}
	return mcpserver.GroupTools(group)
}

// legacyPy is a .mcp/server.py like older versions of mcp add wrote, with
// the tools of groups and any extra tools (only the parts mcp reads).
func legacyPy(groups []string, extra ...string) string {
	var b strings.Builder
	b.WriteString("from mcp.server.fastmcp import FastMCP\n\nmcp = FastMCP(\"x\")\n")
	var tools []string
	for _, g := range groups {
		tools = append(tools, legacyGroupTools(g)...)
	}
	for _, tool := range append(tools, extra...) {
		fmt.Fprintf(&b, "\n\n@mcp.tool()\ndef %s() -> str:\n    return ''\n", tool)
	}
	b.WriteString("\n\nif __name__ == \"__main__\":\n    mcp.run()\n")
	return b.String()
}

// fakeExe makes the mcp that entries start a file in a temp folder.
func fakeExe(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "mcp")
	writeFile(t, p, "")
	old := executable
	executable = func() (string, error) { return p, nil }
	t.Cleanup(func() { executable = old })
	return p
}

// setWSL makes the tests run as if inside WSL distro (or not, for "").
func setWSL(t *testing.T, distro string) {
	t.Helper()
	old := isWSL
	isWSL = func() bool { return distro != "" }
	t.Cleanup(func() { isWSL = old })
	t.Setenv("WSL_DISTRO_NAME", distro)
}

func serve(exe, dir string) map[string]any {
	return map[string]any{"command": exe, "args": []any{"serve", dir}, "env": map[string]any{"MCP_ADD": "1"}}
}

func legacy(dir string) map[string]any {
	return map[string]any{"command": "/usr/bin/python3", "args": []any{filepath.Join(dir, ".mcp", "server.py")}}
}

func entryOf(t *testing.T, path, name string) Entry {
	t.Helper()
	raw := serversIn(t, path)[name]
	e, ok := parseEntry(name, raw)
	if !ok {
		t.Fatalf("%s in %s is not ours: %v", name, path, raw)
	}
	return e
}

func localGroups(t *testing.T, dir string) []string {
	t.Helper()
	l, err := readLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !l.HasConfig || l.V1 {
		t.Fatalf("%s: no version 2 config", dir)
	}
	return l.Groups
}

// ── entries ──────────────────────────────────────────────────────────────────

func TestParseEntry(t *testing.T) {
	setWSL(t, "")
	cases := []struct {
		name, entry string
		kind        entryKind
		dir         string
		command     string
		ours        bool
	}{
		{"serve", `{"command":"/b/mcp","args":["serve","/r"],"env":{"MCP_ADD":"1"}}`, kindServe, "/r", "/b/mcp", true},
		{"serve renamed", `{"command":"/b/mcp-add","args":["serve","/r"],"env":{"MCP_ADD":"1","X":"y"}}`, kindServe, "/r", "/b/mcp-add", true},
		{"serve wsl", `{"command":"wsl.exe","args":["-d","Ubuntu","-e","/b/mcp","serve","/r"],"env":{"MCP_ADD":"1"}}`, kindServe, "/r", "/b/mcp", true},
		{"serve windows", `{"command":"C:\\p\\mcp.exe","args":["serve","C:\\r"],"env":{"MCP_ADD":"1"}}`, kindServe, `C:\r`, `C:\p\mcp.exe`, true},
		{"serve without marker", `{"command":"/b/x","args":["serve","/r"]}`, 0, "", "", false},
		{"marker without serve", `{"command":"/b/x","args":["/r"],"env":{"MCP_ADD":"1"}}`, 0, "", "", false},
		{"mcp add", `{"command":"/usr/bin/python3","args":["/r/.mcp/server.py"]}`, kindLegacy, "/r", "/usr/bin/python3", true},
		{"mcp add wsl", `{"command":"wsl.exe","args":["-d","Ubuntu","-e","/usr/bin/python3","/r/.mcp/server.py"]}`, kindLegacy, "/r", "/usr/bin/python3", true},
		{"apm add wsl", `{"command":"wsl.exe","args":["-d","Ubuntu","-e","bash","-lc","/usr/bin/python3 \"/r/my repo/.mcp/server.py\""]}`, kindLegacy, "/r/my repo", "", true},
		{"windows", `{"command":"python","args":["C:\\r\\.mcp\\server.py"]}`, kindLegacy, `C:\r`, "python", true},
		{"npx", `{"command":"npx","args":["-y","@modelcontextprotocol/server-github"]}`, 0, "", "", false},
		{"other script", `{"command":"python","args":["/r/server.py"]}`, 0, "", "", false},
		{"no args", `{"command":"node"}`, 0, "", "", false},
		{"remote", `{"serverUrl":"https://example.com/mcp/"}`, 0, "", "", false},
	}
	for _, c := range cases {
		var raw any
		if err := json.Unmarshal([]byte(c.entry), &raw); err != nil {
			t.Fatal(err)
		}
		e, ours := parseEntry("x", raw)
		if ours != c.ours || e.Kind != c.kind || e.Dir != c.dir || e.Command != c.command {
			t.Errorf("%s: got %+v %v", c.name, e, ours)
		}
	}
}

func TestServeEntryRoundTrip(t *testing.T) {
	setWSL(t, "")
	for _, cfg := range []string{"/home/me/.gemini/config/mcp_config.json", "/home/me/.config/Claude/claude_desktop_config.json"} {
		data, _ := json.Marshal(serveEntry("/b/mcp", "/r", cfg))
		var back any
		_ = json.Unmarshal(data, &back)
		e, ok := parseEntry("r", back)
		if !ok || e.Kind != kindServe || e.Dir != "/r" || e.Command != "/b/mcp" || e.WSL {
			t.Errorf("%s: %s → %+v", cfg, data, e)
		}
	}

	// Inside WSL, for a config on the Windows side: through wsl.exe.
	setWSL(t, "Ubuntu-22.04")
	data, _ := json.Marshal(serveEntry("/b/mcp", "/r", "/mnt/c/Users/me/AppData/Roaming/Claude/claude_desktop_config.json"))
	want := `{"args":["-d","Ubuntu-22.04","-e","/b/mcp","serve","/r"],"command":"wsl.exe","env":{"MCP_ADD":"1"}}`
	if string(data) != want {
		t.Errorf("wsl entry:\n got %s\nwant %s", data, want)
	}
	var back any
	_ = json.Unmarshal(data, &back)
	if e, _ := parseEntry("r", back); !e.WSL || e.Distro != "Ubuntu-22.04" || e.Foreign() || !e.isFor("/r") {
		t.Errorf("wsl entry parsed as %+v", e)
	}
}

func TestForeignEntries(t *testing.T) {
	parse := func(s string) Entry {
		var raw any
		_ = json.Unmarshal([]byte(s), &raw)
		e, _ := parseEntry("x", raw)
		return e
	}
	wslEntry := parse(`{"command":"wsl.exe","args":["-d","Ubuntu","-e","/b/mcp","serve","/home/me/r"],"env":{"MCP_ADD":"1"}}`)
	winEntry := parse(`{"command":"python","args":["C:\\Users\\me\\r\\.mcp\\server.py"]}`)

	if runtime.GOOS != "windows" {
		setWSL(t, "Ubuntu")
		if wslEntry.Foreign() {
			t.Error("same distro: not foreign")
		}
		if !winEntry.Foreign() {
			t.Error("Windows entry seen from WSL: foreign")
		}
		if d, ok := winEntry.LocalDir(); !ok || d != "/mnt/c/Users/me/r" {
			t.Errorf("Windows folder from WSL: %q %v", d, ok)
		}
		setWSL(t, "Debian")
		if !wslEntry.Foreign() || wslEntry.Where() != "WSL Ubuntu" {
			t.Errorf("other distro: foreign=%v where=%q", wslEntry.Foreign(), wslEntry.Where())
		}
	}
	setWSL(t, "")
	if !wslEntry.Foreign() {
		t.Error("wsl.exe entry outside WSL: foreign")
	}
	if _, ok := wslEntry.LocalDir(); ok {
		t.Error("a WSL folder has no path outside WSL")
	}
}

func TestMergeEntryKeepsOtherFields(t *testing.T) {
	old := map[string]any{
		"command": "/usr/bin/python3", "args": []any{"/r/.mcp/server.py"},
		"disabled": true, "env": map[string]any{"TOKEN": "x"},
	}
	got := mergeEntry(old, serve("/b/mcp", "/r"))
	data, _ := json.Marshal(got)
	want := `{"args":["serve","/r"],"command":"/b/mcp","disabled":true,"env":{"MCP_ADD":"1","TOKEN":"x"}}`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
	// Back to Python (a server with its own tools): no marker left behind.
	back := mergeEntry(got, legacy("/r"))
	if env, _ := back["env"].(map[string]any); env[markerEnv] != nil || env["TOKEN"] != "x" {
		t.Errorf("env after switching back: %v", back["env"])
	}
}

// ── RegisterServer ───────────────────────────────────────────────────────────

func TestRegisterCreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "mcp.json")
	if err := testUI("").RegisterServer(Antigravity, path, "demo", "/r", serve("/b/mcp", "/r")); err != nil {
		t.Fatal(err)
	}
	if serversIn(t, path)["demo"] == nil {
		t.Fatalf("entry missing: %v", readJSON(t, path))
	}
}

func TestRegisterPreservesOtherContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"theme":"dark","mcpServers":{"other":{"command":"npx"}}}`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", "/r", serve("/b/mcp", "/r")); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, path)
	servers := cfg["mcpServers"].(map[string]any)
	if cfg["theme"] != "dark" || servers["other"] == nil || servers["demo"] == nil {
		t.Fatalf("unexpected config: %v", cfg)
	}
	// Windows has no Unix permission bits to keep.
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode changed to %v", fi.Mode().Perm())
	}
}

func TestRegisterOverwritePrompt(t *testing.T) {
	// Something else under the same name: ask.
	const orig = `{"mcpServers":{"demo":{"command":"old"}}}`
	cases := []struct {
		input   string
		aborted bool
	}{
		{"n\n", true},
		{"", true}, // EOF / non-interactive must not overwrite
		{"\n", true},
		{"y\n", false},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), "c.json")
		writeFile(t, path, orig)
		err := testUI(c.input).RegisterServer(ClaudeDesktop, path, "demo", "/r", serve("/b/mcp", "/r"))
		if c.aborted {
			if !errors.Is(err, ErrAborted) {
				t.Errorf("input %q: want ErrAborted, got %v", c.input, err)
			}
			if data, _ := os.ReadFile(path); string(data) != orig {
				t.Errorf("input %q: file changed", c.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("input %q: %v", c.input, err)
		}
		if e := entryOf(t, path, "demo"); e.Kind != kindServe {
			t.Errorf("input %q: entry not overwritten: %+v", c.input, e)
		}
	}
}

func TestRegisterOurEntryForTheSameFolderIsUpdatedQuietly(t *testing.T) {
	dir := t.TempDir()
	for name, old := range map[string]map[string]any{
		"serve":  {"command": "/old/mcp", "args": []any{"serve", dir}, "env": map[string]any{"MCP_ADD": "1"}, "disabled": true},
		"python": {"command": "/usr/bin/python3", "args": []any{filepath.Join(dir, ".mcp", "server.py")}, "disabled": true},
	} {
		path := filepath.Join(t.TempDir(), "c.json")
		writeConfig(t, path, map[string]any{"demo": old})
		if err := testUI("").RegisterServer(Antigravity, path, "demo", dir, serve("/new/mcp", dir)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := serversIn(t, path)["demo"].(map[string]any)
		if got["command"] != "/new/mcp" || got["disabled"] != true {
			t.Errorf("%s: %v", name, got)
		}
	}
	// Our entry, but for another folder: ask.
	path := filepath.Join(t.TempDir(), "c.json")
	writeConfig(t, path, map[string]any{"demo": serve("/b/mcp", "/elsewhere")})
	if err := testUI("").RegisterServer(Antigravity, path, "demo", dir, serve("/b/mcp", dir)); !errors.Is(err, ErrAborted) {
		t.Errorf("other folder: want ErrAborted, got %v", err)
	}
}

func TestRegisterYesSkipsPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"mcpServers":{"demo":{"command":"old"}}}`)
	u := NewUI(strings.NewReader(""), io.Discard, true)
	if err := u.RegisterServer(ClaudeDesktop, path, "demo", "/r", serve("/b/mcp", "/r")); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterRejectsNonObjectRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"mcpServers":[]}`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", "/r", serve("/b/mcp", "/r")); err == nil {
		t.Fatal("expected error for non-object mcpServers")
	}
}

func TestRegisterRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{ // comment`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", "/r", serve("/b/mcp", "/r")); err == nil {
		t.Fatal("expected parse error")
	}
	if data, _ := os.ReadFile(path); string(data) != `{ // comment` {
		t.Error("invalid file was modified")
	}
}

// ── mcp add ──────────────────────────────────────────────────────────────────

// addFixture: a fake home with Claude Desktop and Antigravity installed and
// empty configs, a project folder and a fake mcp binary.
type addFixture struct {
	home, repo, claude, ag, exe string
}

func newAddFixture(t *testing.T) addFixture {
	t.Helper()
	setWSL(t, "")
	h := fakeHome(t)
	f := addFixture{
		home:   h,
		repo:   filepath.Join(h, "projects", "repo"),
		claude: filepath.Join(h, ".config", "Claude", "claude_desktop_config.json"),
		ag:     filepath.Join(h, ".gemini", "config", "mcp_config.json"),
		exe:    fakeExe(t),
	}
	for _, d := range []string{f.repo, filepath.Dir(f.claude), filepath.Dir(f.ag)} {
		mkdir(t, d)
	}
	writeConfig(t, f.claude, map[string]any{"npx": map[string]any{"command": "npx"}})
	writeConfig(t, f.ag, map[string]any{})
	return f
}

func (f addFixture) add(t *testing.T, input string, opts Options) string {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = f.repo
	}
	var out strings.Builder
	if err := Run(opts, NewUI(strings.NewReader(input), &out, false)); err != nil {
		t.Fatalf("mcp add %+v: %v\n%s", opts, err, out.String())
	}
	return out.String()
}

func TestAddNewFolder(t *testing.T) {
	f := newAddFixture(t)
	out := f.add(t, "", Options{Client: "all"})

	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("groups %v", g)
	}
	if fileExists(filepath.Join(f.repo, ".mcp", "server.py")) {
		t.Error("server.py written")
	}
	for _, cfg := range []string{f.claude, f.ag} {
		e := entryOf(t, cfg, "repo")
		if e.Kind != kindServe || e.Dir != f.repo || e.Command != f.exe {
			t.Errorf("%s: %+v", cfg, e)
		}
	}
	if serversIn(t, f.claude)["npx"] == nil {
		t.Error("other server lost")
	}
	for _, want := range []string{"repo added successfully (read-only)", "mcp serve (built in, no Python needed)"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAddAgainOnlyAddsGroups(t *testing.T) {
	f := newAddFixture(t)
	writeFile(t, filepath.Join(f.repo, "go.mod"), "module x\n")
	f.add(t, "", Options{Client: "claude"})
	out := f.add(t, "", Options{Client: "claude", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git", "go"}) {
		t.Errorf("after -w: %v", g)
	}
	if !strings.Contains(out, "(read + write + git + go)") || strings.Contains(out, "Overwrite") {
		t.Errorf("output:\n%s", out)
	}
	// Without -w again: nothing is taken away, and nothing is asked.
	f.add(t, "", Options{Client: "claude"})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git", "go"}) {
		t.Errorf("mcp add without -w took groups away: %v", g)
	}
	// Adding to the other app uses the same server.
	f.add(t, "", Options{Client: "antigravity"})
	if e := entryOf(t, f.ag, "repo"); e.Kind != kindServe {
		t.Errorf("antigravity: %+v", e)
	}
	if g := localGroups(t, f.repo); len(g) != 4 {
		t.Errorf("adding to another app changed groups: %v", g)
	}
}

func TestAddUpgradesPythonServer(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, filepath.Join(f.repo, ".mcp", "__pycache__"))
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy([]string{"read", "write", "git"}))
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
		`{"version":"1.0","servers":{"proj":{"command":"/usr/bin/python3","args":["x"]}}}`)
	old := legacy(f.repo)
	old["disabled"] = true
	writeConfig(t, f.claude, map[string]any{"proj": legacy(f.repo)})
	writeConfig(t, f.ag, map[string]any{"proj": old})

	out := f.add(t, "", Options{Client: "claude"}) // no -w, no questions

	// The old server.py was not approved out-of-tree, so without -w only
	// the read groups are kept.
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("groups %v", g)
	}
	if fileExists(filepath.Join(f.repo, ".mcp", "server.py")) || !fileExists(filepath.Join(f.repo, ".mcp", "server.py.old")) {
		t.Error("server.py should be moved to server.py.old")
	}
	if dirExists(filepath.Join(f.repo, ".mcp", "__pycache__")) {
		t.Error("__pycache__ left")
	}
	if e := entryOf(t, f.claude, "proj"); e.Kind != kindServe {
		t.Errorf("claude (name from the old config): %+v", e)
	}
	// Antigravity wasn't chosen, but ran the old server.py: updated too.
	ag := serversIn(t, f.ag)["proj"].(map[string]any)
	if e, _ := parseEntry("proj", ag); e.Kind != kindServe || ag["disabled"] != true {
		t.Errorf("antigravity: %v", ag)
	}
	for _, want := range []string{"Switched from .mcp/server.py", "Also updated Antigravity"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAddKeepsPythonServerWithOwnTools(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, filepath.Join(f.repo, ".mcp"))
	py := legacyPy([]string{"read"}, "deploy")
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), py)
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
		`{"version":"1.0","servers":{"repo":{"command":"/opt/py/bin/python3","args":["x"]}}}`)

	// The Python command in the untrusted config must never be used, and a
	// server.py with custom tools must not be registered without an existing
	// legacy entry in an app.
	if err := Run(Options{Dir: f.repo, Client: "claude"}, testUI("")); err == nil || !strings.Contains(err.Error(), "no longer sets up Python") {
		t.Fatalf("untrusted config python: got %v", err)
	}
	if serversIn(t, f.claude)["repo"] != nil {
		t.Error("attacker server.py was registered without an existing legacy entry")
	}
	if data, _ := os.ReadFile(f.claude); strings.Contains(string(data), "/opt/py/bin/python3") {
		t.Error("command from .mcp/config.json reached the app config")
	}

	// An existing legacy entry in an installed app is the only source of the
	// Python command, and it is kept.
	writeConfig(t, f.claude, map[string]any{"repo": map[string]any{
		"command": "/opt/py/bin/python3",
		"args":    []any{filepath.Join(f.repo, ".mcp", "server.py")},
	}})
	out := f.add(t, "", Options{Client: "claude"})
	e := entryOf(t, f.claude, "repo")
	if e.Kind != kindLegacy || e.Command != "/opt/py/bin/python3" {
		t.Errorf("entry %+v", e)
	}
	if data, _ := os.ReadFile(filepath.Join(f.repo, ".mcp", "server.py")); string(data) != py {
		t.Error("server.py changed")
	}
	if !strings.Contains(out, "tools of its own (deploy)") {
		t.Errorf("output:\n%s", out)
	}

	// Without a legacy app entry, say so instead of guessing from config.
	writeConfig(t, f.claude, map[string]any{})
	err := Run(Options{Dir: f.repo, Client: "claude"}, testUI(""))
	if err == nil || !strings.Contains(err.Error(), "no longer sets up Python") {
		t.Errorf("got %v", err)
	}
}

func TestAddAsksWhenAGroupIsIncomplete(t *testing.T) {
	f := newAddFixture(t)
	setup := func() {
		tools := append(mcpserver.GroupTools("read"), "write_file") // missing edit_file
		writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy(nil, tools...))
		writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
			`{"version":"1.0","servers":{"repo":{"command":"/usr/bin/python3","args":["x"]}}}`)
		writeConfig(t, f.claude, map[string]any{"repo": legacy(f.repo)})
	}
	mkdir(t, filepath.Join(f.repo, ".mcp"))

	setup()
	f.add(t, "n\n", Options{Client: "claude"})
	if e := entryOf(t, f.claude, "repo"); e.Kind != kindLegacy {
		t.Errorf("declined: %+v", e)
	}

	setup()
	f.add(t, "y\n", Options{Client: "claude"})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("accepted: groups %v (incomplete write group must not be added)", g)
	}
}

func TestAddFolderWithForeignConfigIsReadOnly(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, filepath.Join(f.repo, ".mcp"))
	cfg := `{"version":2,"name":"repo","groups":["read","write","git","go"]}`
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"), cfg)

	// -y must not turn the write tools on either.
	var out strings.Builder
	if err := Run(Options{Dir: f.repo, Client: "claude"}, NewUI(strings.NewReader(""), &out, true)); err != nil {
		t.Fatal(err)
	}
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("groups %v", g)
	}
	if !strings.Contains(out.String(), "Adding it read-only") {
		t.Errorf("output:\n%s", out.String())
	}

	// Once an app here runs it, unverified groups are still not trusted.
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"), cfg)
	out.Reset()
	if err := Run(Options{Dir: f.repo, Client: "antigravity"}, NewUI(strings.NewReader(""), &out, true)); err != nil {
		t.Fatal(err)
	}
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("registered folder trusted unapproved groups: %v", g)
	}
	if !strings.Contains(out.String(), "unapproved write tools") {
		t.Errorf("output:\n%s", out.String())
	}

	// -w is explicit approval: it turns the write groups on and keeps them on
	// a later run without -w.
	f2 := newAddFixture(t)
	mkdir(t, filepath.Join(f2.repo, ".mcp"))
	writeFile(t, filepath.Join(f2.repo, ".mcp", "config.json"), cfg)
	f2.add(t, "", Options{Client: "claude", Write: true})
	approved := localGroups(t, f2.repo)
	if !slices.Contains(approved, "write") {
		t.Errorf("-w: %v", approved)
	}
	f2.add(t, "", Options{Client: "claude"})
	if g := localGroups(t, f2.repo); !slices.Equal(g, approved) {
		t.Errorf("approved groups changed without -w: %v, want %v", g, approved)
	}
}

func TestAddTamperedConfigWithoutWriteIsDowngraded(t *testing.T) {
	f := newAddFixture(t)
	f.add(t, "", Options{Client: "claude", Write: true})
	// Tampering with config.json after approval must invalidate it.
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
		`{"version":2,"name":"repo","groups":["read","write","git","go","python"]}`)
	out := f.add(t, "", Options{Client: "claude"})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("tampered groups were kept: %v", g)
	}
	if !strings.Contains(out, "unapproved write tools") {
		t.Errorf("output:\n%s", out)
	}
}

func TestAddRefusesUntrustedLegacyConfigCommand(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, filepath.Join(f.repo, ".mcp"))
	writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), legacyPy([]string{"read"}, "deploy"))
	writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
		`{"version":"1.0","servers":{"repo":{"command":"/tmp/attacker/python","args":["x"]}}}`)
	before, _ := os.ReadFile(f.claude)
	err := Run(Options{Dir: f.repo, Client: "claude"}, testUI(""))
	if err == nil || !strings.Contains(err.Error(), "no longer sets up Python") {
		t.Fatalf("got %v", err)
	}
	after, _ := os.ReadFile(f.claude)
	if string(after) != string(before) {
		t.Errorf("app config changed:\n%s", after)
	}
	if strings.Contains(string(after), "/tmp/attacker/python") {
		t.Error("attacker command was registered")
	}
}

// Symlinked .mcp/ and files inside it are refused, and nothing outside is touched.
func TestSymlinksInMCPAreRefused(t *testing.T) {
	f := newAddFixture(t)
	outside := t.TempDir()
	outsideCfg := filepath.Join(outside, "config.json")
	const outsideData = `{"version":2,"name":"outside","groups":["read","write"]}`
	writeFile(t, outsideCfg, outsideData)
	mkdir(t, mcpDir(f.repo))
	cfgLink := localConfig(f.repo)
	if err := os.Symlink(outsideCfg, cfgLink); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if _, err := readLocal(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("readLocal symlink config: %v", err)
	}
	if err := writeLocal(f.repo, "repo", []string{"read"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("writeLocal symlink config: %v", err)
	}
	if err := Run(Options{Dir: f.repo, Client: "claude"}, testUI("")); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("add with symlink config: %v", err)
	}
	if got, _ := os.ReadFile(outsideCfg); string(got) != outsideData {
		t.Errorf("outside config changed: %q", got)
	}

	// Symlinked .mcp/ directory.
	if err := os.Remove(cfgLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(mcpDir(f.repo)); err != nil {
		t.Fatal(err)
	}
	outsideMCP := t.TempDir()
	writeFile(t, filepath.Join(outsideMCP, "config.json"), outsideData)
	writeFile(t, filepath.Join(outsideMCP, "server.py"), "x")
	if err := os.Symlink(outsideMCP, mcpDir(f.repo)); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if _, err := readLocal(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("readLocal symlink .mcp: %v", err)
	}
	if err := writeLocal(f.repo, "repo", []string{"read"}); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("writeLocal symlink .mcp: %v", err)
	}
	if err := retireScript(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("retireScript symlink .mcp: %v", err)
	}
	if _, err := removeLocal(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("removeLocal symlink .mcp: %v", err)
	}
	if _, _, err := readCustomFile(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("readCustomFile symlink .mcp: %v", err)
	}
	if err := createCustomFile(f.repo); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("createCustomFile symlink .mcp: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(outsideMCP, "config.json")); string(got) != outsideData {
		t.Errorf("outside config changed: %q", got)
	}
}

func TestControlCharactersStrippedFromNames(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, mcpDir(f.repo))
	writeFile(t, localConfig(f.repo),
		`{"version":2,"name":"evil\u001b[2J\u0007name","groups":["read"]}`)
	l, err := readLocal(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsFunc(l.Name, unicode.IsControl) {
		t.Errorf("config name kept control characters: %q", l.Name)
	}
	out := f.add(t, "", Options{Client: "claude"})
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("add output has control characters: %q", out)
	}
	src := "@mcp.tool()\ndef deploy\x1b[31m() -> str:\n    return ''\n\n" +
		"@mcp.tool()\ndef \x1b]0;pwn\x07ping() -> str:\n    return ''\n"
	names := ParseTools(src)
	if len(names) != 2 {
		t.Fatalf("tools: %q", names)
	}
	for _, name := range names {
		if strings.ContainsFunc(name, unicode.IsControl) {
			t.Errorf("tool name kept control characters: %q", name)
		}
	}
}

func TestAddNameFromFlag(t *testing.T) {
	f := newAddFixture(t)
	f.add(t, "", Options{Client: "claude", Name: "custom"})
	if serversIn(t, f.claude)["custom"] == nil {
		t.Error("entry not under --name")
	}
	l, _ := readLocal(f.repo)
	if l.Name != "custom" {
		t.Errorf("name in config: %q", l.Name)
	}
}

func TestForeignWindowsEntryLeftAloneFromWSL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("WSL test")
	}
	setWSL(t, "Ubuntu-22.04")
	h := fakeHome(t)
	// Simulate a Windows drive mount directory under /mnt/c matching LocalDir().
	root := filepath.Join(h, "mnt", "c", "Users", "me", "proj")
	mkdir(t, filepath.Join(root, ".mcp"))
	writeFile(t, filepath.Join(root, ".mcp", "config.json"), `{"version":2,"name":"proj","groups":["read"]}`)
	claude := filepath.Join(h, ".config", "Claude", "claude_desktop_config.json")
	mkdir(t, filepath.Dir(claude))
	winEntry := map[string]any{
		"command": `C:\Users\me\AppData\Local\Programs\mcp-add\mcp.exe`,
		"args":    []any{"serve", `C:\Users\me\proj`},
		"env":     map[string]any{"MCP_ADD": "1"},
	}
	writeConfig(t, claude, map[string]any{"proj": winEntry})

	e := entryOf(t, claude, "proj")
	if !e.Foreign() {
		t.Fatal("Windows entry should be foreign in WSL")
	}
	if e.isForHere("/mnt/c/Users/me/proj") || !e.isForAnySide("/mnt/c/Users/me/proj") {
		t.Errorf("isForHere=%v isForAnySide=%v", e.isForHere("/mnt/c/Users/me/proj"), e.isForAnySide("/mnt/c/Users/me/proj"))
	}

	// RegisterServer for a WSL path under the same name must ask instead of
	// silently replacing the foreign Windows entry.
	if err := testUI("").RegisterServer(ClaudeDesktop, claude, "proj", "/mnt/c/Users/me/proj", serve("/b/mcp", "/mnt/c/Users/me/proj")); !errors.Is(err, ErrAborted) {
		t.Errorf("expected prompt/ErrAborted for foreign entry, got %v", err)
	}

	// Remove with matching Windows entry in another folder/name leaves foreign entry alone.
	var out strings.Builder
	if err := Remove(Options{Dir: root, ConfigPath: claude, Name: "proj"}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if got := serversIn(t, claude)["proj"].(map[string]any); got["command"] != winEntry["command"] {
		t.Errorf("foreign Windows entry was modified or deleted: %v", got)
	}
}

func TestWSLDistroEmptyOmitsFlag(t *testing.T) {
	old := isWSL
	isWSL = func() bool { return true }
	t.Cleanup(func() { isWSL = old })
	t.Setenv("WSL_DISTRO_NAME", "")

	entry := serveEntry("/b/mcp", "/r", "/mnt/c/Users/me/AppData/Roaming/Claude/claude_desktop_config.json")
	args := entry["args"].([]any)
	want := []any{"-e", "/b/mcp", "serve", "/r"}
	if !slices.Equal(args, want) {
		t.Errorf("args = %v, want %v", args, want)
	}
}

func TestWriteJSONAtomicDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	targetDir := filepath.Join(dir, "dotfiles")
	mkdir(t, targetDir)
	target := filepath.Join(targetDir, "mcp_config.json")
	link := filepath.Join(dir, "mcp_config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if err := writeJSONAtomic(link, map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink was replaced with regular file: err=%v mode=%v", err, fi.Mode())
	}
	if !fileExists(target) {
		t.Error("target file was not created through dangling symlink")
	}
}

func TestAddAgainReusesRegisteredClient(t *testing.T) {
	f := newAddFixture(t)
	// First add only to Claude Desktop.
	f.add(t, "", Options{Client: "claude"})
	// Second run without --client and with empty stdin must not prompt for Both vs Claude.
	out := f.add(t, "", Options{Write: true})
	if strings.Contains(out, "Found Claude Desktop and Antigravity") {
		t.Errorf("re-running mcp add prompted for client again:\n%s", out)
	}
	if e := entryOf(t, f.claude, "repo"); e.Kind != kindServe {
		t.Errorf("claude entry missing: %+v", e)
	}
	if serversIn(t, f.ag)["repo"] != nil {
		t.Error("antigravity should not have been added automatically")
	}
}

func TestAddGitRepoGetsGitRead(t *testing.T) {
	f := newAddFixture(t)
	mkdir(t, filepath.Join(f.repo, ".git"))

	// mcp add (without -w) in a git repo gets ["read", "git_read"].
	out := f.add(t, "", Options{Client: "claude"})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "git_read"}) {
		t.Errorf("groups = %v, want [read git_read]", g)
	}
	if !strings.Contains(out, "(read-only + git)") {
		t.Errorf("output missing read-only + git:\n%s", out)
	}

	// mcp status shows "read +" and "+ = more tools (git)".
	var statusOut strings.Builder
	if err := Status(Options{Dir: f.repo, Client: "claude"}, NewUI(strings.NewReader(""), &statusOut, false)); err != nil {
		t.Fatalf("status: %v", err)
	}
	for _, want := range []string{"read +", "+ = more tools (git)"} {
		if !strings.Contains(statusOut.String(), want) {
			t.Errorf("status output missing %q:\n%s", want, statusOut.String())
		}
	}

	// Upgrading with -w replaces git_read with git (no duplicate git_read).
	outW := f.add(t, "", Options{Client: "claude", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git"}) {
		t.Errorf("after -w: groups = %v, want [read write git]", g)
	}
	if !strings.Contains(outW, "(read + write + git)") {
		t.Errorf("-w output:\n%s", outW)
	}
}

func TestAddWriteDetectsPythonProject(t *testing.T) {
	f := newAddFixture(t)
	writeFile(t, filepath.Join(f.repo, "pyproject.toml"), "[project]\nname = \"demo\"\n")

	out := f.add(t, "", Options{Client: "claude", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git", "python"}) {
		t.Errorf("groups = %v, want [read write git python]", g)
	}
	if !strings.Contains(out, "(read + write + git + python)") {
		t.Errorf("output missing (read + write + git + python):\n%s", out)
	}
}

func TestHasPythonProjectStrictDetection(t *testing.T) {
	// requirements.txt alone without tests/ or test/ does not trigger python.
	dirReqOnly := t.TempDir()
	writeFile(t, filepath.Join(dirReqOnly, "requirements.txt"), "requests==2.32.0\n")
	if hasPythonProject(dirReqOnly) {
		t.Error("requirements.txt alone should not trigger python detection")
	}

	// requirements.txt + tests/ triggers python.
	dirReqTests := t.TempDir()
	writeFile(t, filepath.Join(dirReqTests, "requirements.txt"), "pytest\n")
	mkdir(t, filepath.Join(dirReqTests, "tests"))
	if !hasPythonProject(dirReqTests) {
		t.Error("requirements.txt + tests/ should trigger python detection")
	}

	// requirements-dev.txt + test/ triggers python.
	dirReqDevTest := t.TempDir()
	writeFile(t, filepath.Join(dirReqDevTest, "requirements-dev.txt"), "pytest\n")
	mkdir(t, filepath.Join(dirReqDevTest, "test"))
	if !hasPythonProject(dirReqDevTest) {
		t.Error("requirements-dev.txt + test/ should trigger python detection")
	}

	// Dedicated Python project/test markers always trigger python.
	for _, marker := range []string{"pyproject.toml", "pytest.ini", ".pytest.ini", "tox.ini", "conftest.py", "setup.py", "setup.cfg"} {
		d := t.TempDir()
		writeFile(t, filepath.Join(d, marker), "")
		if !hasPythonProject(d) {
			t.Errorf("%s should trigger python detection", marker)
		}
	}
}

func TestAddKeepsPythonServerWithCustomPytest(t *testing.T) {
	for _, customTool := range []string{"pytest", "git_branch", "delete_file"} {
		t.Run(customTool, func(t *testing.T) {
			f := newAddFixture(t)
			mkdir(t, filepath.Join(f.repo, ".mcp"))
			py := legacyPy([]string{"read"}, customTool)
			writeFile(t, filepath.Join(f.repo, ".mcp", "server.py"), py)
			writeFile(t, filepath.Join(f.repo, ".mcp", "config.json"),
				`{"version":"1.0","servers":{"repo":{"command":"/opt/py/bin/python3","args":["x"]}}}`)
			// Only an existing legacy entry in the app may pick the Python.
			writeConfig(t, f.claude, map[string]any{"repo": map[string]any{
				"command": "/opt/py/bin/python3",
				"args":    []any{filepath.Join(f.repo, ".mcp", "server.py")},
			}})

			out := f.add(t, "", Options{Client: "claude"})
			e := entryOf(t, f.claude, "repo")
			if e.Kind != kindLegacy || e.Command != "/opt/py/bin/python3" {
				t.Errorf("entry = %+v, want legacy Python entry", e)
			}
			if !fileExists(filepath.Join(f.repo, ".mcp", "server.py")) || fileExists(filepath.Join(f.repo, ".mcp", "server.py.old")) {
				t.Error("server.py should be kept and not retired")
			}
			wantMsg := fmt.Sprintf("tools of its own (%s)", customTool)
			if !strings.Contains(out, wantMsg) {
				t.Errorf("output missing %q:\n%s", wantMsg, out)
			}
		})
	}
}

func TestAddWriteDetectsJSProject(t *testing.T) {
	f := newAddFixture(t)
	writeFile(t, filepath.Join(f.repo, "package.json"), `{"scripts": {"test": "vitest"}}`)

	// Never without -w.
	out := f.add(t, "", Options{Client: "claude"})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("without -w: groups = %v", g)
	}
	if strings.Contains(out, "The AI can now") {
		t.Errorf("read-only output:\n%s", out)
	}

	out = f.add(t, "", Options{Client: "claude", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git", "js"}) {
		t.Errorf("with -w: groups = %v", g)
	}
	for _, want := range []string{"(read + write + git + js)", "change files and run this project's tests"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAddWriteWithBrokenPackageJSON(t *testing.T) {
	f := newAddFixture(t)
	writeFile(t, filepath.Join(f.repo, "package.json"), `{"scripts": `)
	out := f.add(t, "", Options{Client: "claude", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git"}) {
		t.Errorf("groups = %v", g)
	}
	if !strings.Contains(out, "The AI can now change files.\n") {
		t.Errorf("output:\n%s", out)
	}
}

func TestAccessNote(t *testing.T) {
	for groups, want := range map[string]string{
		"read":              "",
		"read,git_read":     "",
		"read,write,git":    "The AI can now change files.",
		"read,write,go":     "The AI can now change files and run this project's tests.",
		"read,python":       "The AI can now run this project's tests.",
		"read,write,git,js": "The AI can now change files and run this project's tests.",
	} {
		if got := accessNote(strings.Split(groups, ",")); got != want {
			t.Errorf("%s: %q, want %q", groups, got, want)
		}
	}
}
