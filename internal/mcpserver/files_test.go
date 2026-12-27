package mcpserver

import (
	"fmt"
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

func TestReadAndSearchBlockSecretFiles(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".env":             "FROM_ENV=leak-token\n",
		".env.local":       "FROM_LOCAL=leak-token\n",
		".git/config":      "[remote]\nurl=leak-token\n",
		"server.key":       "PRIVATE KEY leak-token\n",
		"cert.pem":         "CERTIFICATE leak-token\n",
		"id_rsa":           "SSH KEY leak-token\n",
		"credentials.json": `{"token":"leak-token"}`,
		".env.example":     "EXAMPLE=example-token\n",
		"notes.txt":        "visible-token\n",
	})
	c := start(t, dir, []string{"read"})
	for _, p := range []string{".env", ".env.local", ".git/config", "server.key", "cert.pem", "id_rsa", "credentials.json"} {
		text, isErr := c.call("read_file", map[string]any{"path": p})
		if !isErr || !strings.Contains(text, "not allowed") {
			t.Errorf("read_file(%q) = %q, %v; want refusal", p, text, isErr)
		}
	}
	if text, isErr := c.call("read_file", map[string]any{"path": ".env.example"}); isErr || !strings.Contains(text, "example-token") {
		t.Errorf("read_file(.env.example) = %q, %v", text, isErr)
	}
	text, isErr := c.call("search_content", map[string]any{"path": ".", "query": "leak-token"})
	if isErr || strings.Contains(text, "leak-token") || text != "No matches." {
		t.Errorf("search_content leaked secret: %q %v", text, isErr)
	}
	text, isErr = c.call("search_content", map[string]any{"path": ".", "query": "example-token"})
	if isErr || !strings.Contains(text, ".env.example:1:") {
		t.Errorf("search_content(.env.example) = %q %v", text, isErr)
	}
	text, isErr = c.call("search_content", map[string]any{"path": ".", "query": "visible-token"})
	if isErr || !strings.Contains(text, "notes.txt:1:") {
		t.Errorf("search_content(notes.txt) = %q %v", text, isErr)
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
	if text, isErr := edit("a.txt", "two", "2"); !isErr || text != "Error: old_text found 2 times (at lines 1, 1; must be exactly 1)" {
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
	if text, isErr := edit("a.txt", "", "x"); !isErr || text != "Error: old_text must not be empty" {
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

	// Huge match count stops early at maxSearchHits and reports remaining matches.
	manyDir := t.TempDir()
	writeFiles(t, manyDir, map[string]string{
		"many.txt": strings.Repeat("match-"+strings.Repeat("x", 60)+"\n", 1500),
	})
	c2 := start(t, manyDir, []string{"read"})
	if text, isErr := c2.call("search_content", map[string]any{"path": ".", "query": "match-"}); isErr || !strings.HasSuffix(text, "\n... (500+ more matches; narrow path, glob or query)") {
		t.Errorf("expected capped search output, got len=%d err=%v tail=%q", len(text), isErr, text[max(0, len(text)-80):])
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

func TestListDirectoryDepthAndGlob(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"README.md":                  "hi",
		"cmd/mcp/main.go":            "package main",
		"internal/app/app.go":        "package app",
		"internal/app/deep/extra.go": "package deep",
		"node_modules/pkg/index.js":  "js",
		".git/config":                "[core]",
	})
	hasSymlink := os.Symlink("cmd", filepath.Join(dir, "cmd-link")) == nil

	c := start(t, dir, []string{"read"})

	// depth=2 shows direct children and their children, but does not descend into skipDirs or symlinked dirs.
	text, isErr := c.call("list_directory", map[string]any{"path": ".", "depth": 2})
	if isErr {
		t.Fatalf("depth=2 error: %s", text)
	}
	for _, want := range []string{".git/", "README.md", "cmd/", "cmd/mcp/", "internal/", "internal/app/", "node_modules/"} {
		if !strings.Contains("\n"+text+"\n", "\n"+want+"\n") {
			t.Errorf("depth=2 missing %q in:\n%s", want, text)
		}
	}
	for _, forbid := range []string{"node_modules/pkg", ".git/config", "cmd/mcp/main.go", "internal/app/app.go"} {
		if strings.Contains(text, forbid) {
			t.Errorf("depth=2 should not contain %q:\n%s", forbid, text)
		}
	}
	if hasSymlink {
		if !strings.Contains("\n"+text+"\n", "\ncmd-link/\n") {
			t.Errorf("depth=2 should list symlinked dir cmd-link/:\n%s", text)
		}
		if strings.Contains(text, "cmd-link/mcp") {
			t.Errorf("depth=2 must not descend into symlinked dir:\n%s", text)
		}
	}

	// depth=3 reaches cmd/mcp/main.go and internal/app/app.go, still skips skipDirs.
	text, isErr = c.call("list_directory", map[string]any{"path": ".", "depth": 3})
	if isErr {
		t.Fatalf("depth=3 error: %s", text)
	}
	if !strings.Contains(text, "cmd/mcp/main.go") || !strings.Contains(text, "internal/app/app.go") {
		t.Errorf("depth=3 missing expected files:\n%s", text)
	}
	if strings.Contains(text, "extra.go") || strings.Contains(text, "index.js") {
		t.Errorf("depth=3 went too deep or into skipDirs:\n%s", text)
	}

	// glob="*.go" with depth=4 finds only .go files.
	text, isErr = c.call("list_directory", map[string]any{"path": ".", "depth": 4, "glob": "*.go"})
	wantGo := "cmd/mcp/main.go\ninternal/app/app.go\ninternal/app/deep/extra.go"
	if isErr || text != wantGo {
		t.Errorf("glob=*.go = %q (err=%v), want %q", text, isErr, wantGo)
	}

	// Invalid glob pattern returns an error.
	if text, isErr := c.call("list_directory", map[string]any{"path": ".", "glob": "["}); !isErr || !strings.Contains(text, "invalid glob pattern") {
		t.Errorf("invalid glob = %q, %v", text, isErr)
	}

	// Cap at maxListEntries.
	cCap := start(t, dir, []string{"read"}, func(s *Server) { s.maxListEntries = 3 })
	text, isErr = cCap.call("list_directory", map[string]any{"path": ".", "depth": 3})
	if isErr || !strings.HasSuffix(text, "\n... (showing 3 entries; narrow path, depth or glob)") {
		t.Errorf("capped list = %q, %v", text, isErr)
	}
}

func TestReadFileLineRangesAndCap(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, fmt.Sprintf("line %d", i))
	}
	writeFiles(t, dir, map[string]string{
		"ten.txt":   strings.Join(lines, "\n") + "\n",
		"small.txt": "alpha\r\nbeta\r\n",
		"empty.txt": "",
	})
	c := start(t, dir, []string{"read"}, func(s *Server) { s.maxReadLines = 5 })

	// Small file without line range is returned byte-exact without footer.
	if text, isErr := c.call("read_file", map[string]any{"path": "small.txt"}); isErr || text != "alpha\r\nbeta\r\n" {
		t.Errorf("small file = %q, %v", text, isErr)
	}

	// File exceeding maxReadLines is capped at 5 lines with a clear footer.
	wantCap := "line 1\nline 2\nline 3\nline 4\nline 5\n... [mcp: truncated, showing lines 1-5 of 10; pass start_line and end_line to read more — use edit_file rather than write_file on partial reads]"
	if text, isErr := c.call("read_file", map[string]any{"path": "ten.txt"}); isErr || text != wantCap {
		t.Errorf("capped read =\n%q\nwant\n%q", text, wantCap)
	}

	// Explicit start_line and end_line slice cleanly.
	wantSlice := "line 3\nline 4\nline 5\n... [mcp: truncated, showing lines 3-5 of 10; pass start_line and end_line to read more — use edit_file rather than write_file on partial reads]"
	if text, isErr := c.call("read_file", map[string]any{"path": "ten.txt", "start_line": 3, "end_line": 5}); isErr || text != wantSlice {
		t.Errorf("slice 3-5 =\n%q\nwant\n%q", text, wantSlice)
	}

	// Reading from start_line=6 without end_line reads remaining lines up to maxReadLines.
	wantRest := "line 6\nline 7\nline 8\nline 9\nline 10\n... [mcp: truncated, showing lines 6-10 of 10; pass start_line and end_line to read more — use edit_file rather than write_file on partial reads]"
	if text, isErr := c.call("read_file", map[string]any{"path": "ten.txt", "start_line": 6}); isErr || text != wantRest {
		t.Errorf("slice 6.. =\n%q\nwant\n%q", text, wantRest)
	}

	// Invalid ranges return clear errors.
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"start 0", map[string]any{"path": "ten.txt", "start_line": 0}, "start_line must be >= 1"},
		{"end 0", map[string]any{"path": "ten.txt", "end_line": 0}, "end_line must be >= 1"},
		{"end < start", map[string]any{"path": "ten.txt", "start_line": 5, "end_line": 3}, "end_line must be >= start_line"},
		{"start > total", map[string]any{"path": "ten.txt", "start_line": 11}, "exceeds file length (10 lines)"},
		{"empty start > 1", map[string]any{"path": "empty.txt", "start_line": 2}, "exceeds file length (0 lines)"},
	} {
		text, isErr := c.call("read_file", tc.args)
		if !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("%s: got %q (err=%v), want substring %q", tc.name, text, isErr, tc.want)
		}
	}
}

