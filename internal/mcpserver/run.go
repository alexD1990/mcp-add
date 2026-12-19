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
		filepath.Join(home, ".cargo", "bin"),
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

// acquireRun reserves a command execution slot and creates a timeout context.
// Callers that hold fsMu or gitMu must call acquireRun before acquiring those
// locks so queued commands cannot block file tools.
func (s *Server) acquireRun(ctx context.Context, timeout time.Duration, cmdDesc string) (context.Context, context.CancelFunc, func(), Result) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	release := func() {}
	if s.runSem != nil {
		select {
		case s.runSem <- struct{}{}:
			release = func() { <-s.runSem }
		case <-ctx.Done():
			cancel()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, nil, nil, errorf("Error: timed out after %ds waiting for a free command slot: %s", int(timeout.Seconds()), cmdDesc)
			}
			return nil, nil, nil, errorf("Error: cancelled")
		}
	}
	return ctx, cancel, release, Result{}
}

// run runs args in the folder, the way the Python server's _run did: stdout
// then stderr, trimmed, "exit code N" first when it failed, "ok" when it
// printed nothing.
func (s *Server) run(ctx context.Context, timeout time.Duration, env []string, args ...string) Result {
	ctx, cancel, release, errRes := s.acquireRun(ctx, timeout, strings.Join(args, " "))
	if errRes.IsError {
		return errRes
	}
	defer release()
	defer cancel()
	return s.runLocked(ctx, timeout, env, args...)
}

// runLocked executes args using an already-acquired command slot and context.
func (s *Server) runLocked(ctx context.Context, timeout time.Duration, env []string, args ...string) Result {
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

func gitReadCmd(subcmd ...string) []string {
	base := []string{"git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "diff.external="}
	return append(base, subcmd...)
}

func gitStatus(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct{}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	cmd := gitReadCmd("status", "-sb", "--", ".")
	ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, strings.Join(cmd, " "))
	if errRes.IsError {
		return errRes
	}
	defer release()
	defer cancel()

	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	return s.runLocked(ctx, gitTimeout, nil, cmd...)
}

func validGitRefArg(s string) bool {
	return s != "" && !strings.HasPrefix(s, "-") && !strings.ContainsRune(s, 0)
}

func gitDiff(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Staged bool   `json:"staged"`
		Ref    string `json:"ref"`
		Path   string `json:"path"`
	}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	if a.Ref != "" && !validGitRefArg(a.Ref) {
		return errorf("Error: invalid git ref: %s", a.Ref)
	}
	var rel string
	if a.Path != "" {
		var ok bool
		rel, ok = cleanRel(a.Path)
		if !ok {
			return errorf("%s: %s", errOutside, a.Path)
		}
		if _, err := s.root.Stat(native(rel)); escapes(err) {
			return errorf("%s: %s", errOutside, a.Path)
		}
	}
	cmd := gitReadCmd("diff", "--no-ext-diff", "--no-textconv", "--relative")
	if a.Staged {
		cmd = append(cmd, "--staged")
	}
	if a.Ref != "" {
		cmd = append(cmd, a.Ref)
	}
	var env []string
	if a.Path != "" && rel != "." {
		cmd = append(cmd, "--", native(rel))
		env = []string{"GIT_LITERAL_PATHSPECS=1"}
	} else {
		cmd = append(cmd, "--", ".")
	}
	ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, strings.Join(cmd, " "))
	if errRes.IsError {
		return errRes
	}
	defer release()
	defer cancel()

	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	return s.runLocked(ctx, gitTimeout, env, cmd...)
}

