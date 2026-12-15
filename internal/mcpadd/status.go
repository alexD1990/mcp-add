package mcpadd

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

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

// statusRow is one line in a status table.
type statusRow struct {
	name, path, problem string
	groups              []ToolGroup
	mode                string
}

// statusTable prints rows with shared column widths, so the tables of
// several clients line up.
type statusTable struct {
	u                           *UI
	verbose                     bool
	nameW, modeW, groupW, pathW int
}

func newStatusTable(u *UI, verbose bool, rows []statusRow) statusTable {
	t := statusTable{u: u, verbose: verbose, nameW: len("Server"), modeW: len("Tools")}
	for _, r := range rows {
		t.nameW = max(t.nameW, utf8.RuneCountInString(r.name))
		t.modeW = max(t.modeW, utf8.RuneCountInString(r.mode))
		t.pathW = max(t.pathW, utf8.RuneCountInString(r.path))
		for _, g := range r.groups {
			t.groupW = max(t.groupW, len(g.Name))
		}
	}
	return t
}

func (t statusTable) print(rows []statusRow) {
	u := t.u
	// -v: a line between servers, as wide as the table. Tool lists are
	// wrapped so they end where the line ends.
	sepW := 2 + t.nameW + 2 + t.modeW + 2 + t.pathW
	sep := u.Dim(strings.Repeat("─", sepW))
	toolIndent := strings.Repeat(" ", 6+t.groupW+2)
	toolW := max(20, 2+sepW-len(toolIndent))

	u.Printf("\n    %s  %s  %s\n", u.Dim(padRight("Server", t.nameW)), u.Dim(padRight("Tools", t.modeW)), u.Dim("Script"))
	for i, r := range rows {
		if t.verbose && i > 0 {
			u.Printf("  %s\n", sep)
		}
		mark := u.Green("✓")
		if r.problem != "" {
			mark = u.Red("✗")
		}
		u.Printf("  %s %s  %s  %s", mark, padRight(r.name, t.nameW), padRight(r.mode, t.modeW), u.Dim(r.path))
		if r.problem != "" {
			u.Printf("  %s", u.Yellow(r.problem))
		}
		u.Printf("\n")
		if t.verbose {
			for _, g := range r.groups {
				for j, line := range wrapList(g.Tools, toolW) {
					if j == 0 {
						u.Printf("      %s  %s\n", u.Dim(padRight(g.Name, t.groupW)), line)
					} else {
						u.Printf("%s%s\n", toolIndent, line)
					}
				}
			}
		}
	}
}

// Status lists the servers made by mcp add / apm add in each client
// (Claude Desktop, Antigravity) and flags those out of sync: registered but
// the script is gone, or a local .mcp/server.py in dir that no client knows
// about. Offers to clean up.
func Status(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	targets, err := manageTargets(opts)
	if err != nil {
		return err
	}
	localPy := filepath.Join(dir, ".mcp", "server.py")

	type section struct {
		t     target
		rows  []statusRow
		stale []entryRef
	}
	var sections []section
	var all []statusRow
	localRegistered := false
	for _, t := range targets {
		refs, err := ourServers(t.path)
		if err != nil {
			return err
		}
		s := section{t: t}
		for _, r := range refs {
			if samePath(r.script, localPy) {
				localRegistered = true
			}
			if fileExists(r.script) {
				g := scriptTools(r.script)
				s.rows = append(s.rows, statusRow{name: r.name, path: r.script, groups: g, mode: ServerMode(g)})
				continue
			}
			s.stale = append(s.stale, r)
			s.rows = append(s.rows, statusRow{name: r.name, path: r.script, problem: "script missing", mode: "-"})
		}
		sections = append(sections, s)
		all = append(all, s.rows...)
	}

	// This folder's .mcp/ when no client knows about it.
	var orphanRows []statusRow
	orphan := fileExists(localPy) && !localRegistered
	if orphan {
		g := scriptTools(localPy)
		orphanRows = []statusRow{{name: localName(dir), path: localPy, problem: "not registered in " + clientNames(targets), groups: g, mode: ServerMode(g)}}
		all = append(all, orphanRows...)
	}

	table := newStatusTable(u, opts.Verbose, all)
	for _, s := range sections {
		u.Printf("\n%s  %s\n", u.Bold(s.t.c.Name), u.Dim("config: "+s.t.path))
		if len(s.rows) == 0 {
			u.Printf("\n  %s\n", u.Dim("(no servers from mcp add)"))
			continue
		}
		table.print(s.rows)
	}
	if orphan {
		u.Printf("\n%s\n", u.Bold("This folder"))
		table.print(orphanRows)
	}

	// Legend for "+": the groups other than read and write, once.
	var extra []string
	seen := map[string]bool{}
	for _, r := range all {
		for _, g := range r.groups {
			if g.Name != "read" && g.Name != "write" && !seen[g.Name] {
				seen[g.Name] = true
				extra = append(extra, g.Name)
			}
		}
	}
	if len(extra) > 0 && !opts.Verbose {
		u.Printf("\n  %s\n", u.Dim("+ = more tools ("+strings.Join(extra, ", ")+"). Run mcp status -v to see them."))
	}

	nStale := 0
	for _, s := range sections {
		nStale += len(s.stale)
	}
	if nStale == 0 && !orphan {
		u.Printf("\n%s All in sync.\n", u.Green("✓"))
		return nil
	}

	u.Printf("\n%s\n", u.Bold("Cleanup will remove:"))
	for _, s := range sections {
		for _, r := range s.stale {
			u.Printf("  - %s from %s\n", u.Bold(r.name), s.t.c.Name)
		}
	}
	if orphan {
		u.Printf("  - %s\n", slashDir(filepath.Join(dir, ".mcp")))
	}
	if !u.Confirm("Cleanup?", false) {
		return nil // just looking is fine; not an abort
	}

	for _, s := range sections {
		if err := removeEntries(s.t.path, s.stale); err != nil {
			return err
		}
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
	for _, s := range sections {
		if len(s.stale) > 0 {
			u.Printf("  %s to drop the removed servers.\n", s.t.c.Reload)
		}
	}
	return nil
}
