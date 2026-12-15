package mcpadd

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Template selects which tool groups go into the generated server.py.
type Template struct {
	Write bool // write_file, edit_file and git tools
	Go    bool // go_build and go_test (only used together with Write)
}

// pyStr returns s as a Python string literal (JSON string syntax is valid Python).
func pyStr(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSpace(buf.String())
}

// ServerPy renders the generated .mcp/server.py for baseDir.
func ServerPy(baseDir, name string, t Template) string {
	var b strings.Builder
	if t.Write {
		b.WriteString("import subprocess\n")
	}
	b.WriteString(pyHeader)
	if t.Write {
		b.WriteString(pyRun)
	}
	b.WriteString(pyRead)
	if t.Write {
		b.WriteString(pyWrite)
		b.WriteString(pyGit)
		if t.Go {
			b.WriteString(pyGo)
		}
	}
	b.WriteString(pyMain)
	return strings.NewReplacer(
		"__BASE_DIR__", pyStr(baseDir),
		"__NAME__", pyStr(name),
	).Replace(b.String())
}

// HasWriteTools reports whether an existing server.py has write tools.
func HasWriteTools(serverPy string) bool {
	return strings.Contains(serverPy, "def write_file(")
}

// toolGroups are the tool groups mcp add knows, in display order. Tools that
// are in none of them are put in "other".
var toolGroups = []struct {
	name  string
	tools []string
}{
	{"read", []string{"read_file", "list_directory", "search_content"}},
	{"write", []string{"write_file", "edit_file"}},
	{"git", []string{"git_status", "git_diff", "git_log", "git_commit"}},
	{"go", []string{"go_build", "go_test"}},
}

// ToolGroup is a named set of tools found in a server.py.
type ToolGroup struct {
	Name  string
	Tools []string
}

// ParseTools returns the names of the functions marked with @mcp.tool() in a
// server.py, in file order.
func ParseTools(serverPy string) []string {
	var out []string
	pending := false
	for _, line := range strings.Split(serverPy, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "@mcp.tool" || strings.HasPrefix(t, "@mcp.tool("):
			pending = true
		case pending && (strings.HasPrefix(t, "def ") || strings.HasPrefix(t, "async def ")):
			t = strings.TrimPrefix(strings.TrimPrefix(t, "async "), "def ")
			if i := strings.IndexByte(t, '('); i > 0 {
				out = append(out, strings.TrimSpace(t[:i]))
			}
			pending = false
		}
	}
	return out
}

// GroupTools sorts tools into the known groups, then "other". Empty groups
// are left out.
func GroupTools(tools []string) []ToolGroup {
	known := map[string]string{}
	for _, g := range toolGroups {
		for _, t := range g.tools {
			known[t] = g.name
		}
	}
	byGroup := map[string][]string{}
	for _, t := range tools {
		g, ok := known[t]
		if !ok {
			g = "other"
		}
		byGroup[g] = append(byGroup[g], t)
	}
	var out []ToolGroup
	for _, g := range toolGroups {
		if ts := byGroup[g.name]; len(ts) > 0 {
			out = append(out, ToolGroup{g.name, ts})
		}
	}
	if ts := byGroup["other"]; len(ts) > 0 {
		out = append(out, ToolGroup{"other", ts})
	}
	return out
}

// ServerMode is the short form mcp status shows: "read", "write" or
// "read/write", with " +" when the server has more tools (git, go, ...).
func ServerMode(groups []ToolGroup) string {
	var read, write, more bool
	for _, g := range groups {
		switch g.Name {
		case "read":
			read = true
		case "write":
			write = true
		default:
			more = true
		}
	}
	var mode string
	switch {
	case read && write:
		mode = "read/write"
	case read:
		mode = "read"
	case write:
		mode = "write"
	case more:
		return "other"
	default:
		return "none"
	}
	if more {
		mode += " +"
	}
	return mode
}

// ToolSummary is the long form mcp add prints: "read-only",
// "read + write + git", "read + write + git + go".
func ToolSummary(groups []ToolGroup) string {
	if len(groups) == 1 && groups[0].Name == "read" {
		return "read-only"
	}
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.Name
	}
	return strings.Join(names, " + ")
}

const pyHeader = `from pathlib import Path

from mcp.server.fastmcp import FastMCP

BASE_DIR = Path(__BASE_DIR__).resolve()
SKIP_DIRS = {".git", ".venv", "venv", "node_modules", "dist", "bin", "__pycache__"}
MAX_OUTPUT = 50_000

mcp = FastMCP(__NAME__)


def _check_path(path: str, write: bool = False) -> tuple[Path, str | None]:
    if path in ("", "/", "."):
        target = BASE_DIR
    else:
        target = (BASE_DIR / path.lstrip("/")).resolve()
    if target != BASE_DIR and not target.is_relative_to(BASE_DIR):
        return target, "Error: path is outside BASE_DIR"
    if write:
        rel = target.relative_to(BASE_DIR)
        if rel.parts and rel.parts[0] == ".git":
            return target, "Error: writing inside .git is not allowed"
    return target, None
`

