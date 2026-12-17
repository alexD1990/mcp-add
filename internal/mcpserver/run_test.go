package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTruncate(t *testing.T) {
	short := strings.Repeat("a", maxOutput)
	if truncate(short) != short {
		t.Error("text at the limit must not be cut")
	}
	long := strings.Repeat("a", maxOutput-1) + "æøå"
	got := truncate(long)
	if !utf8.ValidString(got) {
		t.Fatal("cut inside a character")
	}
	if want := strings.Repeat("a", maxOutput-1) + "æ\n... (truncated)"; got != want {
		t.Errorf("got ...%q", got[len(got)-30:])
	}
}

// gitRepo makes a git repository with one commit, or skips without git.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"README.md": "hi\n"})
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "README.md"},
		{"commit", "-q", "-m", "first"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestGitTools(t *testing.T) {
	dir := gitRepo(t)
	c := start(t, dir, allGroups)

	if text, isErr := c.call("git_status", nil); isErr || text != "## main" {
		t.Errorf("status clean: %q", text)
	}
	writeFiles(t, dir, map[string]string{"README.md": "hi\nthere\n", "new.txt": "new"})
	if text, _ := c.call("git_status", map[string]any{}); text != "## main\n M README.md\n?? new.txt" {
		t.Errorf("status: %q", text)
	}
	if text, _ := c.call("git_diff", nil); !strings.Contains(text, "+there") {
		t.Errorf("diff: %q", text)
	}
	if text, _ := c.call("git_diff", map[string]any{"staged": true}); text != "ok" {
		t.Errorf("staged diff, nothing staged: %q", text)
	}

	text, isErr := c.call("git_commit", map[string]any{"message": "second", "paths": []string{"README.md", "/new.txt"}})
	if isErr || !strings.Contains(text, "second") {
		t.Fatalf("commit: %q", text)
	}
	if got := gitOut(t, dir, "log", "--format=%s"); got != "second\nfirst" {
		t.Errorf("log: %q", got)
	}
	if text, _ := c.call("git_log", nil); len(strings.Split(text, "\n")) != 2 || !strings.HasSuffix(text, "first") {
		t.Errorf("git_log default: %q", text)
	}
	if text, _ := c.call("git_log", map[string]any{"count": 1}); strings.Contains(text, "first") {
		t.Errorf("git_log count 1: %q", text)
	}
	if text, _ := c.call("git_log", map[string]any{"count": 0}); strings.Contains(text, "first") {
		t.Errorf("git_log count 0 is clamped to 1: %q", text)
	}
	if text, _ := c.call("git_log", map[string]any{"count": nil}); !strings.Contains(text, "first") {
		t.Errorf("git_log count null means 10: %q", text)
	}
}

func TestGitCommitRefusals(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{".mcp/config.json": "{}", "a.json": "{}", "b.txt": "b"})
	c := start(t, dir, allGroups)

	for _, tc := range []struct {
		paths []string
		want  string
	}{
		{[]string{}, "Error: give at least one path to commit"},
		{[]string{"."}, "Error: name the files or folders to commit"},
		{[]string{"/"}, "Error: name the files or folders to commit"},
		{[]string{""}, "Error: name the files or folders to commit"},
		{[]string{"b.txt", ".mcp/config.json"}, "Error: writing inside .mcp is not allowed: .mcp/config.json"},
		{[]string{".git/config"}, "Error: writing inside .git is not allowed"},
		{[]string{"../x"}, errOutside},
	} {
		text, isErr := c.call("git_commit", map[string]any{"message": "m", "paths": tc.paths})
		if !isErr || !strings.HasPrefix(text, tc.want) {
			t.Errorf("paths %q: %q, want %q", tc.paths, text, tc.want)
		}
	}
	// A pattern is a name, not a pattern: "*.json" does not stage a.json or
	// .mcp/config.json.
	text, isErr := c.call("git_commit", map[string]any{"message": "m", "paths": []string{"*.json"}})
	if isErr || !strings.HasPrefix(text, "exit code") {
		t.Errorf("*.json should fail in git as a missing file: %q %v", text, isErr)
	}
	if staged := gitOut(t, dir, "diff", "--staged", "--name-only"); staged != "" {
		t.Errorf("staged: %q", staged)
	}
	if got := gitOut(t, dir, "log", "--format=%s"); got != "first" {
		t.Errorf("something was committed: %q", got)
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	if r := s.run(ctx, time.Minute, nil, "no-such-command-xyz"); !r.IsError || r.Text != "Error: command not found: no-such-command-xyz" {
		t.Errorf("not found: %+v", r)
	}
	if _, err := exec.LookPath("git"); err == nil {
		r := s.run(ctx, time.Minute, nil, "git", "status")
		if r.IsError || !strings.HasPrefix(r.Text, "exit code ") {
			t.Errorf("failing command: %+v", r)
		}
	}
}

func TestRunTimeoutKillsChildren(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	s, err := New(t.TempDir(), "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// The child holds the output pipe open after the shell is killed.
	start := time.Now()
	r := s.run(context.Background(), 500*time.Millisecond, nil, "sh", "-c", "sleep 30 & sleep 30")
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("took %v: killed command kept us waiting", took)
	}
	if !r.IsError || r.Text != "Error: command timed out after 0s: sh -c sleep 30 & sleep 30" {
		t.Errorf("%+v", r)
	}
}

func TestRunCancelled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sleep")
	}
	s, err := New(t.TempDir(), "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	if r := s.run(ctx, time.Minute, nil, "sleep", "30"); r.Text != "Error: cancelled" {
		t.Errorf("%+v", r)
	}
}

