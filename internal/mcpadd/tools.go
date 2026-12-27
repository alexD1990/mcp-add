package mcpadd

import (
	"slices"
	"strings"
	"unicode"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

// ToolGroup is a named set of tools.
type ToolGroup struct {
	Name  string
	Tools []string
}

// stripControl removes control characters so names from project files can't
// inject terminal escape sequences when printed or shown to an app.
func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// ParseTools returns the names of the functions marked with @mcp.tool() in a
// server.py from an older mcp add, in file order.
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
				if name := strings.TrimSpace(stripControl(t[:i])); name != "" {
					out = append(out, name)
				}
			}
			pending = false
		}
	}
	return out
}

// GroupTools sorts tools into the built-in groups, then "other". Empty
// groups are left out.
func GroupTools(tools []string) []ToolGroup {
	byGroup := map[string][]string{}
	for _, t := range tools {
		g := "other"
		for _, name := range mcpserver.Groups {
			if slices.Contains(mcpserver.GroupTools(name), t) {
				g = name
			}
		}
		byGroup[g] = append(byGroup[g], t)
	}
	var out []ToolGroup
	for _, g := range append(slices.Clone(mcpserver.Groups), "other") {
		if ts := byGroup[g]; len(ts) > 0 {
			out = append(out, ToolGroup{g, ts})
		}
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

func isReadOnlyGitGroup(g ToolGroup) bool {
	return (g.Name == "git" || g.Name == "git_read") &&
		!slices.Contains(g.Tools, "git_commit") &&
		!slices.Contains(g.Tools, "git_branch")
}

// ToolSummary is the long form mcp add prints: "read-only",
// "read-only + git", "read + write + git", "read + write + git + go".
func ToolSummary(groups []ToolGroup) string {
	if len(groups) == 1 && groups[0].Name == "read" {
		return "read-only"
	}
	if len(groups) == 2 && groups[0].Name == "read" && isReadOnlyGitGroup(groups[1]) {
		return "read-only + git"
	}
	names := make([]string, len(groups))
	for i, g := range groups {
		if isReadOnlyGitGroup(g) {
			names[i] = "git (read-only)"
		} else {
			names[i] = g.Name
		}
	}
	return strings.Join(names, " + ")
}
