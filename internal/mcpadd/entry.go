package mcpadd

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// markerEnv marks the entries mcp add writes, in the entry's "env", so
// status and remove find them whatever the mcp binary is called and even
// when the folder is gone. Both apps document "env" and keep it.
const markerEnv = "MCP_ADD"

type entryKind int

const (
	kindLegacy entryKind = iota + 1 // python .mcp/server.py (older mcp add, apm add)
	kindServe                       // mcp serve <dir>
)

// Entry is one of our servers in an app's config.
type Entry struct {
	Name    string
	Kind    entryKind
	Dir     string // the project folder, as written in the entry
	Script  string // legacy: the .mcp/server.py it runs
	Command string // the program it runs: mcp, or python for legacy; inside WSL for wsl.exe entries
	WSL     bool   // started through wsl.exe
	Distro  string // the WSL distro after -d, if any
}

func stringArgs(m map[string]any) []string {
	raw, _ := m["args"].([]any)
	args := make([]string, 0, len(raw))
	for _, a := range raw {
		s, ok := a.(string)
		if !ok {
			return nil
		}
		args = append(args, s)
	}
	return args
}

// commandLine returns the program, arguments and environment of an entry in
// either the classic {command, args, env} form or OpenCode's
// {type, command: [...], environment} form.
func commandLine(entry any) (cmd string, args []string, env map[string]any, ok bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return "", nil, nil, false
	}
	switch c := m["command"].(type) {
	case string:
		args = stringArgs(m)
		env, _ = m["env"].(map[string]any)
		return c, args, env, true
	case []any:
		parts := make([]string, 0, len(c))
		for _, a := range c {
			s, ok := a.(string)
			if !ok {
				return "", nil, nil, false
			}
			parts = append(parts, s)
		}
		if len(parts) == 0 {
			return "", nil, nil, false
		}
		env, _ = m["environment"].(map[string]any)
		return parts[0], parts[1:], env, true
	}
	return "", nil, nil, false
}

