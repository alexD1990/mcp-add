package mcpserver

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ── what git_branch may switch to ────────────────────────────────────────────
//
// Switching branches writes files, so it could replace .mcp/config.json with
// one that turns on more tools. A switch that touches a protected path is
// refused. For that to hold, what is checked must be exactly what git then
// switches to, all of its files must be looked at, and any doubt is a no.

// protectedPaths finds the first protected path in a NUL-separated list
// written to it. It looks at everything and keeps only the current path.
type protectedPaths struct {
	base  string
	part  []byte
	found string
}

func (w *protectedPaths) Write(p []byte) (int, error) {
	for _, c := range p {
		if c != 0 {
			w.part = append(w.part, c)
			continue
		}
		if path := string(w.part); w.found == "" && w.blocked(path) {
			w.found = path
		}
		w.part = w.part[:0]
	}
	return len(p), nil
}

func (w *protectedPaths) blocked(path string) bool {
	if blockedParts(strings.Split(path, "/")) != "" {
		return true
	}
	if w.base == "" || !strings.Contains(path, "~") {
		return false
	}
	for _, resolved := range resolveShortPath(w.base, path) {
		if blockedParts(strings.Split(resolved, "/")) != "" {
			return true
		}
	}
	return false
}

// resolveShortPath returns slash-separated paths with the longest existing
// prefix of path resolved through EvalSymlinks. On Windows that expands 8.3
// short names such as MCP~1 to the real directory name.
func resolveShortPath(base, path string) []string {
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		realBase = base
	}
	parts := strings.Split(path, "/")
	for i := len(parts); i >= 1; i-- {
		prefix := filepath.Join(base, filepath.FromSlash(strings.Join(parts[:i], "/")))
		if _, err := os.Lstat(prefix); err != nil {
			continue
		}
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(realBase, resolved)
		if err != nil {
			rel = resolved
		}
		full := filepath.ToSlash(rel)
		if i < len(parts) {
			full += "/" + strings.Join(parts[i:], "/")
		}
		return []string{full}
	}
	return nil
}

// findProtected runs a git command that lists paths (with -z) and returns the
// first protected one, or an error message when git could not list them.
func (s *Server) findProtected(ctx context.Context, args ...string) (path, errMsg string) {
	list := &protectedPaths{base: s.base}
	stderr := &limitedBuffer{max: s.runLimit()}
	res := s.runTo(ctx, gitTimeout, nil, list, stderr, func() string {
		return truncate(strings.TrimSpace(stderr.buf.String()))
	}, append([]string{"git", "--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
	switch {
	case res.IsError:
		return "", res.Text
	case strings.HasPrefix(res.Text, "exit code"):
		return "", "Error: could not check the files of the branch: " + res.Text
	}
	return list.found, ""
}

// checkBranchProtectedPaths refuses a switch to commit when it or the current
// index has a protected path. Must be called with runSem and gitMu held.
func checkBranchProtectedPaths(ctx context.Context, s *Server, name, commit string) string {
	p, errMsg := s.findProtected(ctx, "ls-files", "-z")
	if errMsg != "" {
		return errMsg
	}
	if p != "" {
		return fmt.Sprintf("Error: refusing branch switch because tracked path %s is protected", p)
	}
	p, errMsg = s.findProtected(ctx, "ls-tree", "-r", "-z", "--name-only", commit)
	if errMsg != "" {
		return errMsg
	}
	if p != "" {
		return fmt.Sprintf("Error: refusing branch switch because target %s tracks protected path %s", name, p)
	}
	return ""
}

// commitOf returns the id of the one commit that rev names, or "". rev must not
// start with "-" (see validGitRefArg).
func (s *Server) commitOf(ctx context.Context, rev string) string {
	res := s.runLocked(ctx, gitTimeout, nil, "git", "--no-optional-locks", "-c", "core.fsmonitor=false",
		"rev-parse", "--verify", "--quiet", rev+"^{commit}")
	id := res.Text
	if res.IsError || (len(id) != 40 && len(id) != 64) || strings.Trim(id, "0123456789abcdef") != "" {
		return ""
	}
	return id
}

// remoteBranches returns the full names of the remote-tracking branches
// called name: refs/remotes/origin/name and so on.
func (s *Server) remoteBranches(ctx context.Context, name string) (refs []string, errMsg string) {
	if strings.ContainsAny(name, "*?[\\") {
		return nil, "" // not possible in a branch name, but a pattern here
	}
	res := s.runLocked(ctx, gitTimeout, nil, "git", "--no-optional-locks", "-c", "core.fsmonitor=false",
		"for-each-ref", "--format=%(refname)", "refs/remotes/*/"+name)
	if res.IsError || strings.HasPrefix(res.Text, "exit code") {
		return nil, "Error: could not list remote branches: " + res.Text
	}
	for _, ref := range strings.Split(res.Text, "\n") {
		if strings.HasPrefix(ref, "refs/remotes/") && strings.HasSuffix(ref, "/"+name) {
			refs = append(refs, ref)
		}
	}
	return refs, ""
}

// switchArgs returns the arguments for git switch to go to the branch name,
// after checking what is in it. Like git, it makes a local branch when there
// is none and exactly one remote has it. Must be called with runSem and gitMu
// held.
func switchArgs(ctx context.Context, s *Server, name string) (args []string, errMsg string) {
	// The full name, since a tag may be called the same.
	if commit := s.commitOf(ctx, "refs/heads/"+name); commit != "" {
		return []string{"--no-guess", name}, checkBranchProtectedPaths(ctx, s, name, commit)
	}
	refs, errMsg := s.remoteBranches(ctx, name)
	switch {
	case errMsg != "":
		return nil, errMsg
	case len(refs) == 0:
		return nil, "Error: branch not found: " + name
	case len(refs) > 1:
		return nil, fmt.Sprintf("Error: more than one remote has %s; use action 'create' with from set to one of: %s",
			name, strings.ReplaceAll(strings.Join(refs, ", "), "refs/remotes/", ""))
	}
	commit := s.commitOf(ctx, refs[0])
	if commit == "" {
		return nil, "Error: branch not found: " + name
	}
	return []string{"--track", "-c", name, refs[0]}, checkBranchProtectedPaths(ctx, s, name, commit)
}

// startPoint resolves from, where a new branch is to start, the way git
// switch does: a local branch, then a remote one, then anything else that
// names one commit. It returns a name that can't mean anything else, after
// checking what is in it. Must be called with runSem and gitMu held.
func startPoint(ctx context.Context, s *Server, from string) (start, errMsg string) {
	for _, ref := range []string{"refs/heads/" + from, "refs/remotes/" + from} {
		// The full name, not the commit: git sets the upstream from it.
		if commit := s.commitOf(ctx, ref); commit != "" {
			return ref, checkBranchProtectedPaths(ctx, s, from, commit)
		}
	}
	commit := s.commitOf(ctx, from)
	if commit == "" {
		return "", "Error: not a branch, tag or commit: " + from
	}
	return commit, checkBranchProtectedPaths(ctx, s, from, commit)
}
