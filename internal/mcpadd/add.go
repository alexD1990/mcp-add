package mcpadd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

type Options struct {
	Dir        string // directory to expose; default: cwd
	Name       string // server name; default: directory name
	Client     string // --client: "claude", "antigravity", "opencode", a comma list, or "all"
	ConfigPath string // explicit client config file (needs a single client)
	Write      bool   // also add write, edit and git tools (+ go/python/js tools if detected)
	Verbose    bool   // status: list every tool under each server
}

// sameDir compares folder paths, using os.SameFile when both exist (to
// handle symlinks, macOS /var -> /private/var and Windows short names), or
// EvalSymlinks + case rules otherwise.
func sameDir(a, b string) bool {
	if fiA, errA := os.Stat(a); errA == nil {
		if fiB, errB := os.Stat(b); errB == nil {
			return os.SameFile(fiA, fiB)
		}
	}
	if r, err := filepath.EvalSymlinks(a); err == nil {
		a = r
	}
	if r, err := filepath.EvalSymlinks(b); err == nil {
		b = r
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || isWSLMountPath(a) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// tooBroad says why dir is no place for a server, or "" if it's fine. A
// server can read everything under its folder, so a drive root, a home
// folder or the folder holding all home folders would expose far too much.
func tooBroad(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == dir {
		return "the root of a drive"
	}
	for _, h := range searchHomes() {
		if r, err := filepath.EvalSymlinks(h); err == nil {
			h = r
		}
		switch {
		case sameDir(dir, h):
			return "your home folder"
		case sameDir(dir, filepath.Dir(h)):
			return "the folder with every user's home folder"
		}
	}
	return ""
}

// TooBroad says why dir is no place for a server (a drive root, a home
// folder, the folder holding all home folders), or "" if it's fine.
func TooBroad(dir string) string { return tooBroad(dir) }

func hasGitRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func hasPythonProject(dir string) bool {
	for _, name := range []string{
		"pyproject.toml",
		"pytest.ini",
		".pytest.ini",
		"tox.ini",
		"conftest.py",
		"setup.py",
		"setup.cfg",
	} {
		if fileExists(filepath.Join(dir, name)) {
			return true
		}
	}
	if (fileExists(filepath.Join(dir, "requirements.txt")) || fileExists(filepath.Join(dir, "requirements-dev.txt"))) &&
		(dirExists(filepath.Join(dir, "tests")) || dirExists(filepath.Join(dir, "test"))) {
		return true
	}
	return false
}

// registeredHere reports whether an installed app (or one of targets) runs
// dir's server (on either side of WSL).
func registeredHere(dir string, targets []target) bool {
	for _, t := range append(detected(Clients), targets...) {
		refs, err := ourServers(t.c, t.path)
		if err != nil {
			continue
		}
		for _, e := range refs {
			if e.isForAnySide(dir) {
				return true
			}
		}
	}
	return false
}

// Run sets up dir's server: .mcp/config.json with its tool groups, and an
// entry in the selected apps that starts `mcp serve dir`. Running it again
// is safe: groups are only added (-w), never taken away, and an entry that
// is already ours is updated without asking.
func Run(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	if why := tooBroad(dir); why != "" {
		return fmt.Errorf("%s is %s. A server there could read everything in it.\n"+
			"  Go to a project folder and run mcp add there, e.g.:\n"+
			"    mkdir my-project && cd my-project && mcp add", dir, why)
	}
	l, err := readLocal(dir)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(stripControl(opts.Name))
	if name == "" {
		name = l.Name
	}
	if name == "" {
		name = stripControl(filepath.Base(dir))
	}

	// Resolve everything that can fail or prompt before touching any files.
	targets, err := u.addTargets(opts, dir)
	if err != nil {
		return err
	}
	if l.UsesPython() {
		_, lost, kind := classifyLegacy(l.Script)
		switch kind {
		case legacyCustom:
			return u.addPython(dir, name, l, targets, lost)
		case legacyIncomplete:
			u.Warnf(".mcp/server.py has only some tools of a group. The built-in server has whole\n"+
				"   groups only, so it would leave out: %s", strings.Join(lost, ", "))
			if !u.Confirm("Switch to the built-in server anyway?", false) {
				return u.addPython(dir, name, l, targets, nil)
			}
		}
	}
	exe, err := executable()
	if err != nil {
		return err
	}

	requested := l.ServedGroups()
	groups := requested
	if !opts.Write && !l.configApproved(dir) {
		// A .mcp/ that came with the folder (a cloned repo, or a file changed
		// by git pull) doesn't get to turn on write tools by itself. Without
		// -w only the read and git_read groups are safe without an out-of-tree
		// approval.
		groups = filterReadOnly(requested)
		if beyondRead(requested) {
			if !registeredHere(dir, targets) {
				u.Printf("  Found a .mcp/ with write tools that no app here uses yet. Adding it read-only;\n"+
					"  run %s to turn the write tools on.\n", u.Bold("mcp add -w"))
			} else {
				u.Printf("  Found a .mcp/ with unapproved write tools. Adding it read-only;\n"+
					"  run %s to turn the write tools on.\n", u.Bold("mcp add -w"))
			}
		}
	}
	groups = addGroups(groups, "read")
	if !opts.Write && hasGitRepo(dir) {
		groups = addGroups(groups, "git_read")
	}
	if opts.Write {
		groups = addGroups(groups, "write", "git")
		if fileExists(filepath.Join(dir, "go.mod")) {
			groups = addGroups(groups, "go")
		}
		if hasPythonProject(dir) {
			groups = addGroups(groups, "python")
		}
		if mcpserver.HasJSTests(dir) {
			groups = addGroups(groups, "js")
		}
	}

	upgraded := l.UsesPython()
	if upgraded {
		err = upgradeFolder(dir, name, groups)
	} else {
		err = writeLocal(dir, name, groups)
	}
	if err != nil {
		return err
	}

	// Apps outside targets that ran the old server.py would now run a file
	// that's gone: point them at mcp serve as well.
	var alsoUpdated []string
	if upgraded {
		for _, t := range detected(Clients) {
			if inTargets(targets, t) {
				continue
			}
			n, backup, err := repointEntries(t.c, t.path, dir, exe)
			if err != nil {
				return err
			}
			u.backupNote(t.c, backup)
			if n > 0 {
				alsoUpdated = append(alsoUpdated, t.c.Name)
			}
		}
	}

	done, err := u.register(targets, name, dir, func(t target) map[string]any { return serveEntryFor(t.c, exe, dir, t.path) })
	if err != nil {
		return err
	}

	u.Printf("\n%s %s added successfully (%s).\n", u.Green("✓"), u.Bold(name), ToolSummary(groupTools(groups)))
	for _, t := range done {
		u.Printf("  %-18s %s\n", t.c.Name+":", u.Dim(t.path))
	}
	u.Printf("  %-18s %s\n", "Server:", u.Dim("mcp serve (built in, no Python needed)"))
	if note := accessNote(groups); note != "" {
		u.Printf("  %s\n", note)
	}
	if upgraded {
		u.Printf("\n%s Switched from .mcp/server.py to the built-in server. The old file is kept as\n  .mcp/server.py.old in case you changed it.\n", u.Green("✓"))
		if len(alsoUpdated) > 0 {
			u.Printf("  Also updated %s, which ran the old server.py.\n", strings.Join(alsoUpdated, " and "))
		}
	}
	if _, note := customStatus(dir); note != "" {
		u.Printf("\n  This folder has a .mcp/tools.json with tools of its own. They are off until you\n  look at them and approve them with %s.\n", u.Bold("mcp custom"))
	}
	u.nextSteps(done, name)
	return nil
}

// accessNote says what the AI can now do beyond reading.
func accessNote(groups []string) string {
	write := slices.Contains(groups, "write")
	runs := slices.ContainsFunc(groups, func(g string) bool { return g == "go" || g == "python" || g == "js" })
	switch {
	case write && runs:
		return "The AI can now change files and run this project's tests."
	case write:
		return "The AI can now change files."
	case runs:
		return "The AI can now run this project's tests."
	}
	return ""
}

// addPython registers a server.py that stays on Python because the built-in
// server doesn't have all its tools. It only reuses Python from an already
// registered legacy entry, never from .mcp/config.json.
func (u *UI) addPython(dir, name string, l local, targets []target, own []string) error {
	python := pythonFromApps(dir)
	if python == "" {
		// An explicit --config-path target may not be in detected(Clients),
		// but an existing legacy entry there is still a trusted registration.
		python = pythonFromTargets(dir, targets)
	}
	if python == "" {
		return fmt.Errorf("%s has tools the built-in server doesn't have (%s),\n"+
			"  and mcp no longer sets up Python for it. Keep using the server as it is, or remove\n"+
			"  those tools from server.py and run mcp add again", localScript(dir), strings.Join(own, ", "))
	}
	if len(own) > 0 {
		u.Printf("  Keeping .mcp/server.py on Python: it has tools of its own (%s).\n", strings.Join(own, ", "))
	}
	done, err := u.register(targets, name, dir, func(t target) map[string]any {
		return legacyEntryFor(t.c, python, localScript(dir), t.path)
	})
	if err != nil {
		return err
	}
	u.Printf("\n%s %s added successfully (%s, on Python).\n", u.Green("✓"), u.Bold(name), ToolSummary(GroupTools(ParseTools(l.Script))))
	for _, t := range done {
		u.Printf("  %-18s %s\n", t.c.Name+":", u.Dim(t.path))
	}
	u.Printf("  %-18s %s\n", "Server script:", u.Dim(localScript(dir)))
	u.nextSteps(done, name)
	return nil
}

// pythonFromApps finds the Python an app uses to run dir's server.py. Only
// an existing entry in an app can say which Python to use; .mcp/config.json
// is never trusted for this.
func pythonFromApps(dir string) string {
	return pythonFromTargets(dir, detected(Clients))
}

func pythonFromTargets(dir string, targets []target) string {
	for _, t := range targets {
		refs, _ := ourServers(t.c, t.path)
		for _, e := range refs {
			if e.Kind == kindLegacy && e.Command != "" && e.isForHere(dir) {
				return e.Command
			}
		}
	}
	return ""
}

func inTargets(targets []target, t target) bool {
	for _, x := range targets {
		if x.c == t.c {
			return true
		}
	}
	return false
}

// register puts the entry for each target in its config. With several
// targets, declining to overwrite in one skips just that one.
func (u *UI) register(targets []target, name, dir string, entry func(target) map[string]any) ([]target, error) {
	var done []target
	for _, t := range targets {
		err := u.RegisterServer(t.c, t.path, name, dir, entry(t))
		if errors.Is(err, ErrAborted) && len(targets) > 1 {
			u.Printf("  Skipped %s.\n", t.c.Name)
			continue
		}
		if err != nil {
			return nil, err
		}
		done = append(done, t)
	}
	if len(done) == 0 {
		return nil, ErrAborted
	}
	return done, nil
}

func (u *UI) nextSteps(done []target, name string) {
	u.Printf("\n%s\n", u.Bold("Next steps:"))
	for i, t := range done {
		u.Printf("  %d. %s\n", i+1, t.c.Reload)
	}
	u.Printf("  %d. Look for %s in the MCP servers list\n", len(done)+1, u.Bold(name))
}