func TestSearchContentGlobLongLinesAndCap(t *testing.T) {
	dir := t.TempDir()
	longLine := strings.Repeat("a", 2500) + "NEEDLE" + strings.Repeat("b", 2500)
	mediumLine := strings.Repeat("a", 150) + "MEDIUM_TARGET" + strings.Repeat("b", 150)
	writeFiles(t, dir, map[string]string{
		"a.go":      "package a\n// match 1\n// match 2\n",
		"b.go":      "package b\n// match 3\n// match 4\n// match 5\n",
		"notes.txt": "match in txt\n",
		"min.js":    longLine + "\n",
		"med.js":    mediumLine + "\n",
	})
	c := start(t, dir, []string{"read"}, func(s *Server) { s.maxSearchHits = 3 })

	// glob="*.go" excludes notes.txt, and hits are capped at 3 with +2 remaining.
	text, isErr := c.call("search_content", map[string]any{"path": ".", "query": "match", "glob": "*.go"})
	if isErr {
		t.Fatalf("search glob error: %s", text)
	}
	if strings.Contains(text, "notes.txt") {
		t.Errorf("glob=*.go matched notes.txt:\n%s", text)
	}
	if !strings.HasSuffix(text, "\n... (+2 more matches; narrow path, glob or query)") {
		t.Errorf("expected +2 more matches footer, got:\n%s", text)
	}

	// Long line is clipped around the match so the match stays visible and line stays compact.
	text, isErr = c.call("search_content", map[string]any{"path": ".", "query": "NEEDLE"})
	if isErr {
		t.Fatalf("long line search error: %s", text)
	}
	if !strings.Contains(text, "NEEDLE") || !strings.Contains(text, "...") {
		t.Errorf("clipped line missing NEEDLE or ellipsis: %q", text)
	}
	if len(text) > maxSearchLineRunes+40 {
		t.Errorf("clipped line too long (%d bytes): %q", len(text), text)
	}

	// Medium-length line (between maxSearchLineRunes and window margin) clips cleanly without panicking.
	text, isErr = c.call("search_content", map[string]any{"path": ".", "query": "MEDIUM_TARGET"})
	if isErr {
		t.Fatalf("medium line search error: %s", text)
	}
	if !strings.Contains(text, "MEDIUM_TARGET") || !strings.Contains(text, "...") {
		t.Errorf("clipped medium line missing MEDIUM_TARGET or ellipsis: %q", text)
	}

	// Empty query and invalid glob return errors.
	if text, isErr := c.call("search_content", map[string]any{"path": ".", "query": ""}); !isErr || !strings.Contains(text, "query must not be empty") {
		t.Errorf("empty query = %q, %v", text, isErr)
	}
	if text, isErr := c.call("search_content", map[string]any{"path": ".", "query": "match", "glob": "["}); !isErr || !strings.Contains(text, "invalid glob pattern") {
		t.Errorf("invalid glob = %q, %v", text, isErr)
	}
}

