package mcpserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readBack(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
}

func TestCleanRel(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", ".", true},
		{"/", ".", true},
		{".", ".", true},
		{"./", ".", true},
		{"a/b.txt", "a/b.txt", true},
		{"/etc/passwd", "etc/passwd", true}, // relative to the folder, like Python's lstrip("/")
		{"//x", "x", true},
		{`cmd\mcp\main.go`, "cmd/mcp/main.go", true},
		{"a/../b", "b", true},
		{"a/./b/", "a/b", true},
		{"..", "", false},
		{"../x", "", false},
		{"a/../../x", "", false},
		{`..\x`, "", false},
		{"C:/Windows/win.ini", "", false},
		{`c:\x`, "", false},
		{"C:", "", false},
	} {
		got, ok := cleanRel(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("cleanRel(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"a.txt":     "hello\n",
		"crlf.txt":  "one\r\ntwo\r\n",
		"bad.bin":   "ok \xff\xfe end",
		"sub/b.txt": "b",
	})
	c := start(t, dir, []string{"read"})
	for _, tc := range []struct {
		path, want string
		isErr      bool
	}{
		{"a.txt", "hello\n", false},
		{"/a.txt", "hello\n", false},
		{`sub\b.txt`, "b", false},
		{"crlf.txt", "one\r\ntwo\r\n", false},
		{"bad.bin", "ok \uFFFD end", false},
		{"sub", "Error: not a file: sub", true},
		{"missing.txt", "Error: not a file: missing.txt", true},
		{"../x", errOutside, true},
		{"C:/Windows/win.ini", errOutside, true},
	} {
		text, isErr := c.call("read_file", map[string]any{"path": tc.path})
		if text != tc.want || isErr != tc.isErr {
			t.Errorf("read_file(%q) = %q, %v; want %q, %v", tc.path, text, isErr, tc.want, tc.isErr)
		}
	}
}

func TestSymlinksOutsideAreRefused(t *testing.T) {
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"secret.txt": "secret", "d/x.txt": "secret"})
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"in.txt": "in"})
	symlink(t, filepath.Join(outside, "secret.txt"), filepath.Join(dir, "file-link"))
	symlink(t, filepath.Join(outside, "d"), filepath.Join(dir, "dir-link"))
	symlink(t, "../"+filepath.Base(outside), filepath.Join(dir, "rel-link"))

	c := start(t, dir, allGroups)
	for _, tc := range []struct{ tool, path string }{
		{"read_file", "file-link"},
		{"read_file", "dir-link/x.txt"},
		{"list_directory", "dir-link"},
		{"search_content", "dir-link"},
		{"write_file", "file-link"},
		{"write_file", "dir-link/new.txt"},
		{"edit_file", "file-link"},
	} {
		args := map[string]any{"path": tc.path, "query": "secret", "content": "x", "old_text": "secret", "new_text": "x"}
		text, isErr := c.call(tc.tool, args)
		if !isErr || strings.Contains(text, "secret") && tc.tool != "edit_file" {
			t.Errorf("%s(%q) = %q, %v; want an error", tc.tool, tc.path, text, isErr)
		}
	}
	if got := readBack(t, outside, "secret.txt"); got != "secret" {
		t.Errorf("outside file changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "d", "new.txt")); err == nil {
		t.Error("a file was created outside the folder")
	}
	// A search from the top must not follow them either.
	text, _ := c.call("search_content", map[string]any{"path": ".", "query": "secret"})
	if text != "No matches." {
		t.Errorf("search followed a link out: %q", text)
	}
}

func TestSymlinksInsideAreFollowed(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"real/a.txt": "inside"})
	symlink(t, "real", filepath.Join(dir, "alias"))
	c := start(t, dir, allGroups)
	if text, _ := c.call("read_file", map[string]any{"path": "alias/a.txt"}); text != "inside" {
		t.Errorf("read through inside link: %q", text)
	}
	if text, _ := c.call("list_directory", map[string]any{"path": "."}); text != "alias/\nreal/" {
		t.Errorf("list: %q", text)
	}
}

