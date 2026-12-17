package mcpadd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Options struct {
	Dir        string // directory to expose; default: cwd
	Name       string // server name; default: directory name
	Client     string // --client: "claude", "antigravity", a comma list, or "all"
	ConfigPath string // explicit client config file (needs a single client)
	Write      bool   // also generate write, edit and git tools (+ go tools if go.mod exists)
	Verbose    bool   // status: list every tool under each server
}

// serverEntry is the mcpServers entry that starts serverPy. Inside WSL, with
// a config on the Windows side, the app must start it through wsl.exe.
func serverEntry(python, serverPy, configPath string) map[string]any {
	if IsWSL() && strings.HasPrefix(configPath, "/mnt/") {
		return map[string]any{
			"command": "wsl.exe",
			"args":    []string{"-d", WSLDistro(), "-e", python, serverPy},
		}
	}
	return map[string]any{"command": python, "args": []string{serverPy}}
}

// sameDir compares folder paths, ignoring case where the file system does.
func sameDir(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" || strings.HasPrefix(a, "/mnt/") {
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

// Run scaffolds .mcp/server.py + .mcp/config.json in Dir and registers the
// server in the selected clients (Claude Desktop by default).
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

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = filepath.Base(dir)
	}

	// Resolve everything that can fail or prompt before touching any files.
	targets, err := u.addTargets(opts)
	if err != nil {
		return err
	}
	python, err := u.FindMCPPython()
	if err != nil {
		return err
	}
	u.Printf("  Using Python: %s\n", u.Dim(python))

	mcpDir := filepath.Join(dir, ".mcp")
	serverPy := filepath.Join(mcpDir, "server.py")
	if existing, err := os.ReadFile(serverPy); err == nil {
		u.Warnf("'.mcp/server.py' already exists.")
		if HasWriteTools(string(existing)) && !opts.Write {
			u.Printf("   It has write tools. Overwriting without -w makes it read-only.\n")
		}
		if !u.Confirm("Overwrite it?", false) {
			return ErrAborted
		}
	}

	tmpl := Template{Write: opts.Write}
	if opts.Write {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			tmpl.Go = true
		}
	}

	if err := os.MkdirAll(mcpDir, 0o755); err != nil {
		return fmt.Errorf("could not create .mcp directory: %w", err)
	}
	script := ServerPy(dir, name, tmpl)
	if err := os.WriteFile(serverPy, []byte(script), 0o644); err != nil {
		return fmt.Errorf("could not write .mcp/server.py: %w", err)
	}
	local := map[string]any{
		"version": "1.0",
		"servers": map[string]any{
			name: map[string]any{"command": python, "args": []string{serverPy}},
		},
	}
	if err := writeJSONAtomic(filepath.Join(mcpDir, "config.json"), local); err != nil {
		return fmt.Errorf("could not write .mcp/config.json: %w", err)
	}

	// With several clients, declining to overwrite in one skips just that one.
	var done []target
	for _, t := range targets {
		err := u.RegisterServer(t.c, t.path, name, serverEntry(python, serverPy, t.path))
		if errors.Is(err, ErrAborted) && len(targets) > 1 {
			u.Printf("  Skipped %s.\n", t.c.Name)
			continue
		}
		if err != nil {
			return err
		}
		done = append(done, t)
	}
	if len(done) == 0 {
		return ErrAborted
	}

	u.Printf("\n%s %s added successfully (%s).\n", u.Green("✓"), u.Bold(name), ToolSummary(GroupTools(ParseTools(script))))
	for _, t := range done {
		u.Printf("  %-18s %s\n", t.c.Name+":", u.Dim(t.path))
	}
	u.Printf("  %-18s %s\n", "Server script:", u.Dim(serverPy))
	u.Printf("\n%s\n", u.Bold("Next steps:"))
	for i, t := range done {
		u.Printf("  %d. %s\n", i+1, t.c.Reload)
	}
	u.Printf("  %d. Look for %s in the MCP servers list\n", len(done)+1, u.Bold(name))
	return nil
}