func TestGoTools(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":    "module example.com/x\n\ngo 1.21\n",
		"x.go":      "package x\n\nfunc Add(a, b int) int { return a + b }\n",
		"x_test.go": "package x\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 4 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	})
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOTOOLCHAIN", "local")
	c := start(t, dir, allGroups)
	// A successful build prints nothing, or only warnings about the Go
	// setup (GOPATH and GOROOT the same folder, for example).
	if text, isErr := c.call("go_build", nil); isErr || strings.HasPrefix(text, "exit code") {
		t.Errorf("build: %q", text)
	}
	if text, _ := c.call("go_test", nil); !strings.HasPrefix(text, "exit code 1\n") || !strings.Contains(text, "FAIL") {
		t.Errorf("test: %q", text)
	}
}

func TestCompleteGroups(t *testing.T) {
	read := GroupTools("read")
	all := append(append(append([]string{}, read...), GroupTools("write")...), GroupTools("git")...)
	for _, tc := range []struct {
		names  []string
		groups string
		rest   string
	}{
		{read, "read", ""},
		{all, "read,write,git", ""},
		{append(all[:len(all)-1:len(all)-1], "my_tool"), "read,write", "git_status,git_diff,git_log,my_tool"},
		{[]string{"read_file"}, "", "read_file"},
	} {
		g, rest := CompleteGroups(tc.names)
		if strings.Join(g, ",") != tc.groups || strings.Join(rest, ",") != tc.rest {
			t.Errorf("%v: groups %v rest %v", tc.names, g, rest)
		}
	}
}

func TestDescriptionsMatchPython(t *testing.T) {
	// The model reads these; they were the docstrings in server.py.
	want := map[string]string{
		"read_file":      "Read and return the contents of a file (path relative to the repo root).",
		"list_directory": "List files and directories in a directory. Directories end with '/'.",
		"search_content": "Recursively search files for query. Skips .git, .venv, dist, bin and similar.",
		"write_file":     "Create or overwrite a file with content. Parent directories are created.",
		"edit_file":      "Replace old_text with new_text in a file. old_text must occur exactly once.",
		"git_status":     "Show git status (short format with branch).",
		"git_diff":       "Show unstaged changes, or staged changes if staged=True.",
		"git_log":        "Show the most recent commits.",
		"git_commit":     "Stage the given paths and commit them with message. Does not push.",
		"go_build":       "Run 'go build ./...' in the repo.",
		"go_test":        "Run 'go test ./...' in the repo.",
	}
	for _, tool := range allTools {
		if want[tool.Name] != tool.Description {
			t.Errorf("%s: %q", tool.Name, tool.Description)
		}
		raw, _ := json.Marshal(tool.schema())
		if !json.Valid(raw) {
			t.Errorf("%s: bad schema", tool.Name)
		}
	}
	if len(allTools) != len(want) {
		t.Errorf("%d tools, want %d", len(allTools), len(want))
	}
}

func TestWorkingDirectoryIsTheFolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses pwd")
	}
	dir := t.TempDir()
	s, err := New(dir, "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := s.run(context.Background(), time.Minute, nil, "pwd", "-P")
	real, _ := filepath.EvalSymlinks(dir)
	if r.Text != real {
		t.Errorf("pwd = %q, want %q", r.Text, real)
	}
}

func TestCommandsOutsidePathAreFound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "go", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "fake-go"), []byte("#!/bin/sh\necho found me\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin") // like wsl.exe -e: no ~/go/bin
	s, err := New(t.TempDir(), "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if r := s.run(context.Background(), time.Minute, nil, "fake-go"); r.Text != "found me" {
		t.Errorf("%+v", r)
	}
	if r := s.run(context.Background(), time.Minute, nil, "still-missing-xyz"); r.Text != "Error: command not found: still-missing-xyz" {
		t.Errorf("%+v", r)
	}
}
