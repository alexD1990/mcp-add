package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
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

func TestGitDiffAndLogWithPathAndRef(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{
		"a.txt": "a1\n",
		"b.txt": "b1\n",
	})
	gitOut(t, dir, "add", "a.txt", "b.txt")
	gitOut(t, dir, "commit", "-q", "-m", "add a and b")

	writeFiles(t, dir, map[string]string{
		"a.txt": "a2\n",
		"b.txt": "b2\n",
	})

	c := start(t, dir, []string{"read", "git_read"})

	// git_diff restricted to a.txt only shows a.txt, not b.txt.
	text, isErr := c.call("git_diff", map[string]any{"path": "a.txt"})
	if isErr || !strings.Contains(text, "+a2") || strings.Contains(text, "+b2") {
		t.Errorf("git_diff path=a.txt = %q (err=%v)", text, isErr)
	}

	// git_diff with ref="HEAD~1" shows changes since the first commit.
	text, isErr = c.call("git_diff", map[string]any{"ref": "HEAD~1", "path": "a.txt"})
	if isErr || !strings.Contains(text, "+a2") || strings.Contains(text, "b.txt") {
		t.Errorf("git_diff ref=HEAD~1 path=a.txt = %q (err=%v)", text, isErr)
	}

	// Deleted tracked file can still be diffed by path.
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	text, isErr = c.call("git_diff", map[string]any{"path": "b.txt"})
	if isErr || !strings.Contains(text, "-b1") {
		t.Errorf("git_diff deleted file = %q (err=%v)", text, isErr)
	}

	// Safety: reject flag-like ref and escaping paths.
	if text, isErr := c.call("git_diff", map[string]any{"ref": "--output=/tmp/x"}); !isErr || !strings.Contains(text, "invalid git ref") {
		t.Errorf("flag ref = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("git_diff", map[string]any{"path": "../outside"}); !isErr || !strings.Contains(text, errOutside) {
		t.Errorf("escape diff path = %q (err=%v)", text, isErr)
	}

	// git_log restricted to a.txt only shows commits touching a.txt.
	text, isErr = c.call("git_log", map[string]any{"path": "a.txt"})
	if isErr || !strings.Contains(text, "add a and b") || strings.Contains(text, "first") {
		t.Errorf("git_log path=a.txt = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("git_log", map[string]any{"path": "../outside"}); !isErr || !strings.Contains(text, errOutside) {
		t.Errorf("escape log path = %q (err=%v)", text, isErr)
	}
}

func TestGitBranchLifecycleAndSafety(t *testing.T) {
	dir := gitRepo(t)
	c := start(t, dir, allGroups)

	// Default action lists branches.
	text, isErr := c.call("git_branch", nil)
	if isErr || !strings.Contains(text, "* main") {
		t.Fatalf("list: %q (err=%v)", text, isErr)
	}

	// Create a branch from current HEAD.
	text, isErr = c.call("git_branch", map[string]any{"action": "create", "name": "feat"})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("create feat: %q (err=%v)", text, isErr)
	}

	// Make a commit on feat so it is unmerged relative to main.
	writeFiles(t, dir, map[string]string{"feat.txt": "work\n"})
	if text, isErr := c.call("git_commit", map[string]any{"message": "feat commit", "paths": []string{"feat.txt"}}); isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("commit on feat: %q (err=%v)", text, isErr)
	}

	// Create another branch explicitly from main (so it is merged into main).
	text, isErr = c.call("git_branch", map[string]any{"action": "create", "name": "from-main", "from": "main"})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("create from-main: %q (err=%v)", text, isErr)
	}

	// Switch back to main.
	text, isErr = c.call("git_branch", map[string]any{"action": "switch", "name": "main"})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("switch main: %q (err=%v)", text, isErr)
	}

	// List shows all three branches with * main.
	text, isErr = c.call("git_branch", map[string]any{"action": "list"})
	if isErr || !strings.Contains(text, "* main") || !strings.Contains(text, "feat") || !strings.Contains(text, "from-main") {
		t.Errorf("list all: %q (err=%v)", text, isErr)
	}

	// Delete merged branch succeeds.
	text, isErr = c.call("git_branch", map[string]any{"action": "delete", "name": "from-main"})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Errorf("delete merged branch: %q (err=%v)", text, isErr)
	}

	// Delete unmerged branch fails safely (git branch -d) and keeps the branch.
	text, isErr = c.call("git_branch", map[string]any{"action": "delete", "name": "feat"})
	if isErr || !strings.HasPrefix(text, "exit code 1") {
		t.Errorf("delete unmerged branch should exit 1: %q (err=%v)", text, isErr)
	}
	if branches := gitOut(t, dir, "branch", "--list", "feat"); !strings.Contains(branches, "feat") {
		t.Errorf("unmerged branch feat was deleted: %q", branches)
	}

	// Flag-like arguments and invalid actions are rejected.
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"flag name", map[string]any{"action": "delete", "name": "-D"}, "invalid branch name"},
		{"flag from", map[string]any{"action": "create", "name": "ok", "from": "--orphan"}, "invalid git ref"},
		{"invalid action", map[string]any{"action": "rebase", "name": "main"}, "invalid action"},
		{"missing name", map[string]any{"action": "switch"}, "missing argument: name"},
	} {
		text, isErr := c.call("git_branch", tc.args)
		if !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("%s: got %q (err=%v), want %q", tc.name, text, isErr, tc.want)
		}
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

