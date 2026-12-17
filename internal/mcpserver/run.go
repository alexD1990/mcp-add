package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// maxOutput is the most characters (runes) a tool returns from a command or
// a search.
const maxOutput = 50_000

// waitDelay is how long a killed command may keep its output pipes open (a
// test binary started by go test, for example) before we stop waiting.
var waitDelay = 3 * time.Second

type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	orig := len(p)
	rem := b.max - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return orig, nil
	}
	if len(p) > rem {
		p = p[:rem]
		b.truncated = true
	}
	_, _ = b.buf.Write(p)
	return orig, nil
}

// truncate cuts s after maxOutput characters, on a character boundary.
func truncate(s string) string {
	n := 0
	for i := range s {
		if n == maxOutput {
			return s[:i] + "\n... (truncated)"
		}
		n++
	}
	return s
}

// extraBinDirs are where go, git and friends are usually installed. The
// apps start the server without a login shell (wsl.exe -e, a desktop
// launcher), so PATH may not have them.
func extraBinDirs() []string {
	home, _ := os.UserHomeDir()
	dirs := []string{
		"/usr/local/go/bin",
		filepath.Join(home, "go", "bin"),
		filepath.Join(home, ".local", "go", "bin"),
		filepath.Join(home, ".local", "bin"),
		"/usr/local/bin",
		"/opt/homebrew/bin",
		"/usr/lib/go/bin",
		"/snap/bin",
	}
	if m, _ := filepath.Glob(filepath.Join(home, "sdk", "go*", "bin")); len(m) > 0 {
		dirs = append(dirs, m[len(m)-1])
	}
	return dirs
}

// lookPath returns name if it is on PATH, else the first executable name in
// extraBinDirs, else name (and running it reports it missing).
func lookPath(name string) string {
	if _, err := exec.LookPath(name); err == nil || runtime.GOOS == "windows" || strings.ContainsRune(name, '/') {
		return name
	}
	for _, d := range extraBinDirs() {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return name
}

// run runs args in the folder, the way the Python server's _run did: stdout
// then stderr, trimmed, "exit code N" first when it failed, "ok" when it
// printed nothing.
func (s *Server) run(ctx context.Context, timeout time.Duration, env []string, args ...string) Result {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if s.runSem != nil {
		select {
		case s.runSem <- struct{}{}:
			defer func() { <-s.runSem }()
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errorf("Error: command timed out after %ds: %s", int(timeout.Seconds()), strings.Join(args, " "))
			}
			return errorf("Error: cancelled")
		}
	}
	cmd := exec.CommandContext(ctx, lookPath(args[0]), args[1:]...)
	cmd.Dir = s.base
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	limit := s.maxRunBytes
	if limit <= 0 {
		limit = defaultMaxRunBytes
	}
	stdout := limitedBuffer{max: limit}
	stderr := limitedBuffer{max: limit}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr // stdin is the null device, never ours
	cmd.WaitDelay = waitDelay
	killGroup(cmd)

	err := cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return errorf("Error: command not found: %s", args[0])
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return errorf("Error: command timed out after %ds: %s", int(timeout.Seconds()), strings.Join(args, " "))
	case ctx.Err() != nil:
		return errorf("Error: cancelled")
	}
	code := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	} else if err != nil {
		return errorf("Error: %v", err)
	}
	out := stdout.buf.String() + stderr.buf.String()
	if !utf8.ValidString(out) {
		out = strings.ToValidUTF8(out, "\uFFFD")
	}
	out = truncate(strings.TrimSpace(out))
	if (stdout.truncated || stderr.truncated) && !strings.HasSuffix(out, "\n... (truncated)") {
		out += "\n... (truncated)"
	}
	switch {
	case code != 0:
		return textResult(fmt.Sprintf("exit code %d\n%s", code, out))
	case out == "":
		return textResult("ok")
	}
	return textResult(out)
}

// ── git ──────────────────────────────────────────────────────────────────────

const gitTimeout = 120 * time.Second

func gitStatus(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct{}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	return s.run(ctx, gitTimeout, nil, "git", "status", "-sb")
}

func gitDiff(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Staged bool `json:"staged"`
	}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	if a.Staged {
		return s.run(ctx, gitTimeout, nil, "git", "diff", "--staged")
	}
	return s.run(ctx, gitTimeout, nil, "git", "diff")
}

func gitLog(ctx context.Context, s *Server, args json.RawMessage) Result {
	a := struct {
		Count int `json:"count"`
	}{Count: 10}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	n := max(1, min(a.Count, 100))
	return s.run(ctx, gitTimeout, nil, "git", "log", "--oneline", fmt.Sprintf("-%d", n))
}

func gitCommit(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Message string   `json:"message"`
		Paths   []string `json:"paths"`
	}
	if msg := decodeArgs(args, &a, "message", "paths"); msg != "" {
		return errorf("%s", msg)
	}
	if len(a.Paths) == 0 {
		return errorf("Error: give at least one path to commit")
	}
	s.fsMu.RLock()
	defer s.fsMu.RUnlock()
	s.gitMu.Lock()
	defer s.gitMu.Unlock()

	rels := make([]string, len(a.Paths))
	for i, p := range a.Paths {
		rel, ok := cleanRel(p)
		if !ok {
			return errorf("%s: %s", errOutside, p)
		}
		if rel == "." {
			return errorf("Error: name the files or folders to commit, not the whole folder: %s", p)
		}
		if msg := s.checkWrite(rel); msg != "" {
			return errorf("%s: %s", msg, p)
		}
		if fi, err := s.root.Stat(native(rel)); escapes(err) {
			return errorf("%s: %s", errOutside, p)
		} else if err == nil && fi.IsDir() {
			if msg := s.checkWriteTree(rel); msg != "" {
				return errorf("%s: %s", msg, p)
			}
		}
		rels[i] = native(rel)
	}
	// Literal pathspecs: "*.json" or ":(top)" are names, not patterns that
	// could pick up .mcp/ or other files the check above never saw.
	litEnv := []string{"GIT_LITERAL_PATHSPECS=1"}
	added := s.run(ctx, gitTimeout, litEnv, append([]string{"git", "add", "--"}, rels...)...)
	if added.IsError || strings.HasPrefix(added.Text, "exit code") {
		return added
	}
	// --only commits exclusively rels, leaving any other files the user had
	// already staged in the index untouched.
	return s.run(ctx, gitTimeout, litEnv, append([]string{"git", "commit", "--only", "-m", a.Message, "--"}, rels...)...)
}

// ── go ───────────────────────────────────────────────────────────────────────

func goBuild(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct{}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	return s.run(ctx, 300*time.Second, nil, "go", "build", "./...")
}

func goTest(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct{}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	return s.run(ctx, 600*time.Second, nil, "go", "test", "./...")
}
