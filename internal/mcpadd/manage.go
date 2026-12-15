package mcpadd

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// entryRef is one server entry in the Claude Desktop config.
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

// Remove unregisters the server for dir from Claude Desktop and deletes
// dir/.mcp. Entries are matched by script path; --name also matches by name.
func Remove(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	cfgPath, err := configPath(opts.ConfigPath)
	if err != nil {
		return err
	}
	serverPy := filepath.Join(dir, ".mcp", "server.py")

	cfg, err := readConfig(cfgPath)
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
	local := dirExists(filepath.Join(dir, ".mcp"))

	if len(hits) == 0 && !local {
		u.Printf("Nothing to remove for %s\n", dir)
		return nil
	}

	u.Printf("\n%s\n", u.Bold("This will remove:"))
	for _, h := range hits {
		u.Printf("  - %s from Claude Desktop\n", u.Bold(h.name))
	}
	if local {
		u.Printf("  - %s\n", slashDir(filepath.Join(dir, ".mcp")))
	}
	if !u.Confirm("Remove?", false) {
		return ErrAborted
	}

	if err := removeEntries(cfgPath, hits); err != nil {
		return err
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
	if len(hits) > 0 {
		u.Printf("  Restart Claude Desktop to drop the server.\n")
	}
	return nil
}

// ── mcp status ────────────────────────────────────────────────────────────────

// scriptTools reads a server.py and returns its tools by group, or nil if
// the file can't be read.
func scriptTools(path string) []ToolGroup {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return GroupTools(ParseTools(string(data)))
}

// padRight pads s with spaces to width w (counted in runes).
func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(0, w-utf8.RuneCountInString(s)))
}

// wrapList joins items with ", " into lines no wider than width, breaking
// only between items. An item longer than width gets a line of its own.
func wrapList(items []string, width int) []string {
	var lines []string
	cur := ""
	for i, it := range items {
		if i < len(items)-1 {
			it += ","
		}
		switch {
		case cur == "":
			cur = it
		case utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(it) <= width:
			cur += " " + it
		default:
			lines = append(lines, cur)
			cur = it
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// Status lists the servers made by mcp add / apm add in Claude Desktop and
// flags those out of sync: registered but the script is gone, or a local
// .mcp/server.py in dir that Claude doesn't know about. Offers to clean up.
func Status(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	cfgPath, err := configPath(opts.ConfigPath)
	if err != nil {
		return err
	}
	refs, err := ourServers(cfgPath)
	if err != nil {
		return err
	}
	localPy := filepath.Join(dir, ".mcp", "server.py")

	// One row per server in Claude Desktop, plus this folder's .mcp/ if
	// Claude doesn't know about it.
	type row struct {
		name, path, problem string
		groups              []ToolGroup
		missing             bool // script gone: no tools to show
	}
	var rows []row
	var stale []entryRef
	localRegistered := false
	for _, r := range refs {
		if samePath(r.script, localPy) {
			localRegistered = true
		}
		if fileExists(r.script) {
			rows = append(rows, row{name: r.name, path: r.script, groups: scriptTools(r.script)})
			continue
		}
		stale = append(stale, r)
		rows = append(rows, row{name: r.name, path: r.script, problem: "script missing", missing: true})
	}
	orphan := fileExists(localPy) && !localRegistered
	if orphan {
		rows = append(rows, row{name: localName(dir), path: localPy, problem: "not registered in Claude Desktop", groups: scriptTools(localPy)})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].name < rows[j].name })

	u.Printf("\n%s  %s\n", u.Bold("Claude Desktop"), u.Dim("config: "+cfgPath))
	if len(rows) == 0 {
		u.Printf("\n  %s\n", u.Dim("(no servers from mcp add)"))
	} else {
		modes := make([]string, len(rows))
		nameW, modeW := len("Server"), len("Tools")
		var extra []string // groups behind "+", for the legend
		seen := map[string]bool{}
		for i, r := range rows {
			modes[i] = "-"
			if !r.missing {
				modes[i] = ServerMode(r.groups)
			}
			nameW = max(nameW, utf8.RuneCountInString(r.name))
			modeW = max(modeW, utf8.RuneCountInString(modes[i]))
			for _, g := range r.groups {
				if g.Name != "read" && g.Name != "write" && !seen[g.Name] {
					seen[g.Name] = true
					extra = append(extra, g.Name)
				}
			}
		}
		groupW, pathW := 0, 0
		for _, r := range rows {
			pathW = max(pathW, utf8.RuneCountInString(r.path))
			for _, g := range r.groups {
				groupW = max(groupW, len(g.Name))
			}
		}
		// -v: a line between servers, as wide as the table. Tool lists are
		// wrapped so they end where the line ends.
		sepW := 2 + nameW + 2 + modeW + 2 + pathW
		sep := u.Dim(strings.Repeat("─", sepW))
		toolIndent := strings.Repeat(" ", 6+groupW+2)
		toolW := max(20, 2+sepW-len(toolIndent))

		u.Printf("\n    %s  %s  %s\n", u.Dim(padRight("Server", nameW)), u.Dim(padRight("Tools", modeW)), u.Dim("Script"))
		for i, r := range rows {
			if opts.Verbose && i > 0 {
				u.Printf("  %s\n", sep)
			}
			mark := u.Green("✓")
			if r.problem != "" {
				mark = u.Red("✗")
			}
			u.Printf("  %s %s  %s  %s", mark, padRight(r.name, nameW), padRight(modes[i], modeW), u.Dim(r.path))
			if r.problem != "" {
				u.Printf("  %s", u.Yellow(r.problem))
			}
			u.Printf("\n")
			if opts.Verbose {
				for _, g := range r.groups {
					for j, line := range wrapList(g.Tools, toolW) {
						if j == 0 {
							u.Printf("      %s  %s\n", u.Dim(padRight(g.Name, groupW)), line)
						} else {
							u.Printf("%s%s\n", toolIndent, line)
						}
					}
				}
			}
		}
		if len(extra) > 0 && !opts.Verbose {
			u.Printf("\n  %s\n", u.Dim("+ = more tools ("+strings.Join(extra, ", ")+"). Run mcp status -v to see them."))
		}
	}

	if len(stale) == 0 && !orphan {
		u.Printf("\n%s All in sync.\n", u.Green("✓"))
		return nil
	}

	u.Printf("\n%s\n", u.Bold("Cleanup will remove:"))
	for _, s := range stale {
		u.Printf("  - %s from Claude Desktop\n", u.Bold(s.name))
	}
	if orphan {
		u.Printf("  - %s\n", slashDir(filepath.Join(dir, ".mcp")))
	}
	if !u.Confirm("Cleanup?", false) {
		return nil // just looking is fine; not an abort
	}

	if err := removeEntries(cfgPath, stale); err != nil {
		return err
	}
	if orphan {
		gone, err := removeLocal(dir)
		if err != nil {
			return err
		}
		if !gone {
			u.Warnf(".mcp/ still has other files in it, so it was kept.")
		}
	}
	u.Printf("\n%s Cleaned up.\n", u.Green("✓"))
	if len(stale) > 0 {
		u.Printf("  Restart Claude Desktop to drop the removed servers.\n")
	}
	return nil
}
