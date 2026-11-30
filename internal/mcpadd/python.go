package mcpadd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// pythonWithMCP reports whether python can import the mcp 1.x FastMCP API
// (removed in mcp 2.x) and returns the real interpreter path (sys.executable),
// so pyenv shims get pinned to a concrete version.
func pythonWithMCP(python string) (string, bool) {
	out, err := exec.Command(python, "-c",
		"import sys; from mcp.server.fastmcp import FastMCP; print(sys.executable)").Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func pythonCandidates() []string {
	var c []string
	names := []string{"python3", "python"}
	if runtime.GOOS == "windows" {
		names = []string{"python"}
	}
	for _, n := range names {
		p, err := exec.LookPath(n)
		if err != nil {
			continue
		}
		if runtime.GOOS == "windows" && strings.Contains(p, "WindowsApps") {
			continue // Microsoft Store stub
		}
		c = append(c, p)
	}
	if h := homeDir(); h != "" {
		c = append(c, filepath.Join(h, ".pyenv", "shims", "python3"))
	}
	if runtime.GOOS != "windows" {
		c = append(c, "/usr/local/bin/python3", "/usr/bin/python3")
	}
	return c
}

// FindMCPPython returns an interpreter that has mcp<2 installed, offering to
// pip-install it when none does.
func (u *UI) FindMCPPython() (string, error) {
	var existing []string
	seen := map[string]bool{}
	for _, c := range pythonCandidates() {
		if seen[c] {
			continue
		}
		seen[c] = true
		if _, err := os.Stat(c); err != nil {
			continue
		}
		existing = append(existing, c)
		if exe, ok := pythonWithMCP(c); ok {
			return exe, nil
		}
	}
	if len(existing) == 0 {
		return "", fmt.Errorf("python not found. Install Python 3.10+: https://python.org")
	}

	python := existing[0]
	u.Warnf("No Python with a compatible 'mcp' package (<2) was found.")
	if !u.Confirm(fmt.Sprintf("Install 'mcp<2' into %s now?", python), true) {
		return "", fmt.Errorf("'mcp' is missing. Run: %s -m pip install \"mcp<2\"", python)
	}
	cmd := exec.Command(python, "-m", "pip", "install", "mcp<2")
	cmd.Stdout, cmd.Stderr = u.out, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("pip install mcp failed: %w", err)
	}
	if exe, ok := pythonWithMCP(python); ok {
		return exe, nil
	}
	return "", fmt.Errorf("installed 'mcp' but %s still cannot import it", python)
}