const pyRun = `

def _run(args: list[str], timeout: int = 120) -> str:
    try:
        proc = subprocess.run(
            args, cwd=BASE_DIR, capture_output=True, text=True, timeout=timeout
        )
    except FileNotFoundError:
        return f"Error: command not found: {args[0]}"
    except subprocess.TimeoutExpired:
        return f"Error: command timed out after {timeout}s: {' '.join(args)}"
    out = (proc.stdout + proc.stderr).strip()
    if len(out) > MAX_OUTPUT:
        out = out[:MAX_OUTPUT] + "\n... (truncated)"
    return f"exit code {proc.returncode}\n{out}" if proc.returncode else (out or "ok")
`

const pyRead = `

# ── read ─────────────────────────────────────────────────────────────────────


@mcp.tool()
def read_file(path: str) -> str:
    """Read and return the contents of a file (path relative to the repo root)."""
    target, err = _check_path(path)
    if err:
        return err
    if not target.is_file():
        return f"Error: not a file: {path}"
    return target.read_text(encoding="utf-8", errors="replace")


@mcp.tool()
def list_directory(path: str) -> str:
    """List files and directories in a directory. Directories end with '/'."""
    target, err = _check_path(path)
    if err:
        return err
    if not target.is_dir():
        return f"Error: not a directory: {path}"
    return "\n".join(
        e.name + ("/" if e.is_dir() else "") for e in sorted(target.iterdir())
    )


@mcp.tool()
def search_content(path: str, query: str) -> list[str]:
    """Recursively search files for query. Skips .git, .venv, dist, bin and similar."""
    target, err = _check_path(path)
    if err:
        return [err]
    if not target.is_dir():
        return [f"Error: not a directory: {path}"]
    results = []
    for file in target.rglob("*"):
        rel = file.relative_to(BASE_DIR)
        if any(part in SKIP_DIRS for part in rel.parts[:-1]) or not file.is_file():
            continue
        try:
            for lineno, line in enumerate(file.read_text(encoding="utf-8").splitlines(), 1):
                if query in line:
                    results.append(f"{rel}:{lineno}: {line}")
        except (OSError, UnicodeDecodeError):
            pass
    return results
`

const pyWrite = `

# ── write ────────────────────────────────────────────────────────────────────


@mcp.tool()
def write_file(path: str, content: str) -> str:
    """Create or overwrite a file with content. Parent directories are created."""
    target, err = _check_path(path, write=True)
    if err:
        return err
    if target.is_dir():
        return f"Error: is a directory: {path}"
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text(content, encoding="utf-8")
    return f"Wrote {len(content)} chars to {target.relative_to(BASE_DIR)}"


@mcp.tool()
def edit_file(path: str, old_text: str, new_text: str) -> str:
    """Replace old_text with new_text in a file. old_text must occur exactly once."""
    target, err = _check_path(path, write=True)
    if err:
        return err
    if not target.is_file():
        return f"Error: not a file: {path}"
    text = target.read_text(encoding="utf-8")
    count = text.count(old_text)
    if count != 1:
        return f"Error: old_text found {count} times (must be exactly 1)"
    target.write_text(text.replace(old_text, new_text, 1), encoding="utf-8")
    return f"Edited {target.relative_to(BASE_DIR)}"
`

const pyGit = `

# ── git ──────────────────────────────────────────────────────────────────────


@mcp.tool()
def git_status() -> str:
    """Show git status (short format with branch)."""
    return _run(["git", "status", "-sb"])


@mcp.tool()
def git_diff(staged: bool = False) -> str:
    """Show unstaged changes, or staged changes if staged=True."""
    return _run(["git", "diff", "--staged"] if staged else ["git", "diff"])


@mcp.tool()
def git_log(count: int = 10) -> str:
    """Show the most recent commits."""
    return _run(["git", "log", "--oneline", f"-{max(1, min(count, 100))}"])


@mcp.tool()
def git_commit(message: str, paths: list[str]) -> str:
    """Stage the given paths and commit them with message. Does not push."""
    if not paths:
        return "Error: give at least one path to commit"
    for p in paths:
        _, err = _check_path(p, write=True)
        if err:
            return f"{err}: {p}"
    added = _run(["git", "add", "--", *paths])
    if added.startswith(("exit code", "Error")):
        return added
    return _run(["git", "commit", "-m", message])
`

const pyGo = `

# ── go ───────────────────────────────────────────────────────────────────────


@mcp.tool()
def go_build() -> str:
    """Run 'go build ./...' in the repo."""
    return _run(["go", "build", "./..."], timeout=300)


@mcp.tool()
def go_test() -> str:
    """Run 'go test ./...' in the repo."""
    return _run(["go", "test", "./..."], timeout=600)
`

const pyMain = `

if __name__ == "__main__":
    mcp.run()
`