func gitLog(ctx context.Context, s *Server, args json.RawMessage) Result {
	a := struct {
		Count int    `json:"count"`
		Path  string `json:"path"`
	}{Count: 10}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	var rel string
	if a.Path != "" {
		var ok bool
		rel, ok = cleanRel(a.Path)
		if !ok {
			return errorf("%s: %s", errOutside, a.Path)
		}
		if _, err := s.root.Stat(native(rel)); escapes(err) {
			return errorf("%s: %s", errOutside, a.Path)
		}
	}
	n := max(1, min(a.Count, 100))
	cmd := gitReadCmd("log", "--oneline", fmt.Sprintf("-%d", n))
	var env []string
	if a.Path != "" && rel != "." {
		cmd = append(cmd, "--", native(rel))
		env = []string{"GIT_LITERAL_PATHSPECS=1"}
	} else {
		cmd = append(cmd, "--", ".")
	}
	ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, strings.Join(cmd, " "))
	if errRes.IsError {
		return errRes
	}
	defer release()
	defer cancel()

	s.gitMu.Lock()
	defer s.gitMu.Unlock()
	return s.runLocked(ctx, gitTimeout, env, cmd...)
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
	ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, "git commit")
	if errRes.IsError {
		return errRes
	}
	defer release()
	defer cancel()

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
	added := s.runLocked(ctx, gitTimeout, litEnv, append([]string{"git", "-c", "core.fsmonitor=false", "add", "--"}, rels...)...)
	if added.IsError || strings.HasPrefix(added.Text, "exit code") {
		return added
	}
	// --only commits exclusively rels, leaving any other files the user had
	// already staged in the index untouched.
	return s.runLocked(ctx, gitTimeout, litEnv, append([]string{"git", "-c", "core.fsmonitor=false", "commit", "--only", "-m", a.Message, "--"}, rels...)...)
}

// ensureGitTopLevel verifies that the server folder is the root of the git
// repository. Must be called with runSem and gitMu held.
func ensureGitTopLevel(ctx context.Context, s *Server) string {
	res := s.runLocked(ctx, gitTimeout, nil, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "rev-parse", "--show-toplevel")
	if res.IsError {
		return res.Text
	}
	if strings.HasPrefix(res.Text, "exit code") {
		return ""
	}
	top := filepath.FromSlash(strings.TrimSpace(res.Text))
	fiTop, err1 := os.Stat(top)
	fiBase, err2 := os.Stat(s.realBase)
	if err1 != nil || err2 != nil || !os.SameFile(fiTop, fiBase) {
		return "Error: git_branch requires the server folder to be the git repository root"
	}
	return ""
}

