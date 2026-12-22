package mcpadd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOpenCodeFind(t *testing.T) {
	h := fakeHome(t)
	cfg := filepath.Join(h, ".config", "opencode", "opencode.json")
	cfgC := filepath.Join(h, ".config", "opencode", "opencode.jsonc")

	if p, ok := OpenCode.Find(); ok {
		t.Fatalf("not installed: found %s", p)
	}
	mkdir(t, filepath.Dir(cfg))
	if p, ok := OpenCode.Find(); !ok || p != cfg {
		t.Errorf("installed without config: got %q %v, want %s", p, ok, cfg)
	}
	writeFile(t, cfgC, `{"mcp":{"servers":{}}}`)
	if p, _ := OpenCode.Find(); p != cfgC {
		t.Errorf("only jsonc: got %q, want %s", p, cfgC)
	}
	writeFile(t, cfg, `{"mcp":{"servers":{}}}`)
	if p, _ := OpenCode.Find(); p != cfg {
		t.Errorf("both files: got %q, want %s", p, cfg)
	}
}

type openCodeFixture struct {
	home, repo, cfg, exe string
}

func newOpenCodeFixture(t *testing.T) openCodeFixture {
	t.Helper()
	setWSL(t, "")
	h := fakeHome(t)
	f := openCodeFixture{
		home: h,
		repo: filepath.Join(h, "projects", "repo"),
		cfg:  filepath.Join(h, ".config", "opencode", "opencode.json"),
		exe:  fakeExe(t),
	}
	mkdir(t, f.repo)
	mkdir(t, filepath.Dir(f.cfg))
	writeFile(t, f.cfg, `{
  "$schema": "https://opencode.ai/config.json",
  "theme": "system",
  "mcp": {
    "timeout": {"startup": 10000},
    "servers": {
      "other": {"type": "remote", "url": "https://example.com/mcp"}
    }
  }
}`)
	return f
}

