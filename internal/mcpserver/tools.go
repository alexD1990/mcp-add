package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Result is what a tool returns: text for the model, and whether the call
// failed.
type Result struct {
	Text    string
	IsError bool
}

func textResult(text string) Result { return Result{Text: text} }

func errorf(format string, a ...any) Result {
	return Result{Text: fmt.Sprintf(format, a...), IsError: true}
}

// Param is one argument of a tool.
type Param struct {
	Name        string
	Type        string  // JSON Schema type: string, boolean, integer, array
	Description string  // optional hint for the model
	Items       string  // element type when Type is array of scalars
	ItemParams  []Param // element object properties when Type is array of objects
	Required    bool
	Default     any
}

// Tool is one tool, in a group.
type Tool struct {
	Name        string
	Description string
	Group       string
	Params      []Param
	call        func(ctx context.Context, s *Server, args json.RawMessage) Result
}

func paramsSchema(params []Param) map[string]any {
	props := map[string]any{}
	var required []string
	for _, p := range params {
		prop := map[string]any{"type": p.Type}
		if p.Description != "" {
			prop["description"] = p.Description
		}
		if len(p.ItemParams) > 0 {
			prop["items"] = paramsSchema(p.ItemParams)
		} else if p.Items != "" {
			prop["items"] = map[string]any{"type": p.Items}
		}
		if p.Default != nil {
			prop["default"] = p.Default
		}
		props[p.Name] = prop
		if p.Required {
			required = append(required, p.Name)
		}
	}
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func (t *Tool) schema() map[string]any {
	return paramsSchema(t.Params)
}

// Groups are the tool groups, in the order they are shown.
var Groups = []string{"read", "git_read", "write", "git", "go", "python", "js"}

// allTools is every built-in tool, in the order the apps see them. The
// descriptions are the ones the Python server had, so models behave the same.
var allTools = []*Tool{
	{
		Name:        "read_file",
		Description: "Read and return the contents of a file (path relative to the repo root).",
		Group:       "read",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
			{Name: "start_line", Type: "integer", Description: "First line to read (1-based)."},
			{Name: "end_line", Type: "integer", Description: "Last line to read (1-based, inclusive)."},
		},
		call: readFile,
	},
	{
		Name:        "list_directory",
		Description: "List files and directories in a directory. Directories end with '/'.",
		Group:       "read",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
			{Name: "depth", Type: "integer", Default: 1, Description: "Directory depth to list (1-5)."},
			{Name: "glob", Type: "string", Description: "Optional filename pattern (e.g. '*.go')."},
		},
		call: listDirectory,
	},
	{
		Name:        "search_content",
		Description: "Recursively search files for query. Skips .git, .venv, dist, bin and similar.",
		Group:       "read",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
			{Name: "query", Type: "string", Required: true},
			{Name: "glob", Type: "string", Description: "Optional filename pattern to filter searched files (e.g. '*.go')."},
		},
		call: searchContent,
	},
	{
		Name:        "write_file",
		Description: "Create or overwrite a file with content. Parent directories are created.",
		Group:       "write",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
			{Name: "content", Type: "string", Required: true},
		},
		call: writeFile,
	},
	{
		Name:        "edit_file",
		Description: "Replace old_text with new_text in a file. old_text must occur exactly once.",
		Group:       "write",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
			{Name: "old_text", Type: "string", Description: "Exact text to replace (for a single edit)."},
			{Name: "new_text", Type: "string", Description: "Replacement text (for a single edit)."},
			{
				Name:        "edits",
				Type:        "array",
				Description: "Multiple replacements in the same file, applied in order atomically.",
				ItemParams: []Param{
					{Name: "old_text", Type: "string", Required: true},
					{Name: "new_text", Type: "string", Required: true},
				},
			},
		},
		call: editFile,
	},
	{
		Name:        "move_file",
		Description: "Move or rename one file. Parent directories are created. Fails if the destination exists.",
		Group:       "write",
		Params: []Param{
			{Name: "from", Type: "string", Required: true, Description: "The file to move."},
			{Name: "to", Type: "string", Required: true, Description: "Its new path, including the file name."},
		},
		call: moveFile,
	},
	{
		Name:        "delete_file",
		Description: "Permanently delete one file. A file that is not committed to git can't be recovered.",
		Group:       "write",
		Params: []Param{
			{Name: "path", Type: "string", Required: true},
		},
		call: deleteFile,
	},
	{
		Name:        "git_status",
		Description: "Show git status (short format with branch).",
		Group:       "git_read",
		call:        gitStatus,
	},
	{
		Name:        "git_diff",
		Description: "Show unstaged changes, or staged changes if staged=True.",
		Group:       "git_read",
		Params: []Param{
			{Name: "staged", Type: "boolean", Default: false},
			{Name: "ref", Type: "string", Description: "Optional commit or range to diff against (e.g. 'HEAD~1' or 'main..HEAD')."},
			{Name: "path", Type: "string", Description: "Optional file or directory path to restrict the diff."},
		},
		call: gitDiff,
	},
	{
		Name:        "git_log",
		Description: "Show the most recent commits.",
		Group:       "git_read",
		Params: []Param{
			{Name: "count", Type: "integer", Default: 10},
			{Name: "path", Type: "string", Description: "Optional file or directory path to show history for."},
		},
		call: gitLog,
	},
	{
		Name:        "git_commit",
		Description: "Stage the given paths and commit them with message. Does not push.",
		Group:       "git",
		Params: []Param{
			{Name: "message", Type: "string", Required: true},
			{Name: "paths", Type: "array", Items: "string", Required: true},
		},
		call: gitCommit,
	},
	{
		Name:        "git_branch",
		Description: "List, switch, create, or delete local git branches. Does not push or force-delete unmerged branches.",
		Group:       "git",
		Params: []Param{
			{Name: "action", Type: "string", Default: "list", Description: "One of 'list', 'switch', 'create', or 'delete'."},
			{Name: "name", Type: "string", Description: "Branch name (required for 'switch', 'create', and 'delete')."},
			{Name: "from", Type: "string", Description: "Optional starting branch or commit when action is 'create'."},
		},
		call: gitBranch,
	},
	{
		Name:        "go_build",
		Description: "Run 'go build ./...' in the repo.",
		Group:       "go",
		call:        goBuild,
	},
	{
		Name:        "go_test",
		Description: "Run 'go test ./...' in the repo.",
		Group:       "go",
		Params: []Param{
			{Name: "path", Type: "string", Description: "Optional package directory to test (e.g. 'internal/mcpserver' or 'internal/...'). Defaults to './...'."},
			{Name: "filter", Type: "string", Description: "Optional test name regex passed to 'go test -run'."},
		},
		call: goTest,
	},
	{
		Name:        "pytest",
		Description: "Run pytest in the repo (uses project .venv/venv automatically if present).",
		Group:       "python",
		Params: []Param{
			{Name: "path", Type: "string", Description: "Optional test file or directory (e.g. 'tests/test_api.py')."},
			{Name: "filter", Type: "string", Description: "Optional expression passed to 'pytest -k'."},
		},
		call: runPytest,
	},
	{
		Name:        "js_test",
		Description: "Run the test script in package.json (with npm, pnpm, yarn or bun, whichever the project uses).",
		Group:       "js",
		call:        runJSTest,
	},
}

