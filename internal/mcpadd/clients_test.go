package mcpadd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeHome points the home folder (and WSL's Windows homes) at an empty
// temp dir, so no real client config is found.
func fakeHome(t *testing.T) string {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	old := wslUsersGlob
	wslUsersGlob = filepath.Join(h, "no-wsl", "*")
	t.Cleanup(func() { wslUsersGlob = old })
	return h
}

func mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestParseClients(t *testing.T) {
	cases := []struct {
		in   string
		want string
		all  bool
		err  bool
	}{
		{"claude", "claude-desktop", false, false},
		{"antigravity", "antigravity", false, false},
		{"agy", "antigravity", false, false},
		{"opencode", "opencode", false, false},
		{"open-code", "opencode", false, false},
		{"Claude, antigravity", "claude-desktop antigravity", false, false},
		{"antigravity,claude,agy", "antigravity claude-desktop", false, false},
		{"opencode,claude", "opencode claude-desktop", false, false},
		{"all", "claude-desktop antigravity opencode", true, false},
		{"cursor", "", false, true},
		{" , ", "", false, true},
	}
	for _, c := range cases {
		got, all, err := ParseClients(c.in)
		if (err != nil) != c.err {
			t.Errorf("%q: err = %v", c.in, err)
			continue
		}
		var ids []string
		for _, cl := range got {
			ids = append(ids, cl.ID)
		}
		if strings.Join(ids, " ") != c.want || all != c.all {
			t.Errorf("%q: got %v all=%v, want %q all=%v", c.in, ids, all, c.want, c.all)
		}
	}
}

func TestSelectedConfigPathNeedsOneClient(t *testing.T) {
	if _, _, err := (Options{Client: "all", ConfigPath: "/x.json"}).selected(false); err == nil {
		t.Error("--client all with --config-path: want error")
	}
	cs, all, err := (Options{ConfigPath: "/x.json"}).selected(true)
	if err != nil || all || len(cs) != 1 || cs[0] != ClaudeDesktop {
		t.Errorf("--config-path alone: got %v %v %v, want Claude Desktop", cs, all, err)
	}
}

func TestAntigravityFind(t *testing.T) {
	h := fakeHome(t)
	shared := filepath.Join(h, ".gemini", "config", "mcp_config.json")
	legacy := filepath.Join(h, ".gemini", "antigravity", "mcp_config.json")

	if p, ok := Antigravity.Find(); ok {
		t.Fatalf("not installed: found %s", p)
	}

	// Installed but no config yet: create the shared one.
	mkdir(t, filepath.Join(h, ".gemini", "antigravity-ide"))
	if p, ok := Antigravity.Find(); !ok || p != shared {
		t.Errorf("installed: got %q %v, want %s", p, ok, shared)
	}

	// Only the pre-2.0 file exists: use it.
	mkdir(t, filepath.Dir(legacy))
	writeFile(t, legacy, `{"mcpServers":{}}`)
	if p, _ := Antigravity.Find(); p != legacy {
		t.Errorf("legacy: got %q, want %s", p, legacy)
	}

	// The shared file wins.
	mkdir(t, filepath.Dir(shared))
	writeFile(t, shared, `{"mcpServers":{}}`)
	if p, _ := Antigravity.Find(); p != shared {
		t.Errorf("shared: got %q, want %s", p, shared)
	}

	// Antigravity's folders don't make Claude Desktop show up.
	if p, ok := ClaudeDesktop.Find(); ok {
		t.Errorf("Claude Desktop found at %s", p)
	}
}

func TestClaudeFind(t *testing.T) {
	h := fakeHome(t)
	// An MSIX install, under a package name that isn't hard-coded anywhere.
	msix := filepath.Join(h, "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude")
	msixCfg := filepath.Join(msix, "claude_desktop_config.json")
	roamingCfg := filepath.Join(h, "AppData", "Roaming", "Claude", "claude_desktop_config.json")

	if p, ok := ClaudeDesktop.Find(); ok {
		t.Fatalf("not installed: found %s", p)
	}

	// Started once, no config yet: create it in the app's folder.
	mkdir(t, msix)
	if p, ok := ClaudeDesktop.Find(); !ok || p != msixCfg {
		t.Errorf("msix folder: got %q %v, want %s", p, ok, msixCfg)
	}
	if !ClaudeDesktop.usable(msixCfg) {
		t.Error("msix config path not usable")
	}

	writeFile(t, msixCfg, `{}`)
	if p, _ := ClaudeDesktop.Find(); p != msixCfg {
		t.Errorf("msix config: got %q, want %s", p, msixCfg)
	}

	// The MSIX install doesn't read a classic install's config, which stays
	// behind when the app is replaced.
	mkdir(t, filepath.Dir(roamingCfg))
	writeFile(t, roamingCfg, `{}`)
	if p, _ := ClaudeDesktop.Find(); p != msixCfg {
		t.Errorf("both: got %q, want %s", p, msixCfg)
	}
	if err := os.Remove(msixCfg); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(msix, "Preferences"), "")
	if p, _ := ClaudeDesktop.Find(); p != msixCfg {
		t.Errorf("msix in use without a config: got %q, want %s", p, msixCfg)
	}

	// Newer versions keep their data in Claude-Data. The folder can be there
	// and be empty while the old one is still in use.
	data := filepath.Join(h, "AppData", "Local", "Claude-Data")
	dataCfg := filepath.Join(data, "claude_pzs8sxrjxfjjc", "claude_desktop_config.json")
	mkdir(t, data)
	if p, _ := ClaudeDesktop.Find(); p != msixCfg {
		t.Errorf("empty Claude-Data: got %q, want %s", p, msixCfg)
	}
	mkdir(t, filepath.Dir(dataCfg))
	if p, _ := ClaudeDesktop.Find(); p != msixCfg {
		t.Errorf("empty package folder in Claude-Data: got %q, want %s", p, msixCfg)
	}
	writeFile(t, filepath.Join(filepath.Dir(dataCfg), "Preferences"), "")
	if p, _ := ClaudeDesktop.Find(); p != dataCfg {
		t.Errorf("Claude-Data in use: got %q, want %s", p, dataCfg)
	}

	// Only a classic install.
	h1 := fakeHome(t)
	roamingCfg = filepath.Join(h1, "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	mkdir(t, filepath.Dir(roamingCfg))
	writeFile(t, roamingCfg, `{}`)
	if p, _ := ClaudeDesktop.Find(); p != roamingCfg {
		t.Errorf("classic: got %q, want %s", p, roamingCfg)
	}

	// Other apps' package folders don't count.
	h2 := fakeHome(t)
	mkdir(t, filepath.Join(h2, "AppData", "Local", "Packages", "SomeClaudeTool", "LocalCache", "Roaming", "Claude"))
	if p, ok := ClaudeDesktop.Find(); ok {
		t.Errorf("matched another app's package: %s", p)
	}
}

func TestRegisterInNewClaudeConfig(t *testing.T) {
	h := fakeHome(t)
	msix := filepath.Join(h, "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude")
	mkdir(t, msix)
	p, err := configPath(ClaudeDesktop, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := testUI("").RegisterServer(ClaudeDesktop, p, "demo", "/r", serve("/b/mcp", "/r")); err != nil {
		t.Fatal(err)
	}
	if readJSON(t, filepath.Join(msix, "claude_desktop_config.json"))["mcpServers"].(map[string]any)["demo"] == nil {
		t.Error("entry not written to the new config")
	}
}

func TestSaveConfigPathKeepsOtherClients(t *testing.T) {
	h := fakeHome(t)
	settings := filepath.Join(h, ".mcp-add", "config.json")
	mkdir(t, filepath.Dir(settings))
	writeFile(t, settings, `{"config_path":"/old/claude.json","other":1}`)

	if err := saveConfigPath(Antigravity.ID, "/ag/mcp_config.json"); err != nil {
		t.Fatal(err)
	}
	got := readJSON(t, settings)
	paths := got["config_path"].(map[string]any)
	if paths["claude-desktop"] != "/old/claude.json" || paths["antigravity"] != "/ag/mcp_config.json" || got["other"] == nil {
		t.Errorf("settings: %v", got)
	}
	if p, ok := savedConfigPath(ClaudeDesktop.ID); !ok || p != "/old/claude.json" {
		t.Errorf("claude path: %q %v", p, ok)
	}
	if p, ok := savedConfigPath(Antigravity.ID); !ok || p != "/ag/mcp_config.json" {
		t.Errorf("antigravity path: %q %v", p, ok)
	}
}

func TestOldStringSettingIsClaudeOnly(t *testing.T) {
	h := fakeHome(t)
	settings := filepath.Join(h, ".mcp-add", "config.json")
	mkdir(t, filepath.Dir(settings))
	writeFile(t, settings, `{"config_path":"/old/claude.json"}`)
	if _, ok := savedConfigPath(Antigravity.ID); ok {
		t.Error("old string setting was used for Antigravity")
	}
}

// twoClients: Claude Desktop and Antigravity both installed in a fake home,
// with repo registered in both. Antigravity also has a stale entry and a
// remote server.
func twoClients(t *testing.T) (repo, claude, ag string) {
	t.Helper()
	setWSL(t, "")
	h := fakeHome(t)
	exe := fakeExe(t)
	repo = filepath.Join(h, "repo")
	mkdir(t, filepath.Join(repo, ".mcp"))
	writeFile(t, filepath.Join(repo, ".mcp", "config.json"), `{"version":2,"name":"repo","groups":["read"]}`)

	claude = filepath.Join(h, ".config", "Claude", "claude_desktop_config.json")
	ag = filepath.Join(h, ".gemini", "config", "mcp_config.json")
	mkdir(t, filepath.Dir(claude))
	mkdir(t, filepath.Dir(ag))
	writeConfig(t, claude, map[string]any{"repo": serve(exe, repo)})
	writeConfig(t, ag, map[string]any{
		"repo":   serve(exe, repo),
		"gone":   serve(exe, filepath.Join(h, "deleted")),
		"remote": map[string]any{"serverUrl": "https://example.com/mcp/"},
	})
	return repo, claude, ag
}

func TestStatusAcrossClients(t *testing.T) {
	repo, _, ag := twoClients(t)
	var out strings.Builder
	if err := Status(Options{Dir: repo}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"Claude Desktop  config:", "Antigravity  config:", "gone from Antigravity", "Cleaned up", "reload with /mcp"} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "This folder") {
		t.Errorf("registered folder shown as orphan:\n%s", s)
	}
	servers := serversIn(t, ag)
	if servers["gone"] != nil || servers["repo"] == nil || servers["remote"] == nil {
		t.Errorf("antigravity after cleanup: %v", servers)
	}
}

func TestStatusOrphanNamesAllClients(t *testing.T) {
	repo, claude, ag := twoClients(t)
	for _, p := range []string{claude, ag} {
		writeFile(t, p, `{"mcpServers":{}}`)
	}
	var out strings.Builder
	if err := Status(Options{Dir: repo}, NewUI(strings.NewReader("n\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not registered in Claude Desktop or Antigravity") {
		t.Errorf("orphan message:\n%s", out.String())
	}
}

func TestStatusOnlyOneClient(t *testing.T) {
	repo, _, _ := twoClients(t)
	var out strings.Builder
	if err := Status(Options{Dir: repo, Client: "claude"}, NewUI(strings.NewReader(""), &out, false)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Antigravity") {
		t.Errorf("--client claude showed Antigravity:\n%s", out.String())
	}
}

func TestRemoveFromAllClients(t *testing.T) {
	repo, claude, ag := twoClients(t)
	var out strings.Builder
	if err := Remove(Options{Dir: repo}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"repo from Claude Desktop", "repo from Antigravity"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output missing %q:\n%s", want, out.String())
		}
	}
	if serversIn(t, claude)["repo"] != nil {
		t.Error("repo still in Claude Desktop")
	}
	s := serversIn(t, ag)
	if s["repo"] != nil || s["gone"] == nil || s["remote"] == nil {
		t.Errorf("antigravity after remove: %v", s)
	}
	if dirExists(filepath.Join(repo, ".mcp")) {
		t.Error(".mcp/ not removed")
	}
}

func TestRemoveOneClientKeepsConfigUsedByOther(t *testing.T) {
	repo, claude, ag := twoClients(t)
	var out strings.Builder
	if err := Remove(Options{Dir: repo, Client: "antigravity"}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), ".mcp/ is kept: Claude Desktop still uses it.") {
		t.Errorf("output:\n%s", out.String())
	}
	if !fileExists(filepath.Join(repo, ".mcp", "config.json")) {
		t.Error(".mcp/config.json deleted while Claude Desktop still uses it")
	}
	if serversIn(t, ag)["repo"] != nil {
		t.Error("repo still in Antigravity")
	}
	if serversIn(t, claude)["repo"] == nil {
		t.Error("repo removed from Claude Desktop")
	}
}

func TestAddTargets(t *testing.T) {
	_, claude, ag := twoClients(t)
	u := testUI("")

	ts, err := u.addTargets(Options{Client: "claude"}, "")
	if err != nil || len(ts) != 1 || ts[0].c != ClaudeDesktop || ts[0].path != claude {
		t.Errorf("claude: %v %v", ts, err)
	}
	ts, err = u.addTargets(Options{Client: "antigravity"}, "")
	if err != nil || len(ts) != 1 || ts[0].path != ag {
		t.Errorf("antigravity: %v %v", ts, err)
	}
	ts, err = u.addTargets(Options{Client: "all"}, "")
	if err != nil || len(ts) != 2 {
		t.Errorf("all: %v %v", ts, err)
	}
}

func TestAddTargetsAsksWhenBothAreInstalled(t *testing.T) {
	_, claude, ag := twoClients(t)
	cases := []struct {
		input string
		yes   bool
		want  []string
	}{
		{"", false, []string{claude, ag}}, // Enter / EOF: both
		{"1\n", false, []string{claude, ag}},
		{"2\n", false, []string{claude}},
		{"3\n", false, []string{ag}},
		{"9\nx\n3\n", false, []string{ag}}, // bad answers are asked again
		{"", true, []string{claude, ag}},   // --yes: both
	}
	for _, c := range cases {
		var out strings.Builder
		u := NewUI(strings.NewReader(c.input), &out, c.yes)
		ts, err := u.addTargets(Options{}, "")
		if err != nil {
			t.Fatalf("%q: %v", c.input, err)
		}
		var got []string
		for _, tg := range ts {
			got = append(got, tg.path)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%q: got %v, want %v", c.input, got, c.want)
		}
		if !strings.Contains(out.String(), "Found Claude Desktop and Antigravity") || !strings.Contains(out.String(), "1) Both") {
			t.Errorf("%q: prompt:\n%s", c.input, out.String())
		}
	}
}

func TestAddTargetsUsesTheOnlyApp(t *testing.T) {
	h := fakeHome(t)
	mkdir(t, filepath.Join(h, ".gemini", "config"))
	var out strings.Builder
	ts, err := NewUI(strings.NewReader(""), &out, false).addTargets(Options{}, "")
	if err != nil || len(ts) != 1 || ts[0].c != Antigravity {
		t.Fatalf("got %v %v", ts, err)
	}
	if !strings.Contains(out.String(), "Adding to Antigravity (the only supported app found)") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestAddRefusesBroadFolders(t *testing.T) {
	h := fakeHome(t)
	for dir, want := range map[string]string{
		h:               "your home folder",
		filepath.Dir(h): "every user's home folder",
		filepath.VolumeName(h) + string(filepath.Separator): "the root of a drive",
	} {
		err := Run(Options{Dir: dir}, testUI("y\n"))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", dir, err, want)
		}
	}
	if dirExists(filepath.Join(h, ".mcp")) {
		t.Error(".mcp/ created in the home folder")
	}
}

func TestAddTargetsAllNeedsAClient(t *testing.T) {
	fakeHome(t)
	_, err := testUI("").addTargets(Options{Client: "all"}, "")
	if err == nil || !strings.Contains(err.Error(), "found neither Claude Desktop nor Antigravity") ||
		!strings.Contains(err.Error(), "Start the app at least once") {
		t.Errorf("want a helpful error when no client is installed, got %v", err)
	}
	_, err = manageTargets(Options{Client: "antigravity"})
	if err == nil || !strings.Contains(err.Error(), "Antigravity config not found") {
		t.Errorf("single client: got %v", err)
	}
}

func TestWSLMultiUserPicksMatchingUser(t *testing.T) {
	setWSL(t, "Ubuntu-22.04")
	h := fakeHome(t)
	users := filepath.Join(h, "win-users")
	old := wslUsersGlob
	wslUsersGlob = filepath.Join(users, "*")
	t.Cleanup(func() { wslUsersGlob = old })

	for _, name := range []string{"Public", "Default", "anna", "ole"} {
		cfg := filepath.Join(users, name, ".gemini", "config", "mcp_config.json")
		mkdir(t, filepath.Dir(cfg))
		writeFile(t, cfg, `{"mcpServers":{}}`)
	}
	t.Setenv("USER", "ole")
	got, ok := Antigravity.Find()
	want := filepath.Join(users, "ole", ".gemini", "config", "mcp_config.json")
	if !ok || got != want {
		t.Errorf("Find() = %q %v, want %q", got, ok, want)
	}

	// System folders are never chosen even if no user matches $USER.
	_ = os.RemoveAll(filepath.Join(users, "anna"))
	_ = os.RemoveAll(filepath.Join(users, "ole"))
	if p, ok := Antigravity.Find(); ok {
		t.Errorf("system user folders should be skipped, got %q", p)
	}
}

// Claude Desktop was replaced by its packaged version, and the old config
// with a server in it is still there.
func TestStatusServersInUnusedClaudeConfig(t *testing.T) {
	setWSL(t, "")
	h := fakeHome(t)
	exe := fakeExe(t)
	repo := filepath.Join(h, "repo")
	mkdir(t, repo)
	old := filepath.Join(h, "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	used := filepath.Join(h, "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json")
	for _, p := range []string{old, used} {
		mkdir(t, filepath.Dir(p))
	}
	writeConfig(t, old, map[string]any{"repo": serve(exe, repo), "other": map[string]any{"command": "x"}})
	writeConfig(t, used, map[string]any{})

	status := func(input string) string {
		t.Helper()
		var out strings.Builder
		if err := Status(Options{Dir: h}, NewUI(strings.NewReader(input), &out, false)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	out := status("") // no answer: nothing changes
	for _, want := range []string{"doesn't read this older config", old, "- repo", "--client claude"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "All in sync") || strings.Contains(out, "- other") {
		t.Errorf("output:\n%s", out)
	}
	if serversIn(t, old)["repo"] == nil {
		t.Error("removed without asking")
	}

	// mcp add writes to the config in use and leaves the old one alone.
	if err := Run(Options{Dir: repo}, testUI("")); err != nil {
		t.Fatal(err)
	}
	if serversIn(t, used)["repo"] == nil || serversIn(t, old)["repo"] == nil {
		t.Errorf("used %v, old %v", serversIn(t, used), serversIn(t, old))
	}
	if out := status(""); !strings.Contains(out, "All in sync") {
		t.Errorf("registered in the config in use:\n%s", out)
	}

	// Saying yes removes only ours, and only from the old config.
	writeConfig(t, used, map[string]any{})
	status("y\n")
	if s := serversIn(t, old); s["repo"] != nil || s["other"] == nil {
		t.Errorf("old config after yes: %v", s)
	}
}

func TestWSLFindsPackagedClaude(t *testing.T) {
	setWSL(t, "Ubuntu-22.04")
	fakeHome(t)
	users := t.TempDir()
	wslUsersGlob = filepath.Join(users, "*") // fakeHome restores it
	t.Setenv("USER", "alex")
	// The Windows user name differs from the one in WSL.
	old := filepath.Join(users, "alex1", "AppData", "Roaming", "Claude", "claude_desktop_config.json")
	used := filepath.Join(users, "alex1", "AppData", "Local", "Packages", "Claude_pzs8sxrjxfjjc", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json")
	mkdir(t, filepath.Join(users, "alex1", "AppData", "Local", "Claude-Data"))
	for _, p := range []string{old, used} {
		mkdir(t, filepath.Dir(p))
		writeFile(t, p, `{}`)
	}
	if got, _ := ClaudeDesktop.Find(); got != used {
		t.Errorf("got %q, want %q", got, used)
	}
	if got := ClaudeDesktop.unusedConfigs(used); len(got) != 1 || got[0] != old {
		t.Errorf("unused: %v", got)
	}
}