func isWSLCommand(cmd string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(cmd, `\`, "/")))
	return base == "wsl.exe" || base == "wsl"
}

// parseEntry recognises the entries mcp add (and apm add) wrote:
//
//	{"command": "/path/mcp", "args": ["serve", "/repo"], "env": {"MCP_ADD": "1"}}
//	{"command": "wsl.exe", "args": ["-d", "Ubuntu", "-e", "/path/mcp", "serve", "/repo"], "env": {"MCP_ADD": "1"}}
//	{"type": "local", "command": ["/path/mcp", "serve", "/repo"], "environment": {"MCP_ADD": "1"}}
//	{"command": "/usr/bin/python3", "args": ["/repo/.mcp/server.py"]}
//	{"command": "wsl.exe", "args": [..., "-e", "/usr/bin/python3", "/repo/.mcp/server.py"]}
//	{"command": "wsl.exe", "args": [..., "bash", "-lc", "/usr/bin/python3 \"/repo/.mcp/server.py\""]}
func parseEntry(name string, entry any) (Entry, bool) {
	cmd, args, env, ok := commandLine(entry)
	if !ok {
		return Entry{}, false
	}
	e := Entry{Name: name, WSL: isWSLCommand(cmd)}
	if e.WSL {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-d" || args[i] == "--distribution" {
				e.Distro = args[i+1]
			}
		}
	}

	if env != nil && env[markerEnv] == "1" {
		// ... "serve", "<dir>" at the end; the program is the arg before
		// "serve" for wsl.exe, else the command.
		if n := len(args); n >= 2 && args[n-2] == "serve" {
			e.Kind, e.Dir, e.Command = kindServe, args[n-1], cmd
			if e.WSL {
				e.Command = ""
				if n >= 3 {
					e.Command = args[n-3]
				}
			}
			return e, true
		}
	}

	if script, ok := ScriptPath(entry); ok {
		e.Kind, e.Script = kindLegacy, script
		e.Dir = script[:len(script)-len("/.mcp/server.py")]
		e.Command = cmd
		if e.WSL {
			e.Command = ""
			for i := 0; i+2 < len(args); i++ {
				if args[i] == "-e" && args[i+1] != "bash" {
					e.Command = args[i+1]
				}
			}
		}
		return e, true
	}
	return Entry{}, false
}

// isWindowsPath reports whether p is a Windows path (C:\x, C:/x, \\server).
func isWindowsPath(p string) bool {
	return (len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')) ||
		strings.HasPrefix(p, `\\`)
}

func isLetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// Foreign reports whether the entry runs somewhere else than mcp does now:
// a wsl.exe entry seen from Windows (or from another WSL distro), or a
// Windows entry seen from WSL. Its paths can't be checked here, so status
// and remove leave it alone.
func (e Entry) Foreign() bool {
	if e.WSL {
		if !IsWSL() {
			return true
		}
		cur := WSLDistro()
		return e.Distro != "" && cur != "" && !strings.EqualFold(e.Distro, cur)
	}
	if runtime.GOOS != "windows" {
		return isWindowsPath(e.Dir)
	}
	return strings.HasPrefix(e.Dir, "/")
}

// Where says where a foreign entry runs, for status.
func (e Entry) Where() string {
	if e.WSL {
		if e.Distro != "" {
			return "WSL " + e.Distro
		}
		return "WSL"
	}
	return "Windows"
}

// LocalDir is the entry's folder as a path that works here: the folder
// itself, or, inside WSL, the mounted Windows drive path of a Windows folder.
func (e Entry) LocalDir() (string, bool) {
	if !e.Foreign() {
		return e.Dir, true
	}
	if IsWSL() && !e.WSL && len(e.Dir) >= 3 && isLetter(e.Dir[0]) && e.Dir[1] == ':' {
		rest := strings.ReplaceAll(e.Dir[2:], `\`, "/")
		return wslMountRoot() + strings.ToLower(e.Dir[:1]) + rest, true
	}
	return "", false
}

// isForHere reports whether the entry runs on this side and serves dir.
func (e Entry) isForHere(dir string) bool {
	return !e.Foreign() && sameDir(e.Dir, dir)
}

// isForAnySide reports whether the entry (on either side of WSL) serves dir.
func (e Entry) isForAnySide(dir string) bool {
	local, ok := e.LocalDir()
	return ok && sameDir(local, dir)
}

// isFor reports whether the entry serves dir on this side.
func (e Entry) isFor(dir string) bool {
	return e.isForHere(dir)
}

// ScriptPath returns the .mcp/server.py path a legacy entry runs, if the
// entry was made by an older mcp add or by apm add.
func ScriptPath(entry any) (string, bool) {
	m, ok := entry.(map[string]any)
	if !ok {
		return "", false
	}
	var args []any
	switch c := m["command"].(type) {
	case string:
		args, ok = m["args"].([]any)
	case []any:
		args, ok = c, true
	default:
		ok = false
	}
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

// makeEntry builds one server entry in c's config format.
func (c *Client) makeEntry(command string, args []string, env map[string]any) map[string]any {
	if c != nil && c.style == styleOpenCode {
		cmd := make([]any, 0, 1+len(args))
		cmd = append(cmd, command)
		for _, a := range args {
			cmd = append(cmd, a)
		}
		e := map[string]any{"type": "local", "command": cmd}
		if len(env) > 0 {
			e["environment"] = env
		}
		return e
	}
	outArgs := make([]any, len(args))
	for i, a := range args {
		outArgs[i] = a
	}
	e := map[string]any{"command": command, "args": outArgs}
	if len(env) > 0 {
		e["env"] = env
	}
	return e
}

// serveInvocation is the program and arguments that run `mcp serve dir`.
// Inside WSL, with a config on the Windows side, it goes through wsl.exe.
func serveInvocation(exe, dir, configPath string) (string, []string) {
	if IsWSL() && isWSLMountPath(configPath) {
		args := []string{}
		if d := WSLDistro(); d != "" {
			args = append(args, "-d", d)
		}
		args = append(args, "-e", exe, "serve", dir)
		return "wsl.exe", args
	}
	return exe, []string{"serve", dir}
}

// serveEntry is the classic entry that starts `mcp serve dir`.
func serveEntry(exe, dir, configPath string) map[string]any {
	cmd, args := serveInvocation(exe, dir, configPath)
	return (&Client{}).makeEntry(cmd, args, map[string]any{markerEnv: "1"})
}

// serveEntryFor is serveEntry in c's entry format.
func serveEntryFor(c *Client, exe, dir, configPath string) map[string]any {
	cmd, args := serveInvocation(exe, dir, configPath)
	return c.makeEntry(cmd, args, map[string]any{markerEnv: "1"})
}

// legacyInvocation is the program and arguments for a .mcp/server.py kept on
// Python.
func legacyInvocation(python, serverPy, configPath string) (string, []string) {
	if IsWSL() && isWSLMountPath(configPath) {
		args := []string{}
		if d := WSLDistro(); d != "" {
			args = append(args, "-d", d)
		}
		args = append(args, "-e", python, serverPy)
		return "wsl.exe", args
	}
	return python, []string{serverPy}
}

// legacyEntry is the classic entry for a .mcp/server.py that stays on Python
// (one with tools of its own).
func legacyEntry(python, serverPy, configPath string) map[string]any {
	cmd, args := legacyInvocation(python, serverPy, configPath)
	return (&Client{}).makeEntry(cmd, args, nil)
}

// legacyEntryFor is legacyEntry in c's entry format.
func legacyEntryFor(c *Client, python, serverPy, configPath string) map[string]any {
	cmd, args := legacyInvocation(python, serverPy, configPath)
	return c.makeEntry(cmd, args, nil)
}

// isOpenCodeEntry reports whether e is in OpenCode's entry shape.
func isOpenCodeEntry(e map[string]any) bool {
	if t, _ := e["type"].(string); t != "local" {
		return false
	}
	_, ok := e["command"].([]any)
	return ok
}

// mergeEntry updates our existing entry old with the command and env from
// next, and keeps every other field the app or the user put there (such as
// "disabled": true) and any other env variables. It handles both entry shapes.
func mergeEntry(old any, next map[string]any) map[string]any {
	out := map[string]any{}
	if m, ok := old.(map[string]any); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	if isOpenCodeEntry(next) {
		// OpenCode keeps the executable and arguments in "command" and
		// environment variables in "environment".
		delete(out, "args")
		delete(out, "env")
		out["type"] = next["type"]
		out["command"] = next["command"]
		env := map[string]any{}
		if m, ok := out["environment"].(map[string]any); ok {
			for k, v := range m {
				env[k] = v
			}
		}
		delete(env, markerEnv) // a legacy entry never has it; next decides
		if m, ok := next["environment"].(map[string]any); ok {
			for k, v := range m {
				env[k] = v
			}
		}
		if len(env) > 0 {
			out["environment"] = env
		} else {
			delete(out, "environment")
		}
		return out
	}

	out["command"] = next["command"]
	out["args"] = next["args"]
	env := map[string]any{}
	if m, ok := out["env"].(map[string]any); ok {
		for k, v := range m {
			env[k] = v
		}
	}
	delete(env, markerEnv) // a legacy entry never has it; next decides
	if m, ok := next["env"].(map[string]any); ok {
		for k, v := range m {
			env[k] = v
		}
	}
	if len(env) > 0 {
		out["env"] = env
	} else {
		delete(out, "env")
	}
	return out
}

// executable is the path apps should start: this mcp, with symlinks
// resolved. A variable so tests can set it.
var executable = func() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if strings.Contains(filepath.ToSlash(p), "/go-build") {
		return "", errors.New("mcp is running from a temporary build (go run), which the apps can't start later.\n" +
			"  Build or install it first, e.g.: go build -o ~/.local/bin/mcp ./cmd/mcp")
	}
	return p, nil
}
