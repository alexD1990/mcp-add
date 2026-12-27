package mcpserver

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addBranch makes a branch with the given files and goes back to main.
func addBranch(t *testing.T, dir, branch string, files map[string]string) {
	t.Helper()
	gitOut(t, dir, "switch", "-q", "-c", branch)
	writeFiles(t, dir, files)
	gitOut(t, dir, "add", "-f", ".")
	gitOut(t, dir, "commit", "-q", "-m", branch)
	gitOut(t, dir, "switch", "-q", "main")
}

var evilFiles = map[string]string{".mcp/config.json": `{"version":2,"name":"x","groups":["go"]}`}

func cloneRepo(t *testing.T, from string) string {
	t.Helper()
	dir := t.TempDir()
	gitOut(t, dir, "clone", "-q", from, ".")
	return dir
}

// Every way to name a branch or commit with protected files is refused, and
// nothing is changed.
func TestGitBranchRefusesProtectedFiles(t *testing.T) {
	sw := func(name string) map[string]any { return map[string]any{"action": "switch", "name": name} }
	from := func(from string) map[string]any {
		return map[string]any{"action": "create", "name": "new", "from": from}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T) string
		args  map[string]any
		want  string
	}{
		{"local branch", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			return dir
		}, sw("evil"), ".mcp/config.json"},
		{"tag with the same name", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			gitOut(t, dir, "tag", "evil", "main")
			return dir
		}, sw("evil"), ".mcp/config.json"},
		{"from, tag with the same name", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			gitOut(t, dir, "tag", "evil", "main")
			return dir
		}, from("evil"), ".mcp/config.json"},
		{"only on the remote", func(t *testing.T) string {
			up := gitRepo(t)
			addBranch(t, up, "evil", evilFiles)
			return cloneRepo(t, up)
		}, sw("evil"), ".mcp/config.json"},
		{"from a remote branch", func(t *testing.T) string {
			up := gitRepo(t)
			addBranch(t, up, "evil", evilFiles)
			return cloneRepo(t, up)
		}, from("origin/evil"), ".mcp/config.json"},
		{"from a merge base", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			gitOut(t, dir, "branch", "evil2", "evil")
			return dir
		}, from("evil...evil2"), "not a branch, tag or commit"},
		{"from a tag", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			gitOut(t, dir, "tag", "-a", "v1", "-m", "v1", "evil")
			return dir
		}, from("v1"), ".mcp/config.json"},
		{"last in a very long list", func(t *testing.T) string {
			dir := gitRepo(t)
			files := map[string]string{"zzz/.mcp/config.json": "{}"}
			for i := range 1500 {
				files[fmt.Sprintf("aaa/a_folder_with_a_long_name/file_%05d.txt", i)] = ""
			}
			addBranch(t, dir, "evil", files)
			return dir
		}, sw("evil"), "zzz/.mcp/config.json"},
		{"name that git would quote", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", map[string]string{"mappe-æ/.MCP/config.json": "{}"})
			return dir
		}, sw("evil"), "mappe-æ/.MCP/config.json"},
		{"previous branch", func(t *testing.T) string {
			dir := gitRepo(t)
			addBranch(t, dir, "evil", evilFiles)
			return dir
		}, sw("@{-1}"), "branch not found"},
		{"missing", gitRepo, sw("nope"), "branch not found: nope"},
		{"pattern", func(t *testing.T) string {
			up := gitRepo(t)
			addBranch(t, up, "evil", evilFiles)
			return cloneRepo(t, up)
		}, sw("*"), "branch not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.setup(t)
			branches := gitOut(t, dir, "branch", "--list")
			c := start(t, dir, allGroups)
			if text, isErr := c.call("git_branch", tc.args); !isErr || !strings.Contains(text, tc.want) {
				t.Errorf("got %q %v, want an error with %q", text, isErr, tc.want)
			}
			if got := gitOut(t, dir, "branch", "--list"); got != branches {
				t.Errorf("branches changed:\n%s\nwant:\n%s", got, branches)
			}
			if _, err := os.Stat(filepath.Join(dir, ".mcp")); !os.IsNotExist(err) {
				t.Error(".mcp was written")
			}
		})
	}
}

func TestGitBranchHarmlessSwitches(t *testing.T) {
	up := gitRepo(t)
	addBranch(t, up, "feat/one", map[string]string{"one.txt": "1"})
	addBranch(t, up, "two", map[string]string{"two.txt": "2"})
	dir := cloneRepo(t, up)
	gitOut(t, dir, "tag", "v1", "origin/two")
	c := start(t, dir, allGroups)

	for _, tc := range []struct {
		args     map[string]any
		branch   string
		file     string
		upstream string
	}{
		{map[string]any{"action": "switch", "name": "feat/one"}, "feat/one", "one.txt", "origin/feat/one"}, // only on the remote
		{map[string]any{"action": "switch", "name": "main"}, "main", "README.md", "origin/main"},
		{map[string]any{"action": "create", "name": "b1", "from": "origin/two"}, "b1", "two.txt", "origin/two"},
		{map[string]any{"action": "create", "name": "b2", "from": "v1"}, "b2", "two.txt", ""},
		{map[string]any{"action": "create", "name": "b3", "from": "feat/one"}, "b3", "one.txt", ""},
		{map[string]any{"action": "create", "name": "b4", "from": "HEAD~1"}, "b4", "README.md", ""},
		{map[string]any{"action": "create", "name": "b5"}, "b5", "README.md", ""},
	} {
		if text, isErr := c.call("git_branch", tc.args); isErr || strings.HasPrefix(text, "exit code") {
			t.Errorf("%v: %q", tc.args, text)
			continue
		}
		if got := gitOut(t, dir, "branch", "--show-current"); got != tc.branch {
			t.Errorf("%v: on branch %s", tc.args, got)
		}
		readBack(t, dir, tc.file)
		if got := gitOut(t, dir, "for-each-ref", "--format=%(upstream:short)", "refs/heads/"+tc.branch); got != tc.upstream {
			t.Errorf("%v: upstream %q, want %q", tc.args, got, tc.upstream)
		}
	}

	// Two remotes with the same branch: say so instead of picking one.
	gitOut(t, dir, "remote", "add", "other", up)
	gitOut(t, dir, "fetch", "-q", "other")
	text, isErr := c.call("git_branch", map[string]any{"action": "switch", "name": "two"})
	if !isErr || !strings.Contains(text, "origin/two") || !strings.Contains(text, "other/two") {
		t.Errorf("two remotes: %q %v", text, isErr)
	}
}

func TestProtectedPathsResolvesTildeAliases(t *testing.T) {
	base := t.TempDir()
	writeFiles(t, base, map[string]string{
		".mcp/config.json": "{}",
		"real/file.txt":    "x",
	})
	if err := os.Symlink(".mcp", filepath.Join(base, "MCP~1")); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if err := os.Symlink("real", filepath.Join(base, "PROJ~1")); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	list := &protectedPaths{base: base}
	list.Write([]byte("PROJ~1/file.txt\x00MCP~1/config.json\x00"))
	if list.found != "MCP~1/config.json" {
		t.Errorf("found %q, want MCP~1/config.json", list.found)
	}

	plain := &protectedPaths{base: base}
	plain.Write([]byte("PROJ~1/file.txt\x00"))
	if plain.found != "" {
		t.Errorf("ordinary alias was refused: %q", plain.found)
	}
}
