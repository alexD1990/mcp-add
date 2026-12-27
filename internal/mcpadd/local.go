package mcpadd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	Python    string   // never read from .mcp/config.json; kept empty
	Script    string   // contents of .mcp/server.py, if there is one
	HasScript bool

	configData []byte // exact bytes of .mcp/config.json, for approval checks
}

const maxLocalFile = 64 << 10

// checkMCPDir checks dir/.mcp without following symlinks.
func checkMCPDir(dir string) (bool, error) {
	path := mcpDir(dir)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return true, fmt.Errorf("%s must not be a symlink", path)
	}
	if !fi.IsDir() {
		return true, fmt.Errorf("%s is not a directory", path)
	}
	return true, nil
}

// readLocalRegular reads path when it is a regular file, refusing symlinks and
// files over maxLocalFile.
func readLocalRegular(path string) ([]byte, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return nil, true, fmt.Errorf("%s must not be a symlink", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > maxLocalFile {
		return nil, true, fmt.Errorf("%s is over 64 KiB", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxLocalFile+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxLocalFile {
		return nil, true, fmt.Errorf("%s is over 64 KiB", path)
	}
	return data, true, nil
}

// checkLocalFiles refuses symlinks on the files mcp manages in dir/.mcp/.
func checkLocalFiles(dir string, paths ...string) error {
	for _, path := range paths {
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s must not be a symlink", path)
		}
	}
	return nil
}

// readLocal reads dir/.mcp/. Missing files are fine.
//
//	version 2: {"version": 2, "name": "repo", "groups": ["read", "write"]}
//	version 1: {"version": "1.0", "servers": {"repo": {"command": python, "args": [server.py]}}}
func readLocal(dir string) (local, error) {
	var l local
	if _, err := checkMCPDir(dir); err != nil {
		return l, err
	}
	data, hasConfig, err := readLocalRegular(localConfig(dir))
	if err != nil {
		return l, err
	}
	if hasConfig {
		l.HasConfig = true
		l.configData = data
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
		l.Name = stripControl(cfg.Name)
		if cfg.Groups != nil {
			l.Groups = *cfg.Groups
		} else {
			l.V1 = true
			if len(cfg.Servers) == 1 {
				for name := range cfg.Servers {
					// The old config named the Python command; never trust it.
					l.Name = stripControl(name)
				}
			}
		}
	}
	src, hasScript, err := readLocalRegular(localScript(dir))
	if err != nil {
		return l, err
	}
	if hasScript {
		l.Script, l.HasScript = string(src), true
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

// writeLocal writes dir/.mcp/config.json in version 2 and records the
// approved config outside the repository.
func writeLocal(dir, name string, groups []string) error {
	if _, err := checkMCPDir(dir); err != nil {
		return err
	}
	if err := checkLocalFiles(dir, localConfig(dir)); err != nil {
		return err
	}
	if err := os.MkdirAll(mcpDir(dir), 0o755); err != nil {
		return fmt.Errorf("could not create .mcp directory: %w", err)
	}
	if _, err := checkMCPDir(dir); err != nil {
		return err
	}
	if err := checkLocalFiles(dir, localConfig(dir)); err != nil {
		return err
	}
	cfg := map[string]any{"version": 2, "name": name, "groups": sortGroups(groups)}
	path := localConfig(dir)
	if err := writeJSONAtomicNoFollow(path, cfg); err != nil {
		return fmt.Errorf("could not write .mcp/config.json: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := setConfigApproval(dir, data); err != nil {
		return fmt.Errorf("could not record approval for .mcp/config.json: %w", err)
	}
	return nil
}

// filterReadOnly keeps only the read and git_read groups.
func filterReadOnly(groups []string) []string {
	out := []string{}
	for _, g := range groups {
		if (g == "read" || g == "git_read") && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

// configApproved reports whether the current .mcp/config.json bytes match the
// out-of-tree approval for dir.
func (l local) configApproved(dir string) bool {
	if !l.HasConfig || l.V1 {
		return false
	}
	ok, err := isConfigApproved(dir, l.configData)
	return err == nil && ok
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
	exists, err := checkMCPDir(dir)
	if err != nil {
		return err
	}
	if exists {
		if err := checkLocalFiles(dir, localScript(dir), oldScript(dir)); err != nil {
			return err
		}
		_ = os.Remove(oldScript(dir))
		if err := os.Rename(localScript(dir), oldScript(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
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