func TestEditFileBatchAtomicityAndLineHints(t *testing.T) {
	dir := t.TempDir()
	orig := "line1 alpha\nline2 dup\nline3 beta\nline4 gamma\nline5 dup\nline6 delta\n"
	writeFiles(t, dir, map[string]string{"a.txt": orig})
	c := start(t, dir, allGroups)

	// Duplicate old_text reports exact 1-based line numbers.
	text, isErr := c.call("edit_file", map[string]any{
		"path":     "a.txt",
		"old_text": "dup",
		"new_text": "DUP",
	})
	if !isErr || text != "Error: old_text found 2 times (at lines 2, 5; must be exactly 1)" {
		t.Errorf("dup line hints = %q, %v", text, isErr)
	}

	// Atomicity: if edit #2 fails, edit #1 must NOT be written to disk.
	text, isErr = c.call("edit_file", map[string]any{
		"path": "a.txt",
		"edits": []map[string]any{
			{"old_text": "alpha", "new_text": "ALPHA"},
			{"old_text": "does-not-exist", "new_text": "X"},
			{"old_text": "gamma", "new_text": "GAMMA"},
		},
	})
	if !isErr || text != "Error: edit 2: old_text found 0 times (must be exactly 1)" {
		t.Errorf("atomic failure = %q, %v", text, isErr)
	}
	if got := readBack(t, dir, "a.txt"); got != orig {
		t.Fatalf("file was modified despite failed batch edit:\n%s", got)
	}

	// Passing both old_text/new_text and edits is rejected.
	if text, isErr := c.call("edit_file", map[string]any{
		"path":     "a.txt",
		"old_text": "alpha",
		"new_text": "ALPHA",
		"edits":    []map[string]any{{"old_text": "beta", "new_text": "BETA"}},
	}); !isErr || !strings.Contains(text, "not both") {
		t.Errorf("both modes = %q, %v", text, isErr)
	}

	// 3 edits in one call succeed atomically (including deletion with empty new_text).
	text, isErr = c.call("edit_file", map[string]any{
		"path": "a.txt",
		"edits": []map[string]any{
			{"old_text": "alpha", "new_text": "ALPHA"},
			{"old_text": "line3 beta\n", "new_text": ""},
			{"old_text": "gamma", "new_text": "GAMMA"},
		},
	})
	if isErr || text != "Applied 3 edits to a.txt" {
		t.Fatalf("batch edit = %q, %v", text, isErr)
	}
	want := "line1 ALPHA\nline2 dup\nline4 GAMMA\nline5 dup\nline6 delta\n"
	if got := readBack(t, dir, "a.txt"); got != want {
		t.Errorf("after batch edit =\n%q\nwant\n%q", got, want)
	}
}

func TestReadFileCharCapReportsActualEndLine(t *testing.T) {
	dir := t.TempDir()
	// 20 lines of 5,000 chars each (including '\n') = 100,000 chars total.
	line := strings.Repeat("a", 4999) + "\n"
	writeFiles(t, dir, map[string]string{
		"wide.txt": strings.Repeat(line, 20),
	})
	c := start(t, dir, []string{"read"})

	text, isErr := c.call("read_file", map[string]any{"path": "wide.txt"})
	if isErr {
		t.Fatalf("read_file wide.txt error: %s", text)
	}
	wantFooter := "\n... [mcp: truncated, showing lines 1-10 of 20; pass start_line and end_line to read more — use edit_file rather than write_file on partial reads]"
	if !strings.HasSuffix(text, wantFooter) {
		t.Errorf("expected footer %q, got tail %q", wantFooter, text[max(0, len(text)-180):])
	}
}
