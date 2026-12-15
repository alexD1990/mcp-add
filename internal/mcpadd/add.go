package mcpadd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Options struct {
	Dir        string // directory to expose; default: cwd
	Name       string // server name; default: directory name
	ConfigPath string // explicit claude_desktop_config.json
	Write      bool   // also generate write, edit and git tools (+ go tools if go.mod exists)
	Verbose    bool   // status: list every tool under each server
}

// Run scaffolds .mcp/server.py + .mcp/config.json in Dir and registers the
// server in Claude Desktop.
func Run(opts Options, u *UI) error {
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = filepath.Base(dir)
	}

	// Resolve everything that can fail or prompt before touching any files.
	python, err := u.FindMCPPython()
	if err != nil {
		return err
	}
	u.Printf("  Using Python: %s\n", u.Dim(python))

	configPath, err := u.ResolveConfigPath(opts.ConfigPath)
	if err != nil {
		return err
	}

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

	entry := map[string]any{"command": python, "args": []string{serverPy}}
	// In WSL with the Windows-side Claude Desktop config, Claude must start
	// the server through wsl.exe.
	if IsWSL() && strings.HasPrefix(configPath, "/mnt/") {
		entry = map[string]any{
			"command": "wsl.exe",
			"args":    []string{"-d", WSLDistro(), "-e", python, serverPy},
		}
	}
	if err := u.RegisterServer(configPath, name, entry); err != nil {
		return err
	}

	u.Printf("\n%s %s added successfully (%s).\n", u.Green("✓"), u.Bold(name), ToolSummary(GroupTools(ParseTools(script))))
	u.Printf("  Config written to: %s\n", u.Dim(configPath))
	u.Printf("  Server script:     %s\n", u.Dim(serverPy))
	u.Printf("\n%s\n", u.Bold("Next steps:"))
	u.Printf("  1. Restart Claude Desktop\n")
	u.Printf("  2. Look for %s in the MCP tools panel\n", u.Bold(name))
	return nil
}
