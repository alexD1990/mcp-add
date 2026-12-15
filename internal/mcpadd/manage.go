package mcpadd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// entryRef is one server entry in a client config.
type entryRef struct {
	name   string
	script string
}

// resolveDir returns dir as an absolute path to an existing directory (default: cwd).
func resolveDir(dir string) (string, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("could not determine working directory: %w", err)
		}
		dir = wd
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if !dirExists(dir) {
		return "", fmt.Errorf("not a directory: %s", dir)
	}
	return dir, nil
}

// ScriptPath returns the .mcp/server.py path an entry runs, if the entry was
// made by mcp add or apm add. It understands three shapes:
//
//	{"command": "/usr/bin/python3", "args": ["/repo/.mcp/server.py"]}
//	{"command": "wsl.exe", "args": [..., "-e", "/usr/bin/python3", "/repo/.mcp/server.py"]}
//	{"command": "wsl.exe", "args": [..., "bash", "-lc", "/usr/bin/python3 \"/repo/.mcp/server.py\""]}
func ScriptPath(entry any) (string, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return "", false
	}
	args, ok := m["args"].([]any)
	if !ok || len(args) == 0 {
		return "", false
	}
	s, ok := args[len(args)-1].(string)
	if !ok {
		return "", false
	}
	s = strings.TrimSpace(s)
	// apm's `bash -lc 'python "path"'` form: take the last quoted part.
	if len(s) > 1 && strings.HasSuffix(s, `"`) {
		if i := strings.LastIndex(s[:len(s)-1], `"`); i >= 0 {
			s = s[i+1 : len(s)-1]
		}
	}
	if !strings.HasSuffix(strings.ReplaceAll(s, `\`, "/"), "/.mcp/server.py") {
		return "", false
	}
	return s, true
}

func samePath(a, b string) bool { return filepath.Clean(a) == filepath.Clean(b) }

// ourServers returns the entries made by mcp add / apm add, sorted by name.
func ourServers(configPath string) ([]entryRef, error) {
	cfg, err := readConfig(configPath)
	if err != nil {
		return nil, err
	}
	raw, ok := cfg[rootKey]
	if !ok || raw == nil {
		return nil, nil
	}
	servers, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("'%s' in %s is not an object", rootKey, configPath)
	}
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []entryRef
	for _, n := range names {
		if script, ok := ScriptPath(servers[n]); ok {
			out = append(out, entryRef{n, script})
		}
	}
	return out, nil
}

// removeEntries deletes the named servers from the config in one write.
func removeEntries(configPath string, refs []entryRef) error {
	if len(refs) == 0 {
		return nil
	}
	cfg, err := readConfig(configPath)
	if err != nil {
		return err
	}
	servers, _ := cfg[rootKey].(map[string]any)
	for _, r := range refs {
		delete(servers, r.name)
	}
	return writeJSONAtomic(configPath, cfg)
}

// removeLocal deletes the files mcp add creates in dir/.mcp and then the
// folder itself if nothing else is in it. Reports whether .mcp/ is gone.
func removeLocal(dir string) (bool, error) {
	mcpDir := filepath.Join(dir, ".mcp")
	for _, f := range []string{"server.py", "config.json"} {
		if err := os.Remove(filepath.Join(mcpDir, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if err := os.RemoveAll(filepath.Join(mcpDir, "__pycache__")); err != nil {
		return false, err
	}
	if err := os.Remove(mcpDir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, nil // not empty: leave the user's other files alone
	}
	return true, nil
}

func slashDir(p string) string { return p + string(filepath.Separator) }

// localName is the server name in dir/.mcp/config.json, or the folder name.
func localName(dir string) string {
	if cfg, err := readConfig(filepath.Join(dir, ".mcp", "config.json")); err == nil {
		if servers, ok := cfg["servers"].(map[string]any); ok && len(servers) == 1 {
			for name := range servers {
				return name
			}
		}
	}
	return filepath.Base(dir)
}

// ── mcp remove ────────────────────────────────────────────────────────────────

// otherUsers names the installed apps outside targets whose config runs
// serverPy.
func otherUsers(targets []target, serverPy string) []string {
	in := map[*Client]bool{}
	for _, t := range targets {
		in[t.c] = true
	}
	var names []string
	for _, t := range detected(Clients) {
		if in[t.c] {
			continue
		}
		refs, err := ourServers(t.path)
		if err != nil {
			continue
		}
		for _, r := range refs {
			if samePath(r.script, serverPy) {
				names = append(names, t.c.Name)
				break
			}
		}
	}
	return names
}

// Remove unregisters the server for dir from every client that has it
// (Claude Desktop, Antigravity) and deletes dir/.mcp. Entries are matched
// by script path; --name also matches by name.
func Remove(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	targets, err := manageTargets(opts)
	if err != nil {
		return err
	}
	serverPy := filepath.Join(dir, ".mcp", "server.py")

	type found struct {
		t    target
		hits []entryRef
	}
	var finds []found
	for _, t := range targets {
		cfg, err := readConfig(t.path)
		if err != nil {
			return err
		}
		servers, _ := cfg[rootKey].(map[string]any)
		var hits []entryRef
		for name, e := range servers {
			script, ours := ScriptPath(e)
			if (ours && samePath(script, serverPy)) || (opts.Name != "" && name == opts.Name) {
				hits = append(hits, entryRef{name, script})
			}
		}
		sort.Slice(hits, func(i, j int) bool { return hits[i].name < hits[j].name })
		if len(hits) > 0 {
			finds = append(finds, found{t, hits})
		}
	}
	// Apps left out by --client that still run this folder's server keep
	// it: then only the entries go, not .mcp/.
	users := otherUsers(targets, serverPy)
	local := dirExists(filepath.Join(dir, ".mcp")) && len(users) == 0

	if len(finds) == 0 && !local {
		u.Printf("Nothing to remove for %s\n", dir)
		return nil
	}

	u.Printf("\n%s\n", u.Bold("This will remove:"))
	for _, f := range finds {
		for _, h := range f.hits {
			u.Printf("  - %s from %s\n", u.Bold(h.name), f.t.c.Name)
		}
	}
	if local {
		u.Printf("  - %s\n", slashDir(filepath.Join(dir, ".mcp")))
	}
	if len(users) > 0 {
		u.Printf("  %s\n", u.Dim(".mcp/ is kept: "+strings.Join(users, " and ")+" still uses it."))
	}
	if !u.Confirm("Remove?", false) {
		return ErrAborted
	}

	for _, f := range finds {
		if err := removeEntries(f.t.path, f.hits); err != nil {
			return err
		}
	}
	if local {
		gone, err := removeLocal(dir)
		if err != nil {
			return err
		}
		if !gone {
			u.Warnf(".mcp/ still has other files in it, so it was kept.")
		}
	}
	u.Printf("\n%s Removed.\n", u.Green("✓"))
	for _, f := range finds {
		u.Printf("  %s to drop the server.\n", f.t.c.Reload)
	}
	return nil
}
