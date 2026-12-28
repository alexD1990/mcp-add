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

// ourServers returns the entries made by mcp add / apm add, sorted by name.
func ourServers(c *Client, configPath string) ([]Entry, error) {
	cfg, err := readClientConfig(c, configPath)
	if err != nil {
		return nil, err
	}
	servers, err := c.serversIn(cfg, configPath)
	if err != nil {
		return nil, err
	}
	if servers == nil {
		return nil, nil
	}
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []Entry
	for _, n := range names {
		if e, ok := parseEntry(n, servers[n]); ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// removeEntries deletes the named servers from the config in one write.
// Returns where the original config was saved, if it was (see
// writeClientConfig).
func removeEntries(c *Client, configPath string, names []string) (backup string, err error) {
	if len(names) == 0 {
		return "", nil
	}
	cfg, err := readClientConfig(c, configPath)
	if err != nil {
		return "", err
	}
	servers, _ := c.serversIn(cfg, configPath)
	for _, n := range names {
		delete(servers, n)
	}
	return writeClientConfig(c, configPath, cfg)
}

// removeLocal deletes the files mcp add creates in dir/.mcp and then the
// folder itself if nothing else is in it. The user's own tools in tools.json
// are kept, but no longer approved. Reports whether .mcp/ is gone.
func removeLocal(dir string) (bool, error) {
	exists, err := checkMCPDir(dir)
	if err != nil {
		return false, err
	}
	if exists {
		if err := checkLocalFiles(dir, localConfig(dir), localScript(dir), oldScript(dir), customFile(dir)); err != nil {
			return false, err
		}
		for _, f := range []string{localConfig(dir), localScript(dir), oldScript(dir)} {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return false, err
			}
		}
	}
	if err := os.RemoveAll(filepath.Join(mcpDir(dir), "__pycache__")); err != nil {
		return false, err
	}
	if err := forgetCustom(dir); err != nil {
		return false, err
	}
	if err := forgetConfigApproval(dir); err != nil {
		return false, err
	}
	if err := os.Remove(mcpDir(dir)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		return false, nil // not empty: leave the user's other files alone
	}
	return true, nil
}

// onlyCustom reports whether a tools.json that is kept is all there is in
// dir/.mcp.
func onlyCustom(dir string) bool {
	entries, err := os.ReadDir(mcpDir(dir))
	return err == nil && len(entries) == 1 && entries[0].Name() == filepath.Base(customFile(dir)) && keepsCustom(dir)
}

func slashDir(p string) string { return p + string(filepath.Separator) }

// ── mcp remove ────────────────────────────────────────────────────────────────

// otherUsers names the installed apps (outside targets, or on the other side
// of WSL inside targets) that still run dir's server.
func otherUsers(targets []target, dir string) []string {
	var names []string
	seen := map[string]bool{}
	add := func(label string) {
		if !seen[label] {
			seen[label] = true
			names = append(names, label)
		}
	}
	for _, t := range targets {
		refs, err := ourServers(t.c, t.path)
		if err != nil {
			continue
		}
		for _, e := range refs {
			if e.Foreign() && e.isForAnySide(dir) {
				add(t.c.Name + " (" + e.Where() + ")")
				break
			}
		}
	}
	for _, t := range detected(Clients) {
		if inTargets(targets, t) {
			continue
		}
		refs, err := ourServers(t.c, t.path)
		if err != nil {
			continue
		}
		for _, e := range refs {
			if e.isForAnySide(dir) {
				add(t.c.Name)
				break
			}
		}
	}
	return names
}

// Remove unregisters dir's server from every app that has it and deletes
// dir/.mcp. Entries are matched by folder; --name also matches our entries
// by name. Foreign entries (on the other side of WSL) are left alone.
func Remove(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	targets, err := manageTargets(opts)
	if err != nil {
		return err
	}

	type found struct {
		t     target
		names []string
	}
	var finds []found
	for _, t := range targets {
		cfg, err := readClientConfig(t.c, t.path)
		if err != nil {
			return err
		}
		servers, _ := t.c.serversIn(cfg, t.path)
		var names []string
		for name, raw := range servers {
			e, ours := parseEntry(name, raw)
			if ours && !e.Foreign() && (e.isForHere(dir) || (opts.Name != "" && name == opts.Name)) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		if len(names) > 0 {
			finds = append(finds, found{t, names})
		}
	}
	// Apps left out by --client that still run this folder's server keep
	// it: then only the entries go, not .mcp/.
	users := otherUsers(targets, dir)
	local := dirExists(mcpDir(dir)) && len(users) == 0 && !onlyCustom(dir)

	if len(finds) == 0 && !local {
		u.Printf("Nothing to remove for %s\n", dir)
		return nil
	}

	u.Printf("\n%s\n", u.Bold("This will remove:"))
	for _, f := range finds {
		for _, n := range f.names {
			u.Printf("  - %s from %s\n", u.Bold(n), f.t.c.Name)
		}
	}
	if local {
		u.Printf("  - %s\n", localRemoval(dir))
	}
	if len(users) > 0 {
		u.Printf("  %s\n", u.Dim(".mcp/ is kept: "+strings.Join(users, " and ")+" still uses it."))
	}
	if !u.Confirm("Remove?", false) {
		return ErrAborted
	}

	for _, f := range finds {
		backup, err := removeEntries(f.t.c, f.t.path, f.names)
		if err != nil {
			return err
		}
		u.backupNote(f.t.c, backup)
	}
	if local {
		gone, err := removeLocal(dir)
		if err != nil {
			return err
		}
		if !gone {
			u.keptNote(dir)
		}
	} else if len(users) == 0 && dirExists(mcpDir(dir)) {
		if err := forgetCustom(dir); err != nil {
			return err
		}
	}
	u.Printf("\n%s Removed.\n", u.Green("✓"))
	for _, f := range finds {
		u.Printf("  %s to drop the server.\n", f.t.c.Reload)
	}
	return nil
}
