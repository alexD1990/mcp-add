package mcpserver

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// tree lists every path under dir with the content of the files, so a test
// can tell whether anything at all changed.
func tree(t *testing.T, dir string) string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		line := filepath.ToSlash(rel) + " " + d.Type().String()
		if d.Type().IsRegular() {
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			line += " " + string(data)
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func entryNames(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return strings.Join(names, ",")
}

func TestMoveFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "A", "d/b.txt": "B"})
	c := start(t, dir, allGroups)
	for _, m := range []struct{ from, to, want string }{
		{"a.txt", "a2.txt", "a2.txt"},
		{"a2.txt", "new/deep/a.txt", "new/deep/a.txt"},
		{"/new/deep/a.txt", `d\a.txt`, "d/a.txt"},
	} {
		text, isErr := c.call("move_file", map[string]any{"from": m.from, "to": m.to})
		if isErr || !strings.HasSuffix(text, "to "+m.want) {
			t.Errorf("move %s to %s: %q %v", m.from, m.to, text, isErr)
		}
		if got := readBack(t, dir, m.want); got != "A" {
			t.Errorf("%s = %q", m.want, got)
		}
		old, _ := cleanRel(m.from)
		if _, err := os.Lstat(filepath.Join(dir, old)); !os.IsNotExist(err) {
			t.Errorf("%s is still there", m.from)
		}
	}
	if got := readBack(t, dir, "d/b.txt"); got != "B" {
		t.Errorf("d/b.txt = %q", got)
	}
}

// Renaming Foo.ts to foo.ts must work where both names mean the same file.
func TestMoveFileCaseOnly(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"Foo.ts": "x"})
	_, err := os.Stat(filepath.Join(dir, "foo.ts"))
	t.Logf("file system ignores case: %v", err == nil)

	c := start(t, dir, allGroups)
	if text, isErr := c.call("move_file", map[string]any{"from": "Foo.ts", "to": "foo.ts"}); isErr {
		t.Fatalf("%q", text)
	}
	if got := entryNames(t, dir); got != "foo.ts" {
		t.Errorf("names on disk: %s", got)
	}
	if got := readBack(t, dir, "foo.ts"); got != "x" {
		t.Errorf("content %q", got)
	}
}

func TestMoveAndDeleteRefusals(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"secret.txt": "s"})
	writeFiles(t, dir, map[string]string{
		"a.txt":            "A",
		"b.txt":            "B",
		"full/x.txt":       "X",
		".git/config":      "[core]",
		".mcp/config.json": "{}",
		".mcp/tools.json":  "{}",
	})
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	links := os.Symlink("a.txt", filepath.Join(dir, "link")) == nil &&
		os.Symlink(outside, filepath.Join(dir, "out")) == nil &&
		os.Symlink(".mcp", filepath.Join(dir, "sneaky")) == nil
	before := tree(t, dir)
	c := start(t, dir, allGroups)

	refuse := func(tool string, args map[string]any, want string) {
		t.Helper()
		text, isErr := c.call(tool, args)
		if !isErr || !strings.Contains(text, want) {
			t.Errorf("%s %v = %q %v, want an error with %q", tool, args, text, isErr, want)
		}
	}
	mv := func(from, to, want string) {
		t.Helper()
		refuse("move_file", map[string]any{"from": from, "to": to}, want)
	}
	mv("a.txt", "a.txt", "same path")
	mv("a.txt", "./full/../a.txt", "same path")
	mv("a.txt", "b.txt", "already exists")
	mv("a.txt", "full", "already exists")
	mv("a.txt", "newdir/", "must include the file name")
	mv("a.txt", ".", "already exists")
	refuse("move_file", map[string]any{"from": "a.txt"}, "to")

	// Paths that can't be moved from, moved to or deleted.
	bad := map[string]string{
		"../x.txt": errOutside, "d/../../x.txt": errOutside, `C:\x.txt`: errOutside, "c:x.txt": errOutside,
		".git/config": "not allowed", ".mcp/config.json": "not allowed", ".mcp/tools.json": "not allowed",
		".MCP/config.json": "not allowed", ".mcp./new": "not allowed", ".git /new": "not allowed",
		"sub/.mcp/new": "not allowed",
	}
	if links {
		bad["out/secret.txt"] = errOutside
		bad["sneaky/tools.json"] = "not allowed"
	}
	for p, want := range bad {
		mv(p, "moved.txt", want)
		mv("a.txt", p, want)
		refuse("delete_file", map[string]any{"path": p}, want)
	}
	// Things that aren't regular files.
	notFiles := map[string]string{
		"missing.txt": "file not found", "full": "is a directory", "empty": "is a directory", ".": "is a directory", "": "is a directory",
	}
	if links {
		notFiles["link"] = "not a regular file"
	}
	for p, want := range notFiles {
		mv(p, "moved.txt", want)
		refuse("delete_file", map[string]any{"path": p}, want)
	}

	if after := tree(t, dir); after != before {
		t.Errorf("a refused call changed the folder\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if got := readBack(t, outside, "secret.txt"); got != "s" {
		t.Errorf("file outside changed: %q", got)
	}
}

func TestDeleteFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"d/a.txt": "A", "d/b.txt": "B"})
	c := start(t, dir, allGroups)
	if text, isErr := c.call("delete_file", map[string]any{"path": "d/a.txt"}); isErr || text != "Deleted d/a.txt" {
		t.Errorf("%q %v", text, isErr)
	}
	if got := entryNames(t, filepath.Join(dir, "d")); got != "b.txt" {
		t.Errorf("left in d: %s", got)
	}
}

func TestCommitMovedAndDeletedFiles(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{"old.txt": "content\n", "gone.txt": "bye\n"})
	gitOut(t, dir, "add", ".")
	gitOut(t, dir, "commit", "-q", "-m", "files")
	c := start(t, dir, allGroups)

	must := func(tool string, args map[string]any) {
		t.Helper()
		if text, isErr := c.call(tool, args); isErr || strings.HasPrefix(text, "exit code") {
			t.Fatalf("%s: %q", tool, text)
		}
	}
	must("move_file", map[string]any{"from": "old.txt", "to": "sub/new.txt"})
	must("git_commit", map[string]any{"message": "move", "paths": []string{"old.txt", "sub/new.txt"}})
	must("delete_file", map[string]any{"path": "gone.txt"})
	must("git_commit", map[string]any{"message": "delete", "paths": []string{"gone.txt"}})

	if got := gitOut(t, dir, "ls-files"); got != "README.md\nsub/new.txt" {
		t.Errorf("tracked files:\n%s", got)
	}
	if got := gitOut(t, dir, "status", "--porcelain"); got != "" {
		t.Errorf("left uncommitted:\n%s", got)
	}
}
