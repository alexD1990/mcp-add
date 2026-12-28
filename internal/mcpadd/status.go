package mcpadd

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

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
	name, path string
	problem    string // something wrong: shown with ✗
	note       string // worth knowing, not wrong: Python, another system
	foreign    bool   // runs in another system (WSL or Windows); not checked
	groups     []ToolGroup
	mode       string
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

	u.Printf("\n    %s  %s  %s\n", u.Dim(padRight("Server", t.nameW)), u.Dim(padRight("Tools", t.modeW)), u.Dim("Folder"))
	for i, r := range rows {
		if t.verbose && i > 0 {
			u.Printf("  %s\n", sep)
		}
		mark := u.Green("✓")
		switch {
		case r.problem != "":
			mark = u.Red("✗")
		case r.foreign:
			mark = u.Dim("·")
		}
		path := r.path
		if r.problem != "" || r.note != "" {
			path = padRight(path, t.pathW) // so problems and notes line up
		}
		u.Printf("  %s %s  %s  %s", mark, padRight(r.name, t.nameW), padRight(r.mode, t.modeW), u.Dim(path))
		if r.problem != "" {
			u.Printf("  %s", u.Yellow(r.problem))
		}
		if r.note != "" {
			u.Printf("  %s", u.Dim(r.note))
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

// statusEntry checks one of our entries and returns its row. stale means
// the entry can only be removed; moved means its mcp binary is gone; old
// means it runs a server.py that the built-in server can take over.
func statusEntry(e Entry) (row statusRow, stale, moved, old bool) {
	row = statusRow{name: stripControl(e.Name), path: e.Dir, mode: "-"}
	if e.Foreign() {
		row.foreign, row.note = true, "("+e.Where()+")"
		return row, false, false, false
	}
	switch e.Kind {
	case kindLegacy:
		src, err := os.ReadFile(e.Script)
		if err != nil {
			row.problem = "script missing"
			return row, true, false, false
		}
		row.groups = GroupTools(ParseTools(string(src)))
		row.mode = ServerMode(row.groups)
		switch _, _, kind := classifyLegacy(string(src)); kind {
		case legacyClean:
			row.note = "Python (old)"
			return row, false, false, true
		case legacyIncomplete:
			row.note = "Python, partial tool group"
		default:
			row.note = "Python, has tools of its own"
		}
		return row, false, false, false
	case kindServe:
		if !dirExists(e.Dir) {
			row.problem = "folder missing"
			return row, true, false, false
		}
		l, err := readLocal(e.Dir)
		if err != nil || !l.SetUp() {
			row.problem = "not set up (no .mcp/config.json)"
			return row, true, false, false
		}
		groups := l.ServedGroups()
		var notes []string
		if beyondRead(groups) && !l.configApproved(e.Dir) {
			groups = filterReadOnly(groups)
			notes = append(notes, "write tools not approved (run mcp add -w)")
		}
		row.groups = groupTools(groups)
		custom, note := customStatus(e.Dir)
		if len(custom) > 0 {
			row.groups = append(row.groups, ToolGroup{mcpserver.CustomGroup, custom})
		}
		if note != "" {
			notes = append(notes, note)
		}
		row.note = strings.Join(notes, "; ")
		row.mode = ServerMode(row.groups)
		if e.Command != "" && !fileExists(e.Command) {
			row.problem = "mcp not found at " + e.Command
			return row, false, true, false
		}
	}
	return row, false, false, false
}

// leftBehind tells about our servers in a config that t's app doesn't read
// (see Client.unusedConfigs) and that are missing from the one it does, and
// offers to remove them. Reports whether there were any.
func (u *UI) leftBehind(t target) (bool, error) {
	unused := t.c.unusedConfigs(t.path)
	if len(unused) == 0 {
		return false, nil
	}
	used, err := ourServers(t.c, t.path)
	if err != nil {
		return false, err
	}
	found := false
	for _, path := range unused {
		refs, err := ourServers(t.c, path)
		if err != nil {
			continue // not a file we could have written to
		}
		var names []string
		for _, e := range refs {
			registered := slices.ContainsFunc(used, func(o Entry) bool { return o.Dir == e.Dir && o.Name == e.Name })
			if !registered {
				names = append(names, e.Name)
			}
		}
		if len(names) == 0 {
			continue
		}
		found = true
		u.Warnf("%s doesn't read this older config, so these servers don't show up in it:\n   %s", t.c.Name, path)
		for _, n := range names {
			u.Printf("  - %s\n", u.Bold(n))
		}
		u.Printf("  To use one, run mcp add in its folder with --client %s.\n", strings.TrimSuffix(t.c.ID, "-desktop"))
		if u.Confirm("Remove them from the older config?", false) {
			backup, err := removeEntries(t.c, path, names)
			if err != nil {
				return true, err
			}
			u.backupNote(t.c, backup)
			u.Printf("%s Removed.\n", u.Green("✓"))
		}
	}
	return found, nil
}

// Status lists the servers made by mcp add (and apm add) in each app,
// flags those that are out of sync, and offers to clean up, to point
// servers at this mcp when the one they start has moved, and to switch old
// Python servers to the built-in one.
func Status(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	targets, err := manageTargets(opts)
	if err != nil {
		return err
	}

	type section struct {
		t     target
		rows  []statusRow
		stale []string // names
		moved []Entry
	}
	var sections []section
	var all []statusRow
	type legacyUpgrade struct {
		name   string
		groups []string
	}
	old := map[string]legacyUpgrade{} // folder → server name and groups, for servers still on Python
	localRegistered := false
	for _, t := range targets {
		refs, err := ourServers(t.c, t.path)
		if err != nil {
			return err
		}
		s := section{t: t}
		for _, e := range refs {
			if e.isForAnySide(dir) {
				localRegistered = true
			}
			row, stale, moved, isOld := statusEntry(e)
			s.rows = append(s.rows, row)
			if stale {
				s.stale = append(s.stale, e.Name)
			}
			if moved {
				s.moved = append(s.moved, e)
			}
			if isOld {
				name := stripControl(e.Name)
				if l, err := readLocal(e.Dir); err == nil && l.Name != "" {
					name = l.Name
				} else if name == "" {
					name = localName(e.Dir)
				}
				// Groups come only from the inspected server.py, never from an
				// unverified .mcp/config.json.
				var groups []string
				if src, err := os.ReadFile(e.Script); err == nil {
					groups, _ = mcpserver.CompleteGroups(ParseTools(string(src)))
				}
				old[e.Dir] = legacyUpgrade{name: name, groups: groups}
			}
		}
		sections = append(sections, s)
		all = append(all, s.rows...)
	}

	// This folder's .mcp/ when no app knows about it.
	var orphanRows []statusRow
	l, _ := readLocal(dir)
	orphan := l.SetUp() && !localRegistered
	if orphan {
		g := groupTools(l.ServedGroups())
		if l.UsesPython() {
			g = GroupTools(ParseTools(l.Script))
		}
		orphanRows = []statusRow{{name: localName(dir), path: dir, problem: "not registered in " + clientNames(targets), groups: g, mode: ServerMode(g)}}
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
	legend := false
	if len(extra) > 0 && !opts.Verbose {
		u.Printf("\n  %s\n", u.Dim("+ = more tools ("+strings.Join(extra, ", ")+"). Run mcp status -v to see them."))
		legend = true
	}
	for _, r := range all {
		if r.foreign {
			if !legend {
				u.Printf("\n")
			}
			u.Printf("  %s\n", u.Dim("· = runs in another system (WSL or Windows); check it from there."))
			break
		}
	}

	nStale, nMoved := 0, 0
	for _, s := range sections {
		nStale += len(s.stale)
		nMoved += len(s.moved)
	}
	leftBehind := false
	for _, s := range sections {
		found, err := u.leftBehind(s.t)
		if err != nil {
			return err
		}
		leftBehind = leftBehind || found
	}
	if nStale == 0 && !orphan && nMoved == 0 && len(old) == 0 {
		if leftBehind {
			return nil
		}
		u.Printf("\n%s All in sync.\n", u.Green("✓"))
		return nil
	}
	changed := map[*Client]bool{}

	// 1. Clean up what can't work anymore.
	if nStale > 0 || orphan {
		u.Printf("\n%s\n", u.Bold("Cleanup will remove:"))
		for _, s := range sections {
			for _, n := range s.stale {
				u.Printf("  - %s from %s\n", u.Bold(n), s.t.c.Name)
			}
		}
		if orphan {
			u.Printf("  - %s\n", localRemoval(dir))
		}
		if u.Confirm("Cleanup?", false) {
			for _, s := range sections {
				backup, err := removeEntries(s.t.c, s.t.path, s.stale)
				if err != nil {
					return err
				}
				u.backupNote(s.t.c, backup)
				if len(s.stale) > 0 {
					changed[s.t.c] = true
				}
			}
			if orphan {
				gone, err := removeLocal(dir)
				if err != nil {
					return err
				}
				if !gone {
					u.keptNote(dir)
				}
			}
			u.Printf("%s Cleaned up.\n", u.Green("✓"))
		}
	}

	var exe string
	if nMoved > 0 || len(old) > 0 {
		if exe, err = executable(); err != nil {
			u.Warnf("%v", err)
			nMoved, old = 0, nil
		}
	}

	// 2. Servers that start an mcp that isn't there anymore.
	if nMoved > 0 {
		u.Printf("\n%s\n", u.Bold("These servers start an mcp that isn't there anymore:"))
		for _, s := range sections {
			for _, e := range s.moved {
				u.Printf("  - %s in %s\n", u.Bold(e.Name), s.t.c.Name)
			}
		}
		if u.Confirm("Point them to "+exe+"?", false) {
			for _, s := range sections {
				for _, e := range s.moved {
					_, backup, err := repointEntries(s.t.c, s.t.path, e.Dir, exe)
					if err != nil {
						return err
					}
					u.backupNote(s.t.c, backup)
					changed[s.t.c] = true
				}
			}
			u.Printf("%s Fixed.\n", u.Green("✓"))
		}
	}

	// 3. Servers still on Python that the built-in server can take over.
	if len(old) > 0 {
		dirs := make([]string, 0, len(old))
		for d := range old {
			dirs = append(dirs, d)
		}
		sort.Strings(dirs)
		u.Printf("\n%s\n", u.Bold("These servers still run .mcp/server.py with Python. The built-in server has\nthe same tools and needs no Python:"))
		for _, d := range dirs {
			u.Printf("  - %s  %s\n", u.Bold(old[d].name), u.Dim(d))
		}
		if u.Confirm("Switch them to the built-in server?", false) {
			// Update both selected sections and any other installed apps that
			// ran the retired server.py, deduplicated by config path.
			allTargets := make([]target, 0, len(sections)+len(Clients))
			seenPath := map[string]bool{}
			for _, s := range sections {
				if !seenPath[s.t.path] {
					seenPath[s.t.path] = true
					allTargets = append(allTargets, s.t)
				}
			}
			for _, t := range detected(Clients) {
				if !seenPath[t.path] {
					seenPath[t.path] = true
					allTargets = append(allTargets, t)
				}
			}
			for _, d := range dirs {
				if err := upgradeFolder(d, old[d].name, old[d].groups); err != nil {
					return fmt.Errorf("%s: %w", d, err)
				}
				for _, t := range allTargets {
					n, backup, err := repointEntries(t.c, t.path, d, exe)
					if err != nil {
						return err
					}
					u.backupNote(t.c, backup)
					if n > 0 {
						changed[t.c] = true
					}
				}
			}
			u.Printf("%s Switched. The old files are kept as .mcp/server.py.old.\n", u.Green("✓"))
		}
	}

	for _, c := range Clients {
		if changed[c] {
			u.Printf("  %s to load the changes.\n", c.Reload)
		}
	}
	return nil
}
