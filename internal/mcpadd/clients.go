package mcpadd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// rootKey is the key that holds the servers in the classic client configs
// (Claude Desktop, Antigravity).
const rootKey = "mcpServers"

// entryStyle is the JSON shape a client uses for one server entry.
type entryStyle int

const (
	styleStandard entryStyle = iota // {"command": "...", "args": [...], "env": {...}}
	styleOpenCode                   // {"type": "local", "command": [...], "environment": {...}}
)

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// Client is an app that reads MCP servers from a JSON file with a top-level
// "mcpServers" object, where each server is {"command": ..., "args": [...]}.
type Client struct {
	ID       string // key in ~/.mcp-add/config.json, e.g. "claude-desktop"
	Name     string // shown to the user
	FileName string // config file name, for prompts and help
	Reload   string // what the user must do after the config changed

	// filePath is the keys leading to the object of servers in this client's
	// config. Empty means the classic top-level "mcpServers".
	filePath []string
	style    entryStyle
	jsonc    bool // accept // and /* */ comments and trailing commas

	// ownHomeFirst prefers the client in our own home folder to one on the
	// Windows side when we run inside WSL. For terminal apps, which often run
	// in WSL; the desktop apps run on Windows.
	ownHomeFirst bool

	// packageDirs are the config folders of a packaged (MSIX) install, most
	// preferred first, relative to the home folder and with glob patterns
	// allowed. One that has anything in it is used even when it has no config
	// yet and even when there is a config in files: the app doesn't read an
	// older install's config, which stays behind when it is replaced.
	packageDirs []string

	// files are config files relative to the home folder, most preferred
	// first; they may hold glob patterns. The first one that exists is used.
	files []string
	// installDirs (relative to home, may hold glob patterns) show that the
	// app has been started but has no MCP config yet. The config is then
	// created at newFile (relative to home), or, when newFile is empty, as
	// FileName inside the installDir that was found. No installDirs means
	// the config file must already exist.
	installDirs []string
	newFile     string
}

// msixClaude matches Claude Desktop's MSIX package folder. Its name depends
// on how it was installed (e.g. AnthropicPBC.Claude_p3wjhkq2mfxz8 or
// Claude_pzs8sxrjxfjjc), so it is matched by pattern.
var msixClaude = filepath.Join("AppData", "Local", "Packages", "*Claude_*", "LocalCache", "Roaming", "Claude")

// claudeData matches the folder where newer packaged versions of Claude
// Desktop keep their data instead, e.g. Claude-Data\claude_pzs8sxrjxfjjc.
var claudeData = filepath.Join("AppData", "Local", "Claude-Data", "*[Cc]laude_*")

var (
	ClaudeDesktop = &Client{
		ID:          "claude-desktop",
		Name:        "Claude Desktop",
		FileName:    "claude_desktop_config.json",
		Reload:      "Restart Claude Desktop",
		packageDirs: []string{claudeData, msixClaude},
		files: []string{
			filepath.Join("AppData", "Roaming", "Claude", "claude_desktop_config.json"),
			filepath.Join(claudeData, "claude_desktop_config.json"),
			filepath.Join(msixClaude, "claude_desktop_config.json"),
			filepath.Join("Library", "Application Support", "Claude", "claude_desktop_config.json"),
			filepath.Join(".config", "Claude", "claude_desktop_config.json"),
		},
		// Claude Desktop only writes its config once you open Settings →
		// Developer → Edit Config. Its data folder exists after the first
		// start, so the config can be created there.
		installDirs: []string{
			filepath.Join("AppData", "Roaming", "Claude"),
			msixClaude,
			filepath.Join("Library", "Application Support", "Claude"),
			filepath.Join(".config", "Claude"),
		},
	}

	// Antigravity 2.0, the Antigravity IDE and the Antigravity CLI share
	// ~/.gemini/config/mcp_config.json. Versions before 2.0 used
	// ~/.gemini/antigravity/mcp_config.json (now often a symlink to the
	// shared file; writes go through symlinks).
	Antigravity = &Client{
		ID:       "antigravity",
		Name:     "Antigravity",
		FileName: "mcp_config.json",
		Reload:   "Restart Antigravity (or reload with /mcp in the Antigravity CLI)",
		files: []string{
			filepath.Join(".gemini", "config", "mcp_config.json"),
			filepath.Join(".gemini", "antigravity", "mcp_config.json"),
		},
		newFile: filepath.Join(".gemini", "config", "mcp_config.json"),
		installDirs: []string{
			filepath.Join(".gemini", "config"),
			filepath.Join(".gemini", "antigravity"),
			filepath.Join(".gemini", "antigravity-ide"),
			filepath.Join(".gemini", "antigravity-cli"),
		},
	}

	// OpenCode reads its global config from ~/.config/opencode/opencode.json
	// (or .jsonc). Servers live under "mcp.servers"; each local server has
	// its executable and arguments in one "command" array.
	OpenCode = &Client{
		ID:       "opencode",
		Name:     "OpenCode",
		FileName: "opencode.json",
		// Closing OpenCode v2 leaves its background service running, and with
		// it the server as it was.
		Reload: "Restart OpenCode with `opencode service restart`",
		files: []string{
			filepath.Join(".config", "opencode", "opencode.json"),
			filepath.Join(".config", "opencode", "opencode.jsonc"),
		},
		newFile: filepath.Join(".config", "opencode", "opencode.json"),
		installDirs: []string{
			filepath.Join(".config", "opencode"),
		},
		filePath:     []string{"mcp", "servers"},
		style:        styleOpenCode,
		jsonc:        true,
		ownHomeFirst: true,
	}

	// Clients lists every supported client, in the order they are shown.
	Clients = []*Client{ClaudeDesktop, Antigravity, OpenCode}
)