func TestWritesInsideGitAndMcpAreRefused(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".git/config":      "[core]",
		".mcp/config.json": "{}",
		"ok.txt":           "fine",
	})
	paths := []string{
		".git/config", ".git/hooks/pre-commit", "/.git/config", `.git\config`,
		".GIT/config", ".Mcp/config.json",
		".mcp/config.json", ".mcp/server.py", ".mcp",
		"sub/.mcp/x", "sub/.git/x",
	}
	// Links inside the folder that point into .git or .mcp (where the OS
	// lets us make them).
	if os.Symlink(".git", filepath.Join(dir, "sneaky")) == nil &&
		os.Symlink(filepath.Join(".mcp", "config.json"), filepath.Join(dir, "cfg")) == nil {
		paths = append(paths, "sneaky/config", "sneaky/new-hook", "cfg")
	}
	c := start(t, dir, allGroups)

	for _, p := range paths {
		for _, tool := range []string{"write_file", "edit_file"} {
			text, isErr := c.call(tool, map[string]any{"path": p, "content": "pwned", "old_text": "{}", "new_text": "pwned"})
			if !isErr || !strings.Contains(text, "is not allowed") {
				t.Errorf("%s(%q) = %q, %v; want refused", tool, p, text, isErr)
			}
		}
	}
	if got := readBack(t, dir, ".git/config"); got != "[core]" {
		t.Errorf(".git/config changed: %q", got)
	}
	if got := readBack(t, dir, ".mcp/config.json"); got != "{}" {
		t.Errorf(".mcp/config.json changed: %q", got)
	}
	// Reading is fine.
	if text, isErr := c.call("read_file", map[string]any{"path": ".mcp/config.json"}); isErr || text != "{}" {
		t.Errorf("read .mcp: %q", text)
	}
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"d/x.txt": "x"})
	c := start(t, dir, allGroups)

	text, isErr := c.call("write_file", map[string]any{"path": "new/deep/f.txt", "content": "æøå"})
	if isErr || text != "Wrote 3 chars to new/deep/f.txt" {
		t.Errorf("got %q %v", text, isErr)
	}
	if got := readBack(t, dir, "new/deep/f.txt"); got != "æøå" {
		t.Errorf("content %q", got)
	}
	if text, _ := c.call("write_file", map[string]any{"path": `/d\x.txt`, "content": ""}); text != "Wrote 0 chars to d/x.txt" {
		t.Errorf("overwrite: %q", text)
	}
	if got := readBack(t, dir, "d/x.txt"); got != "" {
		t.Errorf("not overwritten: %q", got)
	}
	if text, isErr := c.call("write_file", map[string]any{"path": "d", "content": "x"}); !isErr || text != "Error: is a directory: d" {
		t.Errorf("dir: %q", text)
	}
	if text, isErr := c.call("write_file", map[string]any{"path": "../escape.txt", "content": "x"}); !isErr || text != errOutside {
		t.Errorf("escape: %q", text)
	}
	if text, isErr := c.call("write_file", map[string]any{"path": "d/x.txt/sub", "content": "x"}); !isErr {
		t.Errorf("file as folder: %q", text)
	}
}

func TestEditFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"a.txt":    "one two two three",
		"crlf.txt": "line one\r\nline two\r\nline three\r\n",
		"lf.txt":   "line one\nline two\n",
		"bin.txt":  "keep \xff here\nchange me\n",
	})
	if runtime.GOOS != "windows" {
		if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := start(t, dir, allGroups)

	edit := func(path, old, new string) (string, bool) {
		return c.call("edit_file", map[string]any{"path": path, "old_text": old, "new_text": new})
	}
	if text, isErr := edit("a.txt", "one", "1"); isErr || text != "Edited a.txt" {
		t.Errorf("once: %q", text)
	}
	if text, isErr := edit("a.txt", "two", "2"); !isErr || text != "Error: old_text found 2 times (must be exactly 1)" {
		t.Errorf("twice: %q", text)
	}
	if text, isErr := edit("a.txt", "nine", "9"); !isErr || text != "Error: old_text found 0 times (must be exactly 1)" {
		t.Errorf("none: %q", text)
	}
	if got := readBack(t, dir, "a.txt"); got != "1 two two three" {
		t.Errorf("a.txt = %q", got)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, "a.txt")); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode changed to %v", fi.Mode().Perm())
		}
	}

	// The model sends \n against a \r\n file: the edit fits the file's style.
	if text, isErr := edit("crlf.txt", "line one\nline two", "first\nsecond\r\nthird"); isErr {
		t.Errorf("crlf: %q", text)
	}
	if got := readBack(t, dir, "crlf.txt"); got != "first\r\nsecond\r\nthird\r\nline three\r\n" {
		t.Errorf("crlf.txt = %q", got)
	}
	// A \n file stays \n.
	if _, isErr := edit("lf.txt", "line one\nline two", "a\nb"); isErr {
		t.Error("lf edit failed")
	}
	if got := readBack(t, dir, "lf.txt"); got != "a\nb\n" {
		t.Errorf("lf.txt = %q", got)
	}
	// Bytes outside the edit are left alone, even if they aren't UTF-8.
	if _, isErr := edit("bin.txt", "change me", "changed"); isErr {
		t.Error("bin edit failed")
	}
	if got := readBack(t, dir, "bin.txt"); got != "keep \xff here\nchanged\n" {
		t.Errorf("bin.txt = %q", got)
	}
	if text, isErr := edit("missing.txt", "a", "b"); !isErr || text != "Error: not a file: missing.txt" {
		t.Errorf("missing: %q", text)
	}
	if text, isErr := edit("a.txt", "", "x"); !isErr || !strings.HasPrefix(text, "Error: old_text found") {
		t.Errorf("empty old_text: %q", text)
	}
}

func TestListDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"b.txt": "", "a/x": "", "C.md": "", "sub/empty/.keep": ""})
	c := start(t, dir, []string{"read"})
	for _, tc := range []struct{ path, want string }{
		{".", "C.md\na/\nb.txt\nsub/"},
		{"", "C.md\na/\nb.txt\nsub/"},
		{"/", "C.md\na/\nb.txt\nsub/"},
		{"sub", "empty/"},
		{"sub/empty", ".keep"},
	} {
		if text, isErr := c.call("list_directory", map[string]any{"path": tc.path}); isErr || text != tc.want {
			t.Errorf("list(%q) = %q, %v; want %q", tc.path, text, isErr, tc.want)
		}
	}
	if text, isErr := c.call("list_directory", map[string]any{"path": "b.txt"}); !isErr || text != "Error: not a directory: b.txt" {
		t.Errorf("file: %q", text)
	}
	if text, isErr := c.call("list_directory", map[string]any{"path": ".."}); !isErr || text != errOutside {
		t.Errorf("escape: %q", text)
	}
}

func TestSearchContent(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"a.go":                  "package a\n// needle here\n",
		"sub/b.txt":             "no\nneedle again\r\nmore\r\n",
		"node_modules/x.js":     "needle",
		".git/config":           "needle",
		"pkg/dist/out.js":       "needle",
		"bin":                   "needle in a file called bin", // only folders are skipped
		"binary.dat":            "needle \xff\xfe",
		"empty.txt":             "",
		"deep/er/c.md":          "a needle",
		".venv/lib/site.py":     "needle",
		"deep/__pycache__/x.py": "needle",
	})
	c := start(t, dir, []string{"read"})
	text, isErr := c.call("search_content", map[string]any{"path": ".", "query": "needle"})
	want := "a.go:2: // needle here\nbin:1: needle in a file called bin\ndeep/er/c.md:1: a needle\nsub/b.txt:2: needle again"
	if isErr || text != want {
		t.Errorf("search . =\n%s\nwant\n%s", text, want)
	}
	if text, _ := c.call("search_content", map[string]any{"path": "sub", "query": "needle"}); text != "sub/b.txt:2: needle again" {
		t.Errorf("search sub = %q", text)
	}
	if text, _ := c.call("search_content", map[string]any{"path": ".git", "query": "needle"}); text != "No matches." {
		t.Errorf("search inside .git = %q", text)
	}
	if text, _ := c.call("search_content", map[string]any{"path": ".", "query": "zzz"}); text != "No matches." {
		t.Errorf("no hits = %q", text)
	}
	if text, isErr := c.call("search_content", map[string]any{"path": "a.go", "query": "x"}); !isErr || text != "Error: not a directory: a.go" {
		t.Errorf("file = %q", text)
	}
}

func TestCheckWriteNewPathThroughLink(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{".mcp/config.json": "{}", "src/a.txt": "a"})
	symlink(t, ".mcp", filepath.Join(dir, "m"))
	s, err := New(dir, "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for rel, blocked := range map[string]bool{
		"src/a.txt":           false,
		"src/new/deeper/x.go": false,
		"m/new.txt":           true,
		"m/new/deeper/x":      true,
		"src/.git/x":          true,
		".":                   false,
	} {
		msg := s.checkWrite(rel)
		if (msg != "") != blocked {
			t.Errorf("checkWrite(%q) = %q, want blocked=%v", rel, msg, blocked)
		}
	}
}

