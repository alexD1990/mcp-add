package mcpadd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

// The files mcp add keeps in a folder's .mcp/.
func mcpDir(dir string) string      { return filepath.Join(dir, ".mcp") }
func localConfig(dir string) string { return filepath.Join(dir, ".mcp", "config.json") }
func localScript(dir string) string { return filepath.Join(dir, ".mcp", "server.py") }
func oldScript(dir string) string   { return filepath.Join(dir, ".mcp", "server.py.old") }

// local is what a folder's .mcp/ holds.
type local struct {
	HasConfig bool     // .mcp/config.json exists
	V1        bool     // ... in the old format, written with a server.py
	Name      string   // server name, if the config says
	Groups    []string // tool groups (version 2)
	Python    string   // version 1: the Python it was set up with
	Script    string   // contents of .mcp/server.py, if there is one
	HasScript bool
}

// readLocal reads dir/.mcp/. Missing files are fine.
//
//	version 2: {"version": 2, "name": "repo", "groups": ["read", "write"]}
//	version 1: {"version": "1.0", "servers": {"repo": {"command": python, "args": [server.py]}}}
func readLocal(dir string) (local, error) {
	var l local
	data, err := os.ReadFile(localConfig(dir))
	switch {
	case err == nil:
		l.HasConfig = true
		var cfg struct {
			Name    string                     `json:"name"`
			Groups  *[]string                  `json:"groups"`
			Servers map[string]json.RawMessage `json:"servers"`
		}
		if len(strings.TrimSpace(string(data))) > 0 {
			if err := json.Unmarshal(data, &cfg); err != nil {
				return l, fmt.Errorf("could not read %s: %v", localConfig(dir), err)
			}
		}
		l.Name = cfg.Name
		if cfg.Groups != nil {
			l.Groups = *cfg.Groups
		} else {
			l.V1 = true
			for name, raw := range cfg.Servers {
				var s struct {
					Command string `json:"command"`
				}
				if json.Unmarshal(raw, &s) == nil && len(cfg.Servers) == 1 {
					l.Name, l.Python = name, s.Command
				}
			}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return l, err
	}
	if src, err := os.ReadFile(localScript(dir)); err == nil {
		l.Script, l.HasScript = string(src), true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return l, err
	}
	return l, nil
}

// SetUp reports whether the folder has a server: a version 2 config, or a
// server.py from an older mcp add.
func (l local) SetUp() bool { return (l.HasConfig && !l.V1) || l.HasScript }

// UsesPython reports whether the folder's server is still a server.py.
func (l local) UsesPython() bool { return l.HasScript && !(l.HasConfig && !l.V1) }

// ServedGroups are the tool groups `mcp serve` gives this folder.
func (l local) ServedGroups() []string {
	if l.HasConfig && !l.V1 {
		return l.Groups
	}
	g, _ := mcpserver.CompleteGroups(ParseTools(l.Script))
	return g
}

// writeLocal writes dir/.mcp/config.json in version 2.
func writeLocal(dir, name string, groups []string) error {
	if err := os.MkdirAll(mcpDir(dir), 0o755); err != nil {
		return fmt.Errorf("could not create .mcp directory: %w", err)
	}
	cfg := map[string]any{"version": 2, "name": name, "groups": sortGroups(groups)}
	if err := writeJSONAtomic(localConfig(dir), cfg); err != nil {
		return fmt.Errorf("could not write .mcp/config.json: %w", err)
	}
	return nil
}

// ── groups ───────────────────────────────────────────────────────────────────

// sortGroups puts groups in the usual order (read, git_read, write, git, go,
// python, js) without duplicates, normalizing away git_read when git is also
// present. Unknown groups go last.
func sortGroups(groups []string) []string {
	hasGit := slices.Contains(groups, "git")
	out := []string{}
	for _, g := range mcpserver.Groups {
		if g == "git_read" && hasGit {
			continue
		}
		if slices.Contains(groups, g) {
			out = append(out, g)
		}
	}
	for _, g := range groups {
		if g == "git_read" && hasGit {
			continue
		}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

func addGroups(groups []string, more ...string) []string {
	return sortGroups(append(slices.Clone(groups), more...))
}

// beyondRead reports whether groups give more than reading.
func beyondRead(groups []string) bool {
	for _, g := range groups {
		if g != "read" && g != "git_read" {
			return true
		}
	}
	return false
}

// groupTools lists the tools of each group, for status.
func groupTools(groups []string) []ToolGroup {
	var out []ToolGroup
	for _, g := range sortGroups(groups) {
		if tools := mcpserver.GroupTools(g); len(tools) > 0 {
			name := g
			if name == "git_read" {
				name = "git"
			}
			out = append(out, ToolGroup{name, tools})
		}
	}
	return out
}

// ── from Python ──────────────────────────────────────────────────────────────

type legacyKind int

const (
	legacyClean      legacyKind = iota // only whole built-in groups: upgrade
	legacyIncomplete                   // a built-in group with tools removed
	legacyCustom                       // tools that aren't built in
)

// classifyLegacy sorts a server.py by what the built-in server can take
// over. groups are its complete built-in groups; lost are the tools the
// built-in server would not have.
func classifyLegacy(serverPy string) (groups, lost []string, kind legacyKind) {
	groups, lost = mcpserver.CompleteGroups(ParseTools(serverPy))
	kind = legacyClean
	for _, t := range lost {
		if !mcpserver.IsLegacyTool(t) {
			return groups, lost, legacyCustom
		}
		kind = legacyIncomplete
	}
	return groups, lost, kind
}

// retireScript moves .mcp/server.py aside as server.py.old, so changes made
// to it by hand aren't lost, and removes Python's cache.
func retireScript(dir string) error {
	_ = os.Remove(oldScript(dir))
	if err := os.Rename(localScript(dir), oldScript(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(filepath.Join(mcpDir(dir), "__pycache__"))
}

// upgradeFolder switches a folder from server.py to the built-in server:
// writes config.json version 2 and retires server.py.
func upgradeFolder(dir, name string, groups []string) error {
	if err := writeLocal(dir, name, groups); err != nil {
		return err
	}
	return retireScript(dir)
}

// repointEntries makes every entry in the config at path that runs dir's
// server (old or new form) start `mcp serve dir` with exe. Returns how many
// it changed, and where the original config was saved, if it was (see
// writeClientConfig).
func repointEntries(c *Client, path, dir, exe string) (n int, backup string, err error) {
	cfg, err := readClientConfig(c, path)
	if err != nil {
		return 0, "", err
	}
	servers, _ := c.serversIn(cfg, path)
	for name, raw := range servers {
		if e, ours := parseEntry(name, raw); ours && e.isForHere(dir) {
			servers[name] = mergeEntry(raw, serveEntryFor(c, exe, dir, path))
			n++
		}
	}
	if n == 0 {
		return 0, "", nil
	}
	backup, err = writeClientConfig(c, path, cfg)
	return n, backup, err
}

// localName is the server name in dir/.mcp/config.json, or the folder name.
func localName(dir string) string {
	if l, err := readLocal(dir); err == nil && l.Name != "" {
		return l.Name
	}
	return filepath.Base(dir)
}