// rootKeys returns the keys leading to the servers object in the config.
func (c *Client) rootKeys() []string {
	if c != nil && len(c.filePath) > 0 {
		return c.filePath
	}
	return []string{rootKey}
}

// serversIn returns the object holding servers in cfg, or nil when it does
// not exist yet. A non-object at any step is an error.
func (c *Client) serversIn(cfg map[string]any, configPath string) (map[string]any, error) {
	keys := c.rootKeys()
	cur := cfg
	for i, key := range keys {
		raw, ok := cur[key]
		if !ok || raw == nil {
			return nil, nil
		}
		m, ok := raw.(map[string]any)
		if !ok {
			label := strings.Join(keys[:i+1], ".")
			return nil, fmt.Errorf("'%s' in %s is not an object", label, configPath)
		}
		if i == len(keys)-1 {
			return m, nil
		}
		cur = m
	}
	return nil, nil
}

// serversForWrite returns the object holding servers in cfg, creating it
// (and any missing parents) when absent. A non-object is an error.
func (c *Client) serversForWrite(cfg map[string]any, configPath string) (map[string]any, error) {
	keys := c.rootKeys()
	cur := cfg
	for i, key := range keys {
		raw, ok := cur[key]
		if !ok || raw == nil {
			m := map[string]any{}
			cur[key] = m
			cur = m
			continue
		}
		m, ok := raw.(map[string]any)
		if !ok {
			label := strings.Join(keys[:i+1], ".")
			return nil, fmt.Errorf("'%s' in %s is not an object. Fix the config file first", label, configPath)
		}
		cur = m
	}
	return cur, nil
}

// ParseClients turns a --client value into clients. It takes a comma
// separated list of "claude", "antigravity" and "opencode" (with a few
// aliases), or "all". all reports whether "all" was given.
func ParseClients(s string) (clients []*Client, all bool, err error) {
	seen := map[*Client]bool{}
	add := func(c *Client) {
		if !seen[c] {
			seen[c] = true
			clients = append(clients, c)
		}
	}
	for _, part := range strings.Split(s, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "":
		case "all":
			return Clients, true, nil
		case "claude", "claude-desktop", "claude_desktop":
			add(ClaudeDesktop)
		case "antigravity", "agy", "google-antigravity":
			add(Antigravity)
		case "opencode", "open-code", "open_code":
			add(OpenCode)
		default:
			return nil, false, fmt.Errorf("unknown client %q (use claude, antigravity, opencode or all)", strings.TrimSpace(part))
		}
	}
	if len(clients) == 0 {
		return nil, false, fmt.Errorf("no client given (use claude, antigravity, opencode or all)")
	}
	return clients, false, nil
}

// joinNames joins names as "A", "A and B" or "A, B and C".
func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

// joinNamesOr joins names as "A", "A or B" or "A, B or C".
func joinNamesOr(names []string) string {
	if len(names) < 3 {
		return strings.Join(names, " or ")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// clientNames joins client names with "or": "Claude Desktop or Antigravity".
func clientNames(ts []target) string {
	names := make([]string, len(ts))
	for i, t := range ts {
		names[i] = t.c.Name
	}
	return joinNamesOr(names)
}

// ── finding the config ───────────────────────────────────────────────────────

// wslUsersGlob finds the Windows home folders from inside WSL. A variable so
// tests can point it somewhere empty.
var wslUsersGlob = "/mnt/c/Users/*"

var isWSL = sync.OnceValue(func() bool {
	data, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(data)), "microsoft")
})