func TestBaseThroughSymlink(t *testing.T) {
	// The folder itself may be reached through a link (/var → /private/var
	// on macOS): writing must still work.
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	symlink(t, real, link)
	c := start(t, link, allGroups)
	if text, isErr := c.call("write_file", map[string]any{"path": "x/y.txt", "content": "ok"}); isErr {
		t.Fatal(text)
	}
	if got := readBack(t, real, "x/y.txt"); got != "ok" {
		t.Errorf("got %q", got)
	}
	if text, isErr := c.call("write_file", map[string]any{"path": ".git/x", "content": "x"}); !isErr {
		t.Errorf(".git through linked base: %q", text)
	}
}

func TestWindowsTrailingDotsAndSpacesBlocked(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{".mcp/config.json": "{}", "ok.txt": "ok"})
	c := start(t, dir, allGroups)

	for _, p := range []string{
		".git./config",
		".mcp./config.json",
		"sub/.mcp./secret.txt",
		"sub/.git./hooks/pre-commit",
		".git /config",
		".MCP. /config.json",
	} {
		for _, tool := range []string{"write_file", "edit_file"} {
			text, isErr := c.call(tool, map[string]any{
				"path": p, "content": "bad", "old_text": "{}", "new_text": "bad",
			})
			if !isErr || !strings.Contains(text, "is not allowed") {
				t.Errorf("%s(%q) = %q, %v; want not allowed", tool, p, text, isErr)
			}
		}
	}
}

func TestFileSizeLimitsAndSearchBounds(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"small.txt":         "find needle here\n",
		"big.txt":           strings.Repeat("needle\n", 100), // 700 bytes
		"nul.bin":           "needle\x00hidden\n",
		"utf32.bin":         "\xff\xfe\x00\x00n\x00\x00\x00",
		"target/out.rs":     "needle in rust target",
		"build/bundle.js":   "needle in build",
		".next/cache.json":  "needle in next",
		"vendor/mod/pkg.go": "needle in vendor",
	})
	c := start(t, dir, allGroups, func(s *Server) { s.maxFileBytes = 256 })

	if text, isErr := c.call("read_file", map[string]any{"path": "small.txt"}); isErr || !strings.Contains(text, "needle") {
		t.Errorf("small read: %q %v", text, isErr)
	}
	if text, isErr := c.call("read_file", map[string]any{"path": "big.txt"}); !isErr || !strings.Contains(text, "file too large") {
		t.Errorf("big read: %q %v", text, isErr)
	}
	if text, isErr := c.call("edit_file", map[string]any{"path": "big.txt", "old_text": "needle", "new_text": "x"}); !isErr || !strings.Contains(text, "file too large") {
		t.Errorf("big edit: %q %v", text, isErr)
	}
	if text, isErr := c.call("search_content", map[string]any{"path": ".", "query": "needle"}); isErr || text != "small.txt:1: find needle here" {
		t.Errorf("search with bounds = %q, %v", text, isErr)
	}

	// Huge match count stops early and truncates cleanly at maxOutput.
	manyDir := t.TempDir()
	writeFiles(t, manyDir, map[string]string{
		"many.txt": strings.Repeat("match-" + strings.Repeat("x", 60) + "\n", 1500),
	})
	c2 := start(t, manyDir, []string{"read"})
	if text, isErr := c2.call("search_content", map[string]any{"path": ".", "query": "match-"}); isErr || !strings.HasSuffix(text, "\n... (truncated)") {
		t.Errorf("expected truncated search output, got len=%d err=%v", len(text), isErr)
	}
}

func TestConcurrentEditsSameFile(t *testing.T) {
	dir := t.TempDir()
	const n = 15
	var lines []string
	for i := 0; i < n; i++ {
		lines = append(lines, "slot-"+string(rune('A'+i)))
	}
	writeFiles(t, dir, map[string]string{"shared.txt": strings.Join(lines, "\n") + "\n"})
	c := start(t, dir, allGroups)

	for i := 0; i < n; i++ {
		tag := string(rune('A' + i))
		c.request(100+i, "tools/call", map[string]any{
			"name": "edit_file",
			"arguments": map[string]any{
				"path":     "shared.txt",
				"old_text": "slot-" + tag,
				"new_text": "done-" + tag,
			},
		})
	}
	for i := 0; i < n; i++ {
		m := c.recv()
		r := field[callResult](t, m["result"])
		if r.IsError {
			t.Errorf("edit %s failed: %s", m["id"], r.Content[0].Text)
		}
	}
	got := readBack(t, dir, "shared.txt")
	for i := 0; i < n; i++ {
		tag := string(rune('A' + i))
		if !strings.Contains(got, "done-"+tag) || strings.Contains(got, "slot-"+tag) {
			t.Fatalf("lost concurrent edit for %s:\n%s", tag, got)
		}
	}
}