func toolInGroup(t *Tool, group string) bool {
	return t.Group == group || (group == "git" && t.Group == "git_read")
}

// GroupTools returns the names of the tools in group.
func GroupTools(group string) []string {
	var names []string
	for _, t := range allTools {
		if toolInGroup(t, group) {
			names = append(names, t.Name)
		}
	}
	return names
}

// legacyTools are the built-in tools that the old Python server.py generator
// could emit. Newer tools like pytest, move_file and git_branch are excluded
// so user-defined tools with those names in a legacy server.py are kept as
// custom tools.
var legacyTools = map[string]bool{
	"read_file":      true,
	"list_directory": true,
	"search_content": true,
	"write_file":     true,
	"edit_file":      true,
	"git_status":     true,
	"git_diff":       true,
	"git_log":        true,
	"git_commit":     true,
	"go_build":       true,
	"go_test":        true,
}

// IsLegacyTool reports whether name is one of the built-in tools that legacy
// Python .mcp/server.py files could contain.
func IsLegacyTool(name string) bool {
	return legacyTools[name]
}

// CompleteGroups returns the legacy groups whose every tool is in names, and
// the names that are in no complete group (tools of an incomplete group, or
// tools that aren't legacy built-ins).
func CompleteGroups(names []string) (groups, rest []string) {
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	matched := map[string]bool{}
	inGroup := map[string]bool{}
	// Only evaluate legacy-compatible groups (never "python" or "js", which
	// server.py never generated). Evaluate "git" before "git_read" since "git" is a
	// superset of "git_read".
	evalOrder := []string{"read", "write", "git", "git_read", "go"}
	for _, g := range evalOrder {
		if g == "git_read" && matched["git"] {
			continue
		}
		req := GroupTools(g)
		covered := req
		switch g {
		case "git":
			// Accept the 4-tool v0.2 server.py git set (before git_branch existed).
			req = []string{"git_status", "git_diff", "git_log", "git_commit"}
		case "write":
			// server.py never had move_file or delete_file: they aren't missed
			// when they aren't there, and are the user's own when they are.
			req = []string{"write_file", "edit_file"}
			covered = req
		}
		all := true
		for _, n := range req {
			all = all && have[n]
		}
		if all {
			matched[g] = true
			for _, n := range covered {
				if have[n] {
					inGroup[n] = true
				}
			}
		}
	}
	for _, g := range Groups {
		if matched[g] {
			groups = append(groups, g)
		}
	}
	for _, n := range names {
		if !inGroup[n] {
			rest = append(rest, n)
		}
	}
	return groups, rest
}

func toolsFor(groups []string) ([]*Tool, error) {
	want := map[string]bool{}
	for _, g := range groups {
		known := false
		for _, k := range Groups {
			known = known || g == k
		}
		if !known {
			return nil, fmt.Errorf("unknown tool group %q (known: %s)", g, strings.Join(Groups, ", "))
		}
		want[g] = true
	}
	var tools []*Tool
	for _, t := range allTools {
		for g := range want {
			if toolInGroup(t, g) {
				tools = append(tools, t)
				break
			}
		}
	}
	return tools, nil
}

// decodeArgs checks that the required arguments are there and decodes args
// into v. Missing or null arguments are taken as {}. It returns an error
// text for the model, or "".
func decodeArgs(args json.RawMessage, v any, required ...string) string {
	trimmed := strings.TrimSpace(string(args))
	if trimmed == "" || trimmed == "null" {
		args = json.RawMessage("{}")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil {
		return "Error: arguments must be an object"
	}
	for _, r := range required {
		if raw, ok := m[r]; !ok || strings.TrimSpace(string(raw)) == "null" {
			return "Error: missing argument: " + r
		}
	}
	if err := json.Unmarshal(args, v); err != nil {
		return "Error: invalid arguments: " + err.Error()
	}
	return ""
}