// IsWSL reports whether we run inside Windows Subsystem for Linux.
func IsWSL() bool { return isWSL() }

func WSLDistro() string {
	return os.Getenv("WSL_DISTRO_NAME")
}

// wslMountRoot returns the prefix under which WSL mounts Windows drives
// (normally "/mnt/", or "/" when root = / is set in /etc/wsl.conf).
var wslMountRoot = sync.OnceValue(func() string {
	data, err := os.ReadFile("/proc/mounts")
	if err != nil {
		return "/mnt/"
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		src, mp, fstype := fields[0], fields[1], fields[2]
		if (fstype == "drvfs" || fstype == "9p") && (strings.EqualFold(src, `C:\`) || strings.EqualFold(src, "C:/")) {
			if strings.HasSuffix(mp, "/c") || mp == "/c" {
				prefix := strings.TrimSuffix(mp, "c")
				if !strings.HasSuffix(prefix, "/") {
					prefix += "/"
				}
				return prefix
			}
		}
	}
	return "/mnt/"
})

func isWSLMountPath(p string) bool {
	return strings.HasPrefix(p, wslMountRoot()) || strings.HasPrefix(p, "/mnt/")
}

func isSystemWindowsUser(dir string) bool {
	switch strings.ToLower(filepath.Base(dir)) {
	case "public", "default", "default user", "all users":
		return true
	}
	return false
}

// searchHomes lists the home folders to look in: inside WSL the Windows ones
// first (the desktop apps run on Windows), then our own.
func searchHomes() []string {
	var homes []string
	if IsWSL() {
		m, _ := filepath.Glob(wslUsersGlob)
		sort.Strings(m)
		user := os.Getenv("USER")
		var prioritized, rest []string
		for _, dir := range m {
			if isSystemWindowsUser(dir) {
				continue
			}
			if user != "" && strings.EqualFold(filepath.Base(dir), user) {
				prioritized = append(prioritized, dir)
			} else {
				rest = append(rest, dir)
			}
		}
		homes = append(homes, prioritized...)
		homes = append(homes, rest...)
	}
	if h := homeDir(); h != "" {
		homes = append(homes, h)
	}
	return homes
}

// expand returns home/rel, or the sorted matches when rel is a glob pattern.
func expand(home, rel string) []string {
	p := filepath.Join(home, rel)
	if !strings.ContainsAny(rel, "*?[") {
		return []string{p}
	}
	m, _ := filepath.Glob(p)
	sort.Strings(m)
	return m
}

// Find returns the client's config file: the first existing one, or, when
// the client has been started but has no config yet, where to create it.
func (c *Client) Find() (string, bool) {
	if h := homeDir(); c.ownHomeFirst && h != "" {
		// Both looks in our home come before any in the others: a client
		// that is installed here but has no config yet still wins.
		if p, ok := c.findIn([]string{h}); ok {
			return p, true
		}
	}
	return c.findIn(searchHomes())
}

func (c *Client) findIn(homes []string) (string, bool) {
	for _, h := range homes {
		if p, ok := c.findPackaged(h); ok {
			return p, true
		}
		for _, f := range c.files {
			for _, p := range expand(h, f) {
				if fileExists(p) {
					return p, true
				}
			}
		}
	}
	for _, h := range homes {
		for _, d := range c.installDirs {
			for _, p := range expand(h, d) {
				if !dirExists(p) {
					continue
				}
				if c.newFile != "" {
					return filepath.Join(h, c.newFile), true
				}
				return filepath.Join(p, c.FileName), true
			}
		}
	}
	return "", false
}

// findPackaged returns the config of a packaged install in home. Of several
// folders matching one pattern, one that has a config comes first.
func (c *Client) findPackaged(home string) (string, bool) {
	for _, d := range c.packageDirs {
		found := ""
		for _, dir := range expand(home, d) {
			p := filepath.Join(dir, c.FileName)
			if fileExists(p) {
				return p, true
			}
			// An empty folder isn't in use: Claude Desktop can make its new
			// folder and still keep its data in the old one.
			if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 && found == "" {
				found = p
			}
		}
		if found != "" {
			return found, true
		}
	}
	return "", false
}

// unusedConfigs returns the client's other config files next to the one at
// path, in the same home folder: ones the app doesn't read. Empty for clients
// without packageDirs, and when path is not the one Find picks.
func (c *Client) unusedConfigs(path string) []string {
	if len(c.packageDirs) == 0 {
		return nil
	}
	if p, ok := c.Find(); !ok || p != path {
		return nil
	}
	var out []string
	for _, h := range searchHomes() {
		if !strings.HasPrefix(path, h+string(filepath.Separator)) {
			continue
		}
		for _, f := range c.files {
			for _, p := range expand(h, f) {
				if p != path && fileExists(p) && !sameDir(p, path) {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

// FindConfig returns the first existing Claude Desktop config.
func FindConfig() (string, bool) { return ClaudeDesktop.Find() }

// checkedPaths lists where Find looked, for error messages.
func (c *Client) checkedPaths() []string {
	var paths []string
	h := homeDir()
	for _, f := range c.files {
		paths = append(paths, filepath.Join(h, f))
	}
	if IsWSL() {
		for _, f := range c.files {
			paths = append(paths, "(WSL) "+wslUsersGlob+"/"+filepath.ToSlash(f))
		}
	}
	return paths
}

// usable reports whether p can be used as this client's config: it exists,
// or the client may create it and its folder exists.
func (c *Client) usable(p string) bool {
	return fileExists(p) || (len(c.installDirs) > 0 && dirExists(filepath.Dir(p)))
}

// ── saved config path ─────────────────────────────────────────────────────────

// settingsPaths returns mcp-add's own settings file first, then the legacy
// arcmesh-pm one (read only) so a path saved by `apm` keeps working.
func settingsPaths() []string {
	h := homeDir()
	return []string{
		filepath.Join(h, ".mcp-add", "config.json"),
		filepath.Join(h, ".arcmesh-pm", "config.json"),
	}
}

// savedConfigPath returns the config path saved for client id. The settings
// hold {"config_path": {"<client id>": "<path>"}}; an older plain string
// means the Claude Desktop path.
func savedConfigPath(id string) (string, bool) {
	for _, p := range settingsPaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var saved map[string]any
		if json.Unmarshal(data, &saved) != nil {
			continue
		}
		switch v := saved["config_path"].(type) {
		case map[string]any:
			if s, ok := v[id].(string); ok && s != "" {
				return s, true
			}
		case string:
			if v != "" && id == ClaudeDesktop.ID {
				return v, true
			}
		}
	}
	return "", false
}

// saveConfigPath remembers path for client id in ~/.mcp-add/config.json,
// keeping the paths saved for other clients and any other settings.
func saveConfigPath(id, path string) error {
	file := settingsPaths()[0]
	settings, err := readConfig(file)
	if err != nil {
		settings = map[string]any{}
	}
	paths := map[string]any{}
	switch v := settings["config_path"].(type) {
	case map[string]any:
		paths = v
	case string:
		if v != "" {
			paths[ClaudeDesktop.ID] = v
		}
	}
	paths[id] = path
	settings["config_path"] = paths
	return writeJSONAtomic(file, settings)
}

// configPath finds the client's config without prompting:
// override → saved path → auto-detect.
func configPath(c *Client, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if p, ok := savedConfigPath(c.ID); ok && c.usable(p) {
		return p, nil
	}
	if p, ok := c.Find(); ok {
		return p, nil
	}
	return "", fmt.Errorf("%s config not found. Use --config-path", c.Name)
}

// ResolveConfigPath is configPath, but asks for the path when nothing is
// found and saves the answer for next time.
func (u *UI) ResolveConfigPath(c *Client, override string) (string, error) {
	if p, err := configPath(c, override); err == nil {
		return p, nil
	}
	u.Warnf("%s config not found. Checked:", c.Name)
	for _, p := range c.checkedPaths() {
		u.Printf("  - %s\n", p)
	}
	for {
		ans, ok := u.readLine(fmt.Sprintf("Enter path to %s for %s (empty to abort): ", c.FileName, c.Name))
		if !ok || ans == "" {
			return "", fmt.Errorf("no %s config path given. Use --config-path", c.Name)
		}
		if c.usable(ans) {
			if err := saveConfigPath(c.ID, ans); err != nil {
				u.Warnf("could not save config path: %v", err)
			}
			return ans, nil
		}
		u.Printf("%s File not found: %s\n", u.Red("Error:"), ans)
	}
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
