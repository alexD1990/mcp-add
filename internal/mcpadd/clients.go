package mcpadd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// rootKey is the key in claude_desktop_config.json that holds the servers.
const rootKey = "mcpServers"

func homeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// candidatePaths lists where Claude Desktop keeps its config on each OS.
func candidatePaths() []string {
	h := homeDir()
	return []string{
		filepath.Join(h, "AppData", "Roaming", "Claude", "claude_desktop_config.json"),
		filepath.Join(h, "AppData", "Local", "Packages", "AnthropicPBC.Claude_p3wjhkq2mfxz8", "LocalCache", "Roaming", "Claude", "claude_desktop_config.json"),
		filepath.Join(h, "Library", "Application Support", "Claude", "claude_desktop_config.json"),
		filepath.Join(h, ".config", "Claude", "claude_desktop_config.json"),
	}
}

// wslGlob finds the Windows-side Claude Desktop config from inside WSL.
const wslGlob = "/mnt/c/Users/*/AppData/Roaming/Claude/claude_desktop_config.json"

var isWSL = sync.OnceValue(func() bool {
	data, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(data)), "microsoft")
})

// IsWSL reports whether we run inside Windows Subsystem for Linux.
func IsWSL() bool { return isWSL() }

func WSLDistro() string {
	if d := os.Getenv("WSL_DISTRO_NAME"); d != "" {
		return d
	}
	return "Ubuntu"
}

// FindConfig returns the first existing Claude Desktop config.
func FindConfig() (string, bool) {
	if IsWSL() {
		if m, _ := filepath.Glob(wslGlob); len(m) > 0 {
			return m[0], true
		}
	}
	for _, p := range candidatePaths() {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return "", false
}

func checkedPaths() []string {
	paths := candidatePaths()
	if IsWSL() {
		paths = append(paths, "(WSL) "+wslGlob)
	}
	return paths
}

// ── saved config path ─────────────────────────────────────────────────────────

// settingsPaths returns mcp-add's own settings file first, then the legacy
// arcmesh-pm one (read only) so a path saved by `apm` keeps working.
func settingsPaths() []string {
	h := homeDir()
	return []string{
		filepath.Join(h, ".mcp-add", "config.json"),
		filepath.Join(h, ".arcmesh-pm", "config.json"),
	}
}

func savedConfigPath() (string, bool) {
	for _, p := range settingsPaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var saved map[string]any
		if json.Unmarshal(data, &saved) != nil {
			continue
		}
		switch v := saved["config_path"].(type) {
		case map[string]any:
			if s, ok := v["claude-desktop"].(string); ok && s != "" {
				return s, true
			}
		case string:
			if v != "" {
				return v, true
			}
		}
	}
	return "", false
}

func saveConfigPath(path string) error {
	return writeJSONAtomic(settingsPaths()[0], map[string]any{"config_path": path})
}

// configPath finds the Claude Desktop config without prompting:
// override → saved path → auto-detect.
func configPath(override string) (string, error) {
	if override != "" {
		return override, nil
	}
	if p, ok := savedConfigPath(); ok && fileExists(p) {
		return p, nil
	}
	if p, ok := FindConfig(); ok {
		return p, nil
	}
	return "", errors.New("Claude Desktop config not found. Use --config-path")
}

// ResolveConfigPath is configPath, but asks for the path when nothing is
// found and saves the answer for next time.
func (u *UI) ResolveConfigPath(override string) (string, error) {
	if p, err := configPath(override); err == nil {
		return p, nil
	}
	u.Warnf("Claude Desktop config not found. Checked:")
	for _, p := range checkedPaths() {
		u.Printf("  - %s\n", p)
	}
	for {
		ans, ok := u.readLine("Enter path to claude_desktop_config.json (empty to abort): ")
		if !ok || ans == "" {
			return "", errors.New("no config path given. Use --config-path")
		}
		if fileExists(ans) {
			if err := saveConfigPath(ans); err != nil {
				u.Warnf("could not save config path: %v", err)
			}
			return ans, nil
		}
		u.Printf("%s File not found: %s\n", u.Red("Error:"), ans)
	}
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