func TestRunToRejectsBatchArgumentsOnWindows(t *testing.T) {
	if got := commandArgsProblem("windows", `C:\bin\npm.cmd`, []string{"run", "lint"}); got != "" {
		t.Errorf("safe args refused: %q", got)
	}
	for _, arg := range []string{"a&b", "a|b", "a<b", "a>b", "a^b", "a%b", "a!b", `a"b`, "a\rb", "a\nb"} {
		if got := commandArgsProblem("windows", `C:\bin\npm.cmd`, []string{arg}); got == "" {
			t.Errorf("argument %q was not refused for .cmd", arg)
		}
		if got := commandArgsProblem("windows", `C:\bin\tool.bat`, []string{arg}); got == "" {
			t.Errorf("argument %q was not refused for .bat", arg)
		}
	}
	if got := commandArgsProblem("windows", `C:\bin\tool.exe`, []string{"a&b"}); got != "" {
		t.Errorf("regular exe refused: %q", got)
	}
	if got := commandArgsProblem("linux", `C:\bin\npm.cmd`, []string{"a&b"}); got != "" {
		t.Errorf("non-Windows refused: %q", got)
	}
}

func TestGitCommitAndBranchDeleteIgnoreHooks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell hook scripts")
	}
	dir := gitRepo(t)
	gitOut(t, dir, "branch", "old")
	hooks := filepath.Join(dir, ".git", "hooks")
	for _, name := range []string{"pre-commit", "reference-transaction"} {
		hook := filepath.Join(hooks, name)
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := start(t, dir, allGroups)
	writeFiles(t, dir, map[string]string{"a.txt": "a\n"})
	text, isErr := c.call("git_commit", map[string]any{"message": "no hook", "paths": []string{"a.txt"}})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("git_commit ran a repo hook: %q (err=%v)", text, isErr)
	}
	text, isErr = c.call("git_branch", map[string]any{"action": "delete", "name": "old"})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("git_branch delete ran a repo hook: %q (err=%v)", text, isErr)
	}
	if branches := gitOut(t, dir, "branch", "--list", "old"); branches != "" {
		t.Errorf("branch old not deleted: %q", branches)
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

func TestGoTestPathAndFilter(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/y\n\ngo 1.21\n",
		"pkg/a/a_test.go": `package a

import "testing"

func TestPass(t *testing.T) {}
func TestSpecific(t *testing.T) {}
`,
		"pkg/b/b_test.go": `package b

import "testing"

func TestFail(t *testing.T) { t.Fatal("boom") }
`,
	})
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOTOOLCHAIN", "local")
	c := start(t, dir, allGroups)

	if text, isErr := c.call("go_test", map[string]any{"path": "pkg/a"}); isErr || strings.HasPrefix(text, "exit code") {
		t.Errorf("go_test pkg/a = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("go_test", map[string]any{"path": "pkg/a", "filter": "TestSpecific"}); isErr || strings.HasPrefix(text, "exit code") {
		t.Errorf("go_test filter = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("go_test", map[string]any{"path": "pkg/b"}); isErr || !strings.HasPrefix(text, "exit code 1") {
		t.Errorf("go_test pkg/b = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("go_test", map[string]any{"path": "pkg/a/a_test.go"}); !isErr || !strings.Contains(text, "pass a package directory") {
		t.Errorf("go_test file = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("go_test", map[string]any{"path": "../escape"}); !isErr || !strings.Contains(text, errOutside) {
		t.Errorf("go_test escape = %q (err=%v)", text, isErr)
	}
}

func TestPytestToolAndVenvResolution(t *testing.T) {
	relPy := filepath.Join(".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		relPy = filepath.Join(".venv", "Scripts", "python.exe")
	}

	// 1. Real .venv inside the repo is chosen over global PATH.
	dir := t.TempDir()
	exePath := filepath.Join(dir, relPy)
	if err := os.MkdirAll(filepath.Dir(exePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := New(dir, "x", "v", []string{"python"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cmd := resolvePytest(s)
	if len(cmd) != 3 || cmd[0] != exePath || cmd[1] != "-m" || cmd[2] != "pytest" {
		t.Errorf("resolvePytest(.venv) = %v, want [%s -m pytest]", cmd, exePath)
	}

	// 2. A .venv that is a symlink to an outside directory must be ignored.
	outside := t.TempDir()
	outExe := filepath.Join(outside, filepath.Base(filepath.Dir(relPy)), filepath.Base(relPy))
	if err := os.MkdirAll(filepath.Dir(outExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outExe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dirLink := t.TempDir()
	if os.Symlink(outside, filepath.Join(dirLink, ".venv")) == nil {
		s2, err := New(dirLink, "x", "v", []string{"python"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s2.Close()
		cmd2 := resolvePytest(s2)
		if len(cmd2) > 0 && strings.Contains(cmd2[0], ".venv") {
			t.Errorf("resolvePytest followed symlinked .venv: %v", cmd2)
		}
	}

	// 3. Path validation rejects escapes and missing paths.
	c := start(t, dir, []string{"python"})
	if text, isErr := c.call("pytest", map[string]any{"path": "../escape.py"}); !isErr || !strings.Contains(text, errOutside) {
		t.Errorf("pytest escape = %q (err=%v)", text, isErr)
	}
	if text, isErr := c.call("pytest", map[string]any{"path": "missing_test.py"}); !isErr || !strings.Contains(text, "path not found") {
		t.Errorf("pytest missing = %q (err=%v)", text, isErr)
	}

	// 4. Live pytest run when Python + pytest is installed in the test environment.
	t.Run("live", func(t *testing.T) {
		py := "python3"
		if runtime.GOOS == "windows" {
			py = "python"
		}
		if _, err := exec.LookPath(py); err != nil {
			t.Skip("python not installed")
		}
		if err := exec.Command(py, "-m", "pytest", "--version").Run(); err != nil {
			t.Skip("pytest not installed")
		}
		pyDir := t.TempDir()
		writeFiles(t, pyDir, map[string]string{
			"test_sample.py": "def test_ok():\n    assert 1 + 1 == 2\n\ndef test_other():\n    assert False\n",
		})
		pc := start(t, pyDir, []string{"python"})
		text, isErr := pc.call("pytest", map[string]any{"path": "test_sample.py", "filter": "test_ok"})
		if isErr || strings.HasPrefix(text, "exit code") || !strings.Contains(text, "1 passed") {
			t.Errorf("live pytest = %q (err=%v)", text, isErr)
		}
	})
}

func TestCompleteGroups(t *testing.T) {
	read := GroupTools("read")
	write := []string{"write_file", "edit_file"} // all that server.py had
	gitAll := GroupTools("git")
	gitV02 := []string{"git_status", "git_diff", "git_log", "git_commit"} // v0.2 without git_branch
	gitReadOnly := []string{"git_status", "git_diff", "git_log"}
	all := append(append(append([]string{}, read...), write...), gitAll...)
	allV02 := append(append(append([]string{}, read...), write...), gitV02...)
	withGitRead := append(append(append([]string{}, read...), write...), append(gitReadOnly, "my_tool")...)
	for _, tc := range []struct {
		names  []string
		groups string
		rest   string
	}{
		{read, "read", ""},
		{all, "read,write,git", ""},
		{allV02, "read,write,git", ""},
		{withGitRead, "read,git_read,write", "my_tool"},
		{[]string{"read_file", "list_directory"}, "", "read_file,list_directory"},
		{[]string{"read_file"}, "", "read_file"},
		{append(append([]string{}, write...), "delete_file"), "write", "delete_file"}, // the user's own
	} {
		g, rest := CompleteGroups(tc.names)
		if strings.Join(g, ",") != tc.groups || strings.Join(rest, ",") != tc.rest {
			t.Errorf("%v: groups %v rest %v (want %q, %q)", tc.names, g, rest, tc.groups, tc.rest)
		}
	}
}

func TestCompleteGroupsTreatsCustomPytestAsRest(t *testing.T) {
	g, rest := CompleteGroups([]string{"read_file", "list_directory", "search_content", "pytest"})
	if strings.Join(g, ",") != "read" || strings.Join(rest, ",") != "pytest" {
		t.Errorf("CompleteGroups(read+pytest) = groups %v rest %v, want [read] [pytest]", g, rest)
	}
	g2, rest2 := CompleteGroups([]string{"read_file", "list_directory", "search_content", "git_branch"})
	if strings.Join(g2, ",") != "read" || strings.Join(rest2, ",") != "git_branch" {
		t.Errorf("CompleteGroups(read+git_branch) = groups %v rest %v, want [read] [git_branch]", g2, rest2)
	}
	if !IsLegacyTool("read_file") || !IsLegacyTool("git_commit") || !IsLegacyTool("go_test") {
		t.Error("expected legacy tools to return true from IsLegacyTool")
	}
	if IsLegacyTool("pytest") || IsLegacyTool("move_file") || IsLegacyTool("delete_file") || IsLegacyTool("git_branch") || IsLegacyTool("custom_tool") {
		t.Error("expected non-legacy tools to return false from IsLegacyTool")
	}
}

func TestGitSubdirIsolationAndBranchSafety(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{
		"outside.txt":    "out1\n",
		"sub/inside.txt": "in1\n",
	})
	gitOut(t, dir, "add", "outside.txt", "sub/inside.txt")
	gitOut(t, dir, "commit", "-q", "-m", "add outside and inside")

	writeFiles(t, dir, map[string]string{
		"outside.txt":    "out2\n",
		"sub/inside.txt": "in2\n",
	})

	subDir := filepath.Join(dir, "sub")
	cSub := start(t, subDir, allGroups)

	// git_status on sub/ only shows inside.txt, never outside.txt.
	if text, isErr := cSub.call("git_status", nil); isErr || !strings.Contains(text, "inside.txt") || strings.Contains(text, "outside.txt") {
		t.Errorf("subdir git_status = %q (err=%v)", text, isErr)
	}

	// git_diff on sub/ (both working tree and with ref="HEAD~1") only shows inside.txt.
	if text, isErr := cSub.call("git_diff", nil); isErr || !strings.Contains(text, "+in2") || strings.Contains(text, "outside.txt") || strings.Contains(text, "+out2") {
		t.Errorf("subdir git_diff = %q (err=%v)", text, isErr)
	}
	if text, isErr := cSub.call("git_diff", map[string]any{"ref": "HEAD~1"}); isErr || !strings.Contains(text, "+in2") || strings.Contains(text, "outside.txt") || strings.Contains(text, "+out2") {
		t.Errorf("subdir git_diff ref=HEAD~1 = %q (err=%v)", text, isErr)
	}

	// git_log on sub/ only shows commits touching sub/ (not "first" which only touched README.md).
	if text, isErr := cSub.call("git_log", nil); isErr || !strings.Contains(text, "add outside and inside") || strings.Contains(text, "first") {
		t.Errorf("subdir git_log = %q (err=%v)", text, isErr)
	}

	// git_branch mutating actions on sub/ are rejected because sub/ is not the git root.
	for _, args := range []map[string]any{
		{"action": "switch", "name": "main"},
		{"action": "create", "name": "sub-branch"},
		{"action": "delete", "name": "main"},
	} {
		if text, isErr := cSub.call("git_branch", args); !isErr || !strings.Contains(text, "git repository root") {
			t.Errorf("subdir git_branch %v = %q (err=%v), want root error", args, text, isErr)
		}
	}

	// On repo root: branch tracking .mcp/config.json cannot be switched to.
	gitOut(t, dir, "checkout", "--", "outside.txt", "sub/inside.txt")
	gitOut(t, dir, "checkout", "-q", "-b", "with-mcp")
	writeFiles(t, dir, map[string]string{".mcp/config.json": `{"groups":["read"]}`})
	gitOut(t, dir, "add", ".mcp/config.json")
	gitOut(t, dir, "commit", "-q", "-m", "track mcp config")
	gitOut(t, dir, "checkout", "-q", "main")

	cRoot := start(t, dir, allGroups)
	if text, isErr := cRoot.call("git_branch", map[string]any{"action": "switch", "name": "with-mcp"}); !isErr || !strings.Contains(text, ".mcp/config.json") {
		t.Errorf("switch to branch tracking .mcp = %q (err=%v), want refusal naming .mcp/config.json", text, isErr)
	}
	if text, isErr := cRoot.call("git_branch", map[string]any{"action": "create", "name": "from-mcp", "from": "with-mcp"}); !isErr || !strings.Contains(text, ".mcp/config.json") {
		t.Errorf("create from branch tracking .mcp = %q (err=%v), want refusal naming .mcp/config.json", text, isErr)
	}
}

func TestGitStatusDoesNotTouchIndexInReadMode(t *testing.T) {
	dir := gitRepo(t)
	c := start(t, dir, []string{"read", "git_read"})
	if text, isErr := c.call("git_status", nil); isErr || text != "## main" {
		t.Errorf("git_status in read mode = %q (err=%v)", text, isErr)
	}
}

func TestPytestNodeIDAndDashPrefix(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"test_sample.py": "def test_ok():\n    assert True\n\ndef test_fail():\n    assert False\n",
		"-dash_test.py":  "def test_dash():\n    assert True\n",
	})
	c := start(t, dir, []string{"python"})

	// Invalid node IDs and escaping paths are rejected before running pytest.
	for _, tc := range []struct {
		path string
		want string
	}{
		{"test_sample.py::", "invalid pytest node ID"},
		{"test_sample.py::-k", "invalid pytest node ID"},
		{"../escape.py::test_ok", errOutside},
		{"missing.py::test_ok", "path not found"},
	} {
		if text, isErr := c.call("pytest", map[string]any{"path": tc.path}); !isErr || !strings.Contains(text, tc.want) {
			t.Errorf("pytest(%q) = %q (err=%v), want %q", tc.path, text, isErr, tc.want)
		}
	}

	// Live pytest run verifies node-ID and leading-dash filename handling.
	t.Run("live", func(t *testing.T) {
		py := "python3"
		if runtime.GOOS == "windows" {
			py = "python"
		}
		if _, err := exec.LookPath(py); err != nil {
			t.Skip("python not installed")
		}
		if err := exec.Command(py, "-m", "pytest", "--version").Run(); err != nil {
			t.Skip("pytest not installed")
		}
		if text, isErr := c.call("pytest", map[string]any{"path": "test_sample.py::test_ok"}); isErr || strings.HasPrefix(text, "exit code") || !strings.Contains(text, "1 passed") {
			t.Errorf("pytest node ID = %q (err=%v)", text, isErr)
		}
		if text, isErr := c.call("pytest", map[string]any{"path": "-dash_test.py"}); isErr || strings.HasPrefix(text, "exit code") || !strings.Contains(text, "1 passed") {
			t.Errorf("pytest dash-prefixed file = %q (err=%v)", text, isErr)
		}
	})
}

func TestDescriptionsMatchPython(t *testing.T) {
	// The model reads these; they were the docstrings in server.py.
	want := map[string]string{
		"read_file":      "Read and return the contents of a file (path relative to the repo root).",
		"list_directory": "List files and directories in a directory. Directories end with '/'.",
		"search_content": "Recursively search files for query. Skips .git, .venv, dist, bin and similar.",
		"write_file":     "Create or overwrite a file with content. Parent directories are created.",
		"edit_file":      "Replace old_text with new_text in a file. old_text must occur exactly once.",
		"move_file":      "Move or rename one file. Parent directories are created. Fails if the destination exists.",
		"delete_file":    "Permanently delete one file. A file that is not committed to git can't be recovered.",
		"git_status":     "Show git status (short format with branch).",
		"git_diff":       "Show unstaged changes, or staged changes if staged=True.",
		"git_log":        "Show the most recent commits.",
		"git_commit":     "Stage the given paths and commit them with message. Does not push.",
		"git_branch":     "List, switch, create, or delete local git branches. Does not push or force-delete unmerged branches.",
		"go_build":       "Run 'go build ./...' in the repo.",
		"go_test":        "Run 'go test ./...' in the repo.",
		"pytest":         "Run pytest in the repo (uses project .venv/venv automatically if present).",
		"js_test":        "Run the test script in package.json (with npm, pnpm, yarn or bun, whichever the project uses).",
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

func TestGitCommitIgnoresPreStagedAndChecksSubdirs(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{
		"secret.env": "API_KEY=123\n",
		"README.md":  "hi\nupdated\n",
		"sub/new.go": "package sub\n",
	})
	// User manually stages secret.env before the model runs git_commit.
	gitOut(t, dir, "add", "secret.env")

	c := start(t, dir, allGroups)
	text, isErr := c.call("git_commit", map[string]any{
		"message": "only requested paths",
		"paths":   []string{"README.md", "sub"},
	})
	if isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("git_commit failed: %q %v", text, isErr)
	}
	committed := gitOut(t, dir, "show", "--name-only", "--format=", "HEAD")
	if committed != "README.md\nsub/new.go" {
		t.Errorf("committed files = %q, want README.md and sub/new.go only", committed)
	}
	if staged := gitOut(t, dir, "diff", "--staged", "--name-only"); staged != "secret.env" {
		t.Errorf("pre-staged file lost from index: %q", staged)
	}

	// Deleting a tracked file and committing it also keeps secret.env staged.
	if err := os.Remove(filepath.Join(dir, "README.md")); err != nil {
		t.Fatal(err)
	}
	if text, isErr := c.call("git_commit", map[string]any{"message": "drop readme", "paths": []string{"README.md"}}); isErr || strings.HasPrefix(text, "exit code") {
		t.Fatalf("delete commit failed: %q %v", text, isErr)
	}
	if staged := gitOut(t, dir, "diff", "--staged", "--name-only"); staged != "secret.env" {
		t.Errorf("pre-staged file lost after delete commit: %q", staged)
	}

	// A subdirectory holding .mcp or a link into .git must be refused.
	writeFiles(t, dir, map[string]string{"sub/.mcp/evil.json": "{}"})
	if text, isErr := c.call("git_commit", map[string]any{"message": "sneak", "paths": []string{"sub"}}); !isErr || !strings.Contains(text, "writing inside .mcp is not allowed") {
		t.Errorf("subdir .mcp not refused: %q %v", text, isErr)
	}
	_ = os.RemoveAll(filepath.Join(dir, "sub", ".mcp"))
	if os.Symlink(filepath.Join("..", ".git"), filepath.Join(dir, "sub", "gitlink")) == nil {
		if text, isErr := c.call("git_commit", map[string]any{"message": "sneak2", "paths": []string{"sub"}}); !isErr || !strings.Contains(text, "writing inside .git is not allowed") {
			t.Errorf("subdir symlink to .git not refused: %q %v", text, isErr)
		}
	}
}

func TestConcurrentGitCalls(t *testing.T) {
	dir := gitRepo(t)
	writeFiles(t, dir, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	c := start(t, dir, allGroups)

	c.request(1, "tools/call", map[string]any{"name": "git_commit", "arguments": map[string]any{"message": "add a", "paths": []string{"a.txt"}}})
	c.request(2, "tools/call", map[string]any{"name": "git_status"})
	c.request(3, "tools/call", map[string]any{"name": "git_diff"})
	c.request(4, "tools/call", map[string]any{"name": "git_commit", "arguments": map[string]any{"message": "add b", "paths": []string{"b.txt"}}})
	c.request(5, "tools/call", map[string]any{"name": "git_log"})

	for i := 0; i < 5; i++ {
		m := c.recv()
		r := field[callResult](t, m["result"])
		if r.IsError || strings.Contains(r.Content[0].Text, "index.lock") || strings.HasPrefix(r.Content[0].Text, "exit code") {
			t.Errorf("concurrent git call %s failed: %s", m["id"], r.Content[0].Text)
		}
	}
}

func TestRunCapsHugeOutput(t *testing.T) {
	s, err := New(t.TempDir(), "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.maxRunBytes = 2048

	r := s.run(context.Background(), time.Minute, []string{"GO_WANT_HELPER_PROCESS=1"},
		os.Args[0], "-test.run=^TestHelperProcess$", "--", "flood")
	if r.IsError || !strings.Contains(r.Text, "characters left out here") || len(r.Text) > 4096 {
		t.Fatalf("expected truncated output, got isErr=%v len=%d text=%q", r.IsError, len(r.Text), r.Text)
	}
}

func TestRunTimeoutKillsChildrenCrossPlatform(t *testing.T) {
	dir := t.TempDir()
	addrFile := filepath.Join(dir, "child.addr")
	s, err := New(dir, "x", "v", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	r := s.run(context.Background(), 2*time.Second,
		[]string{"GO_WANT_HELPER_PROCESS=1", "GO_HELPER_ADDR=" + addrFile},
		os.Args[0], "-test.run=^TestHelperProcess$", "--", "parent")
	if !r.IsError || !strings.Contains(r.Text, "command timed out") {
		t.Fatalf("expected timeout error, got %+v", r)
	}
	assertChildGone(t, addrFile)
}

// assertChildGone fails if the "child" helper process that wrote its address
// to addrFile still runs.
func assertChildGone(t *testing.T, addrFile string) {
	t.Helper()
	raw, err := os.ReadFile(addrFile)
	if err != nil || strings.TrimSpace(string(raw)) == "" {
		t.Fatalf("child did not record listener address before timeout: %v", err)
	}
	addr := strings.TrimSpace(string(raw))

	// Once the process tree is dead, the child's listener closes promptly.
	dead := false
	for i := 0; i < 40; i++ {
		conn, dialErr := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if dialErr != nil {
			dead = true
			break
		}
		conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	if !dead {
		t.Fatalf("grandchild process is still alive and listening on %s after timeout", addr)
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	var mode string
	for i, a := range os.Args {
		if a == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
			break
		}
	}
	switch mode {
	case "args": // the arguments after "args", and the folder it runs in
		for i, a := range os.Args {
			if a == "--" {
				dir, _ := os.Getwd()
				if real, err := filepath.EvalSymlinks(dir); err == nil {
					dir = real
				}
				fmt.Printf("%q in %q", os.Args[i+2:], dir)
				break
			}
		}
	case "flood":
		chunk := strings.Repeat("0123456789abcdef", 64) + "\n"
		for i := 0; i < 64; i++ {
			fmt.Print(chunk)
		}
	case "parent":
		child := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "child")
		child.Env = os.Environ()
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		time.Sleep(30 * time.Second)
	case "child":
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(2)
		}
		defer ln.Close()
		if err := os.WriteFile(os.Getenv("GO_HELPER_ADDR"), []byte(ln.Addr().String()), 0o644); err != nil {
			os.Exit(2)
		}
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}