func (f openCodeFixture) add(t *testing.T, input string, opts Options) string {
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

func openCodeServers(t *testing.T, path string) map[string]any {
	t.Helper()
	cfg := readJSON(t, path)
	mcp, ok := cfg["mcp"].(map[string]any)
	if !ok {
		t.Fatalf("%s: no mcp object: %v", path, cfg)
	}
	servers, _ := mcp["servers"].(map[string]any)
	return servers
}

func TestOpenCodeAdd(t *testing.T) {
	f := newOpenCodeFixture(t)
	out := f.add(t, "", Options{}) // only OpenCode installed: no prompt

	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read"}) {
		t.Errorf("groups %v", g)
	}
	servers := openCodeServers(t, f.cfg)
	raw, ok := servers["repo"].(map[string]any)
	if !ok {
		t.Fatalf("repo not under mcp.servers: %v", servers)
	}
	if raw["type"] != "local" {
		t.Errorf("type = %v, want local", raw["type"])
	}
	cmd, _ := raw["command"].([]any)
	wantCmd := []any{f.exe, "serve", f.repo}
	if !slices.Equal(cmd, wantCmd) {
		t.Errorf("command = %v, want %v", cmd, wantCmd)
	}
	env, _ := raw["environment"].(map[string]any)
	if env["MCP_ADD"] != "1" {
		t.Errorf("environment = %v", raw["environment"])
	}
	for _, k := range []string{"args", "env"} {
		if _, has := raw[k]; has {
			t.Errorf("classic key %q written to OpenCode config: %v", k, raw)
		}
	}

	// Unrelated settings and servers are untouched.
	cfg := readJSON(t, f.cfg)
	if cfg["$schema"] != "https://opencode.ai/config.json" || cfg["theme"] != "system" {
		t.Errorf("other config lost: %v", cfg)
	}
	mcp := cfg["mcp"].(map[string]any)
	if mcp["timeout"] == nil || servers["other"] == nil {
		t.Errorf("other mcp content lost: %v", mcp)
	}
	e := openCodeEntryOf(t, f.cfg, "repo")
	if e.Kind != kindServe || e.Dir != f.repo || e.Command != f.exe {
		t.Errorf("entry = %+v", e)
	}
	for _, want := range []string{"Adding to OpenCode (the only supported app found)", "Restart OpenCode with `opencode service restart`", "Server:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

func TestOpenCodeAddAgainKeepsFieldsAndAddsGroups(t *testing.T) {
	f := newOpenCodeFixture(t)
	f.add(t, "", Options{Client: "opencode"})

	// Fields the app or user added must survive an update, including a
	// disabled server and extra environment variables.
	cfg := readJSON(t, f.cfg)
	entry := cfg["mcp"].(map[string]any)["servers"].(map[string]any)["repo"].(map[string]any)
	entry["disabled"] = true
	entry["cwd"] = "."
	entry["environment"].(map[string]any)["TOKEN"] = "x"
	writeJSONFromTest(t, f.cfg, cfg)

	out := f.add(t, "", Options{Client: "opencode", Write: true})
	if g := localGroups(t, f.repo); !slices.Equal(g, []string{"read", "write", "git"}) {
		t.Errorf("groups after -w: %v", g)
	}
	if strings.Contains(out, "Overwrite") {
		t.Errorf("asked to overwrite our own entry:\n%s", out)
	}
	got := openCodeServers(t, f.cfg)["repo"].(map[string]any)
	if got["disabled"] != true || got["cwd"] != "." || got["type"] != "local" {
		t.Errorf("entry fields lost: %v", got)
	}
	env := got["environment"].(map[string]any)
	if env["MCP_ADD"] != "1" || env["TOKEN"] != "x" {
		t.Errorf("environment = %v", env)
	}
	if e := openCodeEntryOf(t, f.cfg, "repo"); e.Command != f.exe {
		t.Errorf("command not updated: %+v", e)
	}
}

func TestOpenCodeAddPreservesLegacyMCPMembers(t *testing.T) {
	f := newOpenCodeFixture(t)
	cfg := readJSON(t, f.cfg)
	mcp := cfg["mcp"].(map[string]any)
	// OpenCode accepts V1-style members directly under mcp alongside V2.
	mcp["v1-server"] = map[string]any{
		"type":    "local",
		"command": []any{"/bin/echo", "v1"},
		"enabled": true,
	}
	writeJSONFromTest(t, f.cfg, cfg)

	f.add(t, "", Options{Client: "opencode"})
	got := readJSON(t, f.cfg)["mcp"].(map[string]any)
	v1, _ := got["v1-server"].(map[string]any)
	if v1 == nil || v1["enabled"] != true || got["timeout"] == nil {
		t.Errorf("other mcp members changed: %v", got)
	}
	if openCodeServers(t, f.cfg)["repo"] == nil {
		t.Error("repo missing from mcp.servers")
	}
}

func writeJSONFromTest(t *testing.T, path string, v any) {
	t.Helper()
	if err := writeJSONAtomic(path, v); err != nil {
		t.Fatal(err)
	}
}

func openCodeEntryOf(t *testing.T, path, name string) Entry {
	t.Helper()
	raw := openCodeServers(t, path)[name]
	e, ok := parseEntry(name, raw)
	if !ok {
		t.Fatalf("%s in %s is not ours: %v", name, path, raw)
	}
	return e
}

func TestOpenCodeJSONC(t *testing.T) {
	h := fakeHome(t)
	t.Setenv("HOME", h)
	exe := fakeExe(t)
	repo := filepath.Join(h, "repo")
	mkdir(t, repo)
	cfg := filepath.Join(h, ".config", "opencode", "opencode.jsonc")
	mkdir(t, filepath.Dir(cfg))
	writeFile(t, cfg, `// Global OpenCode settings
{
  "$schema": "https://opencode.ai/config.json",
  "theme": "system", // trailing comment
  "title": "a // b /* not a comment */",
  "mcp": {
    "servers": {
      /* keep this remote server */
      "docs": {
        "type": "remote",
        "url": "https://example.com/a//b",
      },
    },
  },
}
`)

	if p, err := configPath(OpenCode, ""); err != nil || p != cfg {
		t.Fatalf("configPath = %q %v, want %s", p, err, cfg)
	}
	var out strings.Builder
	if err := Run(Options{Dir: repo, Client: "opencode"}, NewUI(strings.NewReader(""), &out, false)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	got := readJSON(t, cfg)
	if got["title"] != "a // b /* not a comment */" || got["theme"] != "system" {
		t.Errorf("values changed: %v", got)
	}
	servers := openCodeServers(t, cfg)
	docs, _ := servers["docs"].(map[string]any)
	if docs == nil || docs["url"] != "https://example.com/a//b" {
		t.Errorf("remote server changed: %v", servers)
	}
	if e := openCodeEntryOf(t, cfg, "repo"); e.Kind != kindServe || e.Dir != repo || e.Command != exe {
		t.Errorf("entry = %+v", e)
	}
}

func TestStripJSONC(t *testing.T) {
	in := `{
  // line comment
  "a": "keep // this /* and this */ \" too",
  "b": 1, /* block
  comment */
  "c": [1, 2,],
}`
	want := map[string]any{"a": `keep // this /* and this */ " too`, "b": float64(1), "c": []any{float64(1), float64(2)}}
	var got map[string]any
	if err := json.Unmarshal(stripJSONC([]byte(in)), &got); err != nil {
		t.Fatalf("invalid output: %v\n%s", err, stripJSONC([]byte(in)))
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("got %s, want %s", gotJSON, wantJSON)
	}
	if err := json.Unmarshal(stripJSONC([]byte(`{ // oops`)), &got); err == nil {
		t.Error("unterminated JSONC should not parse")
	}
}

func TestOpenCodeWSLEntry(t *testing.T) {
	setWSL(t, "Ubuntu-22.04")
	entry := serveEntryFor(OpenCode, "/b/mcp", "/r", "/mnt/c/Users/me/.config/opencode/opencode.json")
	data, _ := json.Marshal(entry)
	want := `{"command":["wsl.exe","-d","Ubuntu-22.04","-e","/b/mcp","serve","/r"],"environment":{"MCP_ADD":"1"},"type":"local"}`
	if string(data) != want {
		t.Errorf("got  %s\nwant %s", data, want)
	}
	var back any
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	e, ok := parseEntry("r", back)
	if !ok || e.Kind != kindServe || e.Dir != "/r" || e.Command != "/b/mcp" || !e.WSL || e.Distro != "Ubuntu-22.04" {
		t.Errorf("parsed as %+v", e)
	}
}

func TestParseOpenCodeEntry(t *testing.T) {
	cases := []struct {
		name, entry string
		kind        entryKind
		dir, cmd    string
		ours        bool
	}{
		{"serve", `{"type":"local","command":["/b/mcp","serve","/r"],"environment":{"MCP_ADD":"1"}}`, kindServe, "/r", "/b/mcp", true},
		{"extra env", `{"type":"local","command":["/b/mcp","serve","/r"],"environment":{"MCP_ADD":"1","X":"y"},"disabled":true}`, kindServe, "/r", "/b/mcp", true},
		{"no marker", `{"type":"local","command":["/b/mcp","serve","/r"]}`, 0, "", "", false},
		{"legacy python", `{"type":"local","command":["/usr/bin/python3","/r/.mcp/server.py"]}`, kindLegacy, "/r", "/usr/bin/python3", true},
		{"remote", `{"type":"remote","url":"https://example.com/mcp"}`, 0, "", "", false},
		{"empty command", `{"type":"local","command":[]}`, 0, "", "", false},
	}
	for _, c := range cases {
		var raw any
		if err := json.Unmarshal([]byte(c.entry), &raw); err != nil {
			t.Fatal(err)
		}
		e, ours := parseEntry("x", raw)
		if ours != c.ours || e.Kind != c.kind || e.Dir != c.dir || e.Command != c.cmd {
			t.Errorf("%s: got %+v %v", c.name, e, ours)
		}
	}
}

func TestMergeOpenCodeEntry(t *testing.T) {
	old := map[string]any{
		"type":        "local",
		"command":     []any{"/old/mcp", "serve", "/r"},
		"environment": map[string]any{"MCP_ADD": "1", "TOKEN": "x"},
		"disabled":    true,
		"cwd":         ".",
	}
	got := mergeEntry(old, serveEntryFor(OpenCode, "/new/mcp", "/r", "/home/me/.config/opencode/opencode.json"))
	if got["disabled"] != true || got["cwd"] != "." || got["type"] != "local" {
		t.Errorf("fields lost: %v", got)
	}
	if env, _ := got["environment"].(map[string]any); env["TOKEN"] != "x" || env["MCP_ADD"] != "1" {
		t.Errorf("environment = %v", got["environment"])
	}
	if _, ok := got["args"]; ok {
		t.Errorf("classic args key present: %v", got)
	}

	// Switching to a server with its own Python tools drops our marker but
	// keeps other environment variables.
	back := mergeEntry(got, legacyEntryFor(OpenCode, "/usr/bin/python3", "/r/.mcp/server.py", "/home/me/.config/opencode/opencode.json"))
	env, _ := back["environment"].(map[string]any)
	if env[markerEnv] != nil || env["TOKEN"] != "x" || back["disabled"] != true {
		t.Errorf("after legacy switch: %v", back)
	}
	if cmd, _ := back["command"].([]any); len(cmd) != 2 || cmd[0] != "/usr/bin/python3" {
		t.Errorf("command = %v", back["command"])
	}
}

func TestOpenCodeRemoveAndStatus(t *testing.T) {
	f := newOpenCodeFixture(t)
	f.add(t, "", Options{Client: "opencode"})

	// A separate stale entry for a deleted folder, plus a manual server.
	cfg := readJSON(t, f.cfg)
	servers := cfg["mcp"].(map[string]any)["servers"].(map[string]any)
	servers["gone"] = serveEntryFor(OpenCode, f.exe, filepath.Join(f.home, "deleted"), f.cfg)
	writeJSONFromTest(t, f.cfg, cfg)

	var out strings.Builder
	if err := Status(Options{Dir: f.repo, Client: "opencode"}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"OpenCode  config:", "folder missing", "gone from OpenCode", "Cleaned up"} {
		if !strings.Contains(s, want) {
			t.Errorf("status output missing %q:\n%s", want, s)
		}
	}
	servers = openCodeServers(t, f.cfg)
	if servers["gone"] != nil || servers["repo"] == nil || servers["other"] == nil {
		t.Errorf("after cleanup: %v", servers)
	}

	var rm strings.Builder
	if err := Remove(Options{Dir: f.repo, Client: "opencode"}, NewUI(strings.NewReader("y\n"), &rm, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rm.String(), "repo from OpenCode") {
		t.Errorf("remove output:\n%s", rm.String())
	}
	servers = openCodeServers(t, f.cfg)
	if servers["repo"] != nil || servers["other"] == nil {
		t.Errorf("after remove: %v", servers)
	}
	if dirExists(filepath.Join(f.repo, ".mcp")) {
		t.Error(".mcp/ not removed")
	}
}

func TestOpenCodeStatusFixesMovedBinary(t *testing.T) {
	f := newOpenCodeFixture(t)
	f.add(t, "", Options{Client: "opencode"})
	cfg := readJSON(t, f.cfg)
	servers := cfg["mcp"].(map[string]any)["servers"].(map[string]any)
	entry := servers["repo"].(map[string]any)
	oldExe := filepath.Join(f.home, "old-bin", "mcp")
	entry["command"] = []any{oldExe, "serve", f.repo}
	entry["disabled"] = true
	entry["environment"].(map[string]any)["TOKEN"] = "x"
	writeJSONFromTest(t, f.cfg, cfg)

	var out strings.Builder
	if err := Status(Options{Dir: f.repo, Client: "opencode"}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "mcp not found at") || !strings.Contains(out.String(), "Fixed") {
		t.Errorf("status output:\n%s", out.String())
	}
	got := openCodeServers(t, f.cfg)["repo"].(map[string]any)
	cmd, _ := got["command"].([]any)
	if len(cmd) != 3 || cmd[0] != f.exe || cmd[1] != "serve" || cmd[2] != f.repo {
		t.Errorf("command after fix = %v", cmd)
	}
	env, _ := got["environment"].(map[string]any)
	if got["disabled"] != true || env["TOKEN"] != "x" || env["MCP_ADD"] != "1" {
		t.Errorf("fields lost: %v", got)
	}
}

func TestAddToClaudeAndOpenCode(t *testing.T) {
	setWSL(t, "")
	h := fakeHome(t)
	exe := fakeExe(t)
	repo := filepath.Join(h, "repo")
	claudeCfg := filepath.Join(h, ".config", "Claude", "claude_desktop_config.json")
	openCfg := filepath.Join(h, ".config", "opencode", "opencode.json")
	for _, d := range []string{repo, filepath.Dir(claudeCfg), filepath.Dir(openCfg)} {
		mkdir(t, d)
	}
	writeConfig(t, claudeCfg, map[string]any{})
	writeFile(t, openCfg, `{}`)

	var out strings.Builder
	if err := Run(Options{Dir: repo, Client: "claude,opencode"}, NewUI(strings.NewReader(""), &out, false)); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	ce := entryOf(t, claudeCfg, "repo")
	if ce.Kind != kindServe || ce.Command != exe || ce.Dir != repo {
		t.Errorf("claude entry = %+v", ce)
	}
	if serversIn(t, claudeCfg)["repo"] == nil {
		t.Error("claude entry not under mcpServers")
	}
	servers := openCodeServers(t, openCfg)
	raw, _ := servers["repo"].(map[string]any)
	if raw == nil || raw["type"] != "local" {
		t.Fatalf("opencode entry = %v", servers)
	}
	oe, ok := parseEntry("repo", raw)
	if !ok || oe.Kind != kindServe || oe.Command != exe || oe.Dir != repo {
		t.Errorf("opencode entry = %+v %v", oe, ok)
	}
	// The classic config must not have been changed to OpenCode's shape.
	claudeRaw := serversIn(t, claudeCfg)["repo"].(map[string]any)
	if _, has := claudeRaw["type"]; has {
		t.Errorf("claude entry got OpenCode fields: %v", claudeRaw)
	}
	if _, err := os.Stat(openCfg); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCodeInWSLPrefersOwnHome(t *testing.T) {
	const (
		none = iota
		folder
		config
	)
	for _, c := range []struct {
		name         string
		wsl, windows int
		want         string // "wsl", "windows" or ""
	}{
		{"config on both sides", config, config, "wsl"},
		{"only in WSL", config, none, "wsl"},
		{"only on Windows", none, config, "windows"},
		{"installed in WSL, config on Windows", folder, config, "wsl"},
		{"only installed on Windows", none, folder, "windows"},
		{"nowhere", none, none, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			setWSL(t, "Ubuntu-22.04")
			home := fakeHome(t)
			users := t.TempDir()
			wslUsersGlob = filepath.Join(users, "*") // fakeHome restores it
			t.Setenv("USER", "me")

			paths := map[string]string{
				"wsl":     filepath.Join(home, ".config", "opencode", "opencode.json"),
				"windows": filepath.Join(users, "me", ".config", "opencode", "opencode.json"),
				"":        "",
			}
			for side, state := range map[string]int{"wsl": c.wsl, "windows": c.windows} {
				if state >= folder {
					mkdir(t, filepath.Dir(paths[side]))
				}
				if state == config {
					writeFile(t, paths[side], `{}`)
				}
			}
			if got, ok := OpenCode.Find(); got != paths[c.want] || ok != (c.want != "") {
				t.Errorf("Find() = %q %v, want %q", got, ok, paths[c.want])
			}
		})
	}
}

func TestDesktopAppsInWSLStillPreferWindows(t *testing.T) {
	setWSL(t, "Ubuntu-22.04")
	home := fakeHome(t)
	users := t.TempDir()
	wslUsersGlob = filepath.Join(users, "*")
	for client, rel := range map[*Client][2]string{
		ClaudeDesktop: {".config/Claude", "AppData/Roaming/Claude"},
		Antigravity:   {".gemini/config", ".gemini/config"},
	} {
		own := filepath.Join(home, filepath.FromSlash(rel[0]), client.FileName)
		win := filepath.Join(users, "me", filepath.FromSlash(rel[1]), client.FileName)
		for _, p := range []string{own, win} {
			mkdir(t, filepath.Dir(p))
			writeFile(t, p, `{}`)
		}
		if got, _ := client.Find(); got != win {
			t.Errorf("%s: Find() = %q, want %q", client.Name, got, win)
		}
	}
}

func TestOpenCodeInWSLStartsServerDirectly(t *testing.T) {
	setWSL(t, "Ubuntu-22.04")
	home := fakeHome(t)
	users := t.TempDir()
	wslUsersGlob = filepath.Join(users, "*")
	exe := fakeExe(t)
	repo := filepath.Join(home, "repo")
	mkdir(t, repo)
	own := filepath.Join(home, ".config", "opencode", "opencode.json")
	win := filepath.Join(users, "me", ".config", "opencode", "opencode.json")
	for _, p := range []string{own, win} {
		mkdir(t, filepath.Dir(p))
		writeFile(t, p, `{}`)
	}
	if err := Run(Options{Dir: repo, Client: "opencode"}, testUI("")); err != nil {
		t.Fatal(err)
	}
	raw, _ := openCodeServers(t, own)["repo"].(map[string]any)
	cmd, _ := raw["command"].([]any)
	if !slices.Equal(cmd, []any{exe, "serve", repo}) {
		t.Errorf("command = %v", cmd)
	}
	if got := readText(t, win); got != `{}` {
		t.Errorf("the Windows config was changed: %s", got)
	}

	// --config-path still picks the one on Windows.
	if err := Run(Options{Dir: repo, Client: "opencode", ConfigPath: win}, testUI("")); err != nil {
		t.Fatal(err)
	}
	if openCodeServers(t, win)["repo"] == nil {
		t.Error("--config-path was ignored")
	}
}