// checkBranchProtectedPaths refuses branch switches that would touch protected
// paths (.mcp/, .git/) tracked in the current index or in targetRef.
// Must be called with runSem and gitMu held.
func checkBranchProtectedPaths(ctx context.Context, s *Server, targetRef string) string {
	res := s.runLocked(ctx, gitTimeout, nil, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotepath=false", "ls-files")
	if res.IsError {
		return res.Text
	}
	if !strings.HasPrefix(res.Text, "exit code") && res.Text != "ok" {
		for _, line := range strings.Split(res.Text, "\n") {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			if blockedParts(strings.Split(filepath.ToSlash(p), "/")) != "" {
				return fmt.Sprintf("Error: refusing branch switch because tracked path %s is protected", p)
			}
		}
	}

	res = s.runLocked(ctx, gitTimeout, nil, "git", "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.quotepath=false", "ls-tree", "-r", "--name-only", targetRef)
	if res.IsError {
		return res.Text
	}
	if !strings.HasPrefix(res.Text, "exit code") && res.Text != "ok" {
		for _, line := range strings.Split(res.Text, "\n") {
			p := strings.TrimSpace(line)
			if p == "" {
				continue
			}
			if blockedParts(strings.Split(filepath.ToSlash(p), "/")) != "" {
				return fmt.Sprintf("Error: refusing branch switch because target %s tracks protected path %s", targetRef, p)
			}
		}
	}
	return ""
}

func gitBranch(ctx context.Context, s *Server, args json.RawMessage) Result {
	a := struct {
		Action string `json:"action"`
		Name   string `json:"name"`
		From   string `json:"from"`
	}{Action: "list"}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	if a.Action == "" {
		a.Action = "list"
	}
	switch a.Action {
	case "list":
		if a.Name != "" || a.From != "" {
			return errorf("Error: action 'list' does not accept name or from")
		}
		cmd := []string{"git", "--no-optional-locks", "-c", "core.fsmonitor=false", "branch", "--list", "--no-color"}
		ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, strings.Join(cmd, " "))
		if errRes.IsError {
			return errRes
		}
		defer release()
		defer cancel()

		s.gitMu.Lock()
		defer s.gitMu.Unlock()
		return s.runLocked(ctx, gitTimeout, nil, cmd...)
	case "switch":
		if a.Name == "" {
			return errorf("Error: missing argument: name")
		}
		if !validGitRefArg(a.Name) {
			return errorf("Error: invalid branch name: %s", a.Name)
		}
		if a.From != "" {
			return errorf("Error: action 'switch' does not accept from")
		}
		ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, "git switch "+a.Name)
		if errRes.IsError {
			return errRes
		}
		defer release()
		defer cancel()

		s.fsMu.Lock()
		defer s.fsMu.Unlock()
		s.gitMu.Lock()
		defer s.gitMu.Unlock()
		if msg := ensureGitTopLevel(ctx, s); msg != "" {
			return errorf("%s", msg)
		}
		if msg := checkBranchProtectedPaths(ctx, s, a.Name); msg != "" {
			return errorf("%s", msg)
		}
		return s.runLocked(ctx, gitTimeout, nil, "git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull, "switch", a.Name)
	case "create":
		if a.Name == "" {
			return errorf("Error: missing argument: name")
		}
		if !validGitRefArg(a.Name) {
			return errorf("Error: invalid branch name: %s", a.Name)
		}
		if a.From != "" && !validGitRefArg(a.From) {
			return errorf("Error: invalid git ref: %s", a.From)
		}
		ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, "git switch -c "+a.Name)
		if errRes.IsError {
			return errRes
		}
		defer release()
		defer cancel()

		s.fsMu.Lock()
		defer s.fsMu.Unlock()
		s.gitMu.Lock()
		defer s.gitMu.Unlock()
		if msg := ensureGitTopLevel(ctx, s); msg != "" {
			return errorf("%s", msg)
		}
		if a.From != "" {
			if msg := checkBranchProtectedPaths(ctx, s, a.From); msg != "" {
				return errorf("%s", msg)
			}
			return s.runLocked(ctx, gitTimeout, nil, "git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull, "switch", "-c", a.Name, a.From)
		}
		return s.runLocked(ctx, gitTimeout, nil, "git", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull, "switch", "-c", a.Name)
	case "delete":
		if a.Name == "" {
			return errorf("Error: missing argument: name")
		}
		if !validGitRefArg(a.Name) {
			return errorf("Error: invalid branch name: %s", a.Name)
		}
		if a.From != "" {
			return errorf("Error: action 'delete' does not accept from")
		}
		ctx, cancel, release, errRes := s.acquireRun(ctx, gitTimeout, "git branch -d "+a.Name)
		if errRes.IsError {
			return errRes
		}
		defer release()
		defer cancel()

		s.gitMu.Lock()
		defer s.gitMu.Unlock()
		if msg := ensureGitTopLevel(ctx, s); msg != "" {
			return errorf("%s", msg)
		}
		return s.runLocked(ctx, gitTimeout, nil, "git", "-c", "core.fsmonitor=false", "branch", "-d", a.Name)
	default:
		return errorf("Error: invalid action %q (want list, switch, create or delete)", a.Action)
	}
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
	var a struct {
		Path   string `json:"path"`
		Filter string `json:"filter"`
	}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	target := "./..."
	if trimmed := strings.TrimSpace(a.Path); trimmed != "" {
		norm := strings.ReplaceAll(trimmed, `\`, "/")
		recursive := false
		switch {
		case norm == "..." || norm == "./...":
			norm = "."
			recursive = true
		case strings.HasSuffix(norm, "/..."):
			norm = strings.TrimSuffix(norm, "/...")
			recursive = true
		}
		rel, ok := cleanRel(norm)
		if !ok {
			return errorf("%s: %s", errOutside, a.Path)
		}
		fi, err := s.root.Stat(native(rel))
		if escapes(err) {
			return errorf("%s: %s", errOutside, a.Path)
		}
		if err != nil {
			return errorf("Error: path not found: %s", a.Path)
		}
		if !fi.IsDir() {
			return errorf("Error: pass a package directory (not a file) to go_test: %s", a.Path)
		}
		switch {
		case rel == "." && recursive:
			target = "./..."
		case rel == ".":
			target = "."
		case recursive:
			target = "./" + rel + "/..."
		default:
			target = "./" + rel
		}
	}
	cmd := []string{"go", "test"}
	if a.Filter != "" {
		cmd = append(cmd, "-run="+a.Filter)
	}
	cmd = append(cmd, target)
	return s.run(ctx, 600*time.Second, nil, cmd...)
}

// ── python ───────────────────────────────────────────────────────────────────

// resolvePytest chooses the pytest command for the project: project .venv/venv
// first (verifying the venv directory is a real directory inside the repo),
// then uv when uv.lock and uv are present, then global pytest / python -m pytest.
func resolvePytest(s *Server) []string {
	binDir := "bin"
	candidates := []string{"python", "python3"}
	if runtime.GOOS == "windows" {
		binDir = "Scripts"
		candidates = []string{"python.exe"}
	}
	for _, venvDir := range []string{".venv", "venv"} {
		venvPath := filepath.Join(s.base, venvDir)
		fi, err := os.Lstat(venvPath)
		if err != nil || !fi.IsDir() {
			continue
		}
		binPath := filepath.Join(venvPath, binDir)
		bfi, err := os.Lstat(binPath)
		if err != nil || !bfi.IsDir() {
			continue
		}
		for _, exe := range candidates {
			exePath := filepath.Join(binPath, exe)
			if efi, err := os.Stat(exePath); err == nil && efi.Mode().IsRegular() {
				return []string{exePath, "-m", "pytest"}
			}
		}
	}
	if fi, err := os.Stat(filepath.Join(s.base, "uv.lock")); err == nil && !fi.IsDir() {
		if _, err := exec.LookPath(lookPath("uv")); err == nil {
			return []string{"uv", "run", "pytest"}
		}
	}
	if _, err := exec.LookPath(lookPath("pytest")); err == nil {
		return []string{"pytest"}
	}
	if runtime.GOOS == "windows" {
		return []string{"python", "-m", "pytest"}
	}
	return []string{"python3", "-m", "pytest"}
}

func runPytest(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path   string `json:"path"`
		Filter string `json:"filter"`
	}
	if msg := decodeArgs(args, &a); msg != "" {
		return errorf("%s", msg)
	}
	cmd := append(resolvePytest(s), "-q", "--tb=short", "--no-header")
	if a.Filter != "" {
		cmd = append(cmd, "-k="+a.Filter)
	}
	if trimmed := strings.TrimSpace(a.Path); trimmed != "" {
		if strings.ContainsRune(trimmed, 0) {
			return errorf("Error: invalid pytest path: %s", a.Path)
		}
		pathPart, nodeID, hasNode := strings.Cut(trimmed, "::")
		if hasNode && (nodeID == "" || strings.HasPrefix(nodeID, "-")) {
			return errorf("Error: invalid pytest node ID: %s", a.Path)
		}
		rel, ok := cleanRel(pathPart)
		if !ok {
			return errorf("%s: %s", errOutside, a.Path)
		}
		if _, err := s.root.Stat(native(rel)); escapes(err) {
			return errorf("%s: %s", errOutside, a.Path)
		} else if err != nil {
			return errorf("Error: path not found: %s", a.Path)
		}
		target := "."
		if rel != "." {
			target = "." + string(filepath.Separator) + native(rel)
		}
		if hasNode {
			target += "::" + nodeID
		}
		cmd = append(cmd, "--", target)
	}
	return s.run(ctx, 600*time.Second, nil, cmd...)
}
