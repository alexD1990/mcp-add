package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const errOutside = "Error: path is outside BASE_DIR"

// skipDirs are not searched by search_content.
var skipDirs = map[string]bool{
	".git": true, ".venv": true, "venv": true, "node_modules": true,
	"dist": true, "bin": true, "__pycache__": true,
	"target": true, "build": true, "out": true, ".next": true,
	".nuxt": true, "vendor": true, "coverage": true, ".cache": true,
	".terraform": true,
}

var errSearchLimit = errors.New("search output limit reached")

func (s *Server) fileLimit() int64 {
	if s.maxFileBytes > 0 {
		return s.maxFileBytes
	}
	return defaultMaxFileBytes
}

// cleanRel turns a path argument into a clean, slash-separated path relative
// to the folder, the way the Python server read it: "", "/" and "." are the
// folder itself and leading slashes are dropped, so "/etc/passwd" means
// etc/passwd in the folder. Backslashes count as slashes. A drive letter or
// a path that leaves the folder with ".." is refused.
func cleanRel(p string) (string, bool) {
	p = strings.ReplaceAll(p, `\`, "/")
	if len(p) >= 2 && p[1] == ':' && isASCIILetter(p[0]) {
		return "", false
	}
	p = strings.TrimLeft(p, "/")
	if p == "" {
		return ".", true
	}
	c := path.Clean(p)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", false
	}
	return c, true
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// escapes reports whether err says a path left the folder (a symlink
// pointing outside it, for example).
func escapes(err error) bool {
	return err != nil && strings.Contains(err.Error(), "path escapes from parent")
}

// native turns a clean relative path into the form os.Root wants.
func native(rel string) string { return filepath.FromSlash(rel) }

// checkWrite says why rel may not be written, or "". Nothing inside .git or
// .mcp may be written, also not through a symlink inside the folder that
// points there: the path is checked with symlinks resolved, as far as it
// exists, plus the parts that don't exist yet.
func (s *Server) checkWrite(rel string) string {
	if msg := blockedParts(strings.Split(rel, "/")); msg != "" {
		return msg
	}
	existing := filepath.Join(s.base, native(rel))
	var rest []string
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		rest = append([]string{filepath.Base(existing)}, rest...)
		existing = parent
	}
	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "Error: " + err.Error()
	}
	r, err := filepath.Rel(s.realBase, resolved)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return errOutside
	}
	return blockedParts(append(strings.Split(filepath.ToSlash(r), "/"), rest...))
}

func blockedParts(parts []string) string {
	for _, p := range parts {
		// Windows strips trailing dots and spaces from path segments, so
		// ".mcp." or ".git " on a new path would otherwise resolve to .mcp/.git.
		p = strings.TrimRight(p, ". ")
		switch {
		case strings.EqualFold(p, ".git"):
			return "Error: writing inside .git is not allowed"
		case strings.EqualFold(p, ".mcp"):
			return "Error: writing inside .mcp is not allowed"
		}
	}
	return ""
}

// checkWriteTree verifies that an existing directory rel holds no .git, .mcp
// or symlink escaping BASE_DIR or pointing into .git or .mcp.
func (s *Server) checkWriteTree(rel string) string {
	var problem string
	fsys := s.root.FS()
	_ = fs.WalkDir(fsys, rel, func(p string, d fs.DirEntry, err error) error {
		if escapes(err) {
			problem = errOutside
			return fs.SkipAll
		}
		if msg := s.checkWrite(p); msg != "" {
			problem = msg
			return fs.SkipAll
		}
		if err == nil && d.Type()&fs.ModeSymlink != 0 {
			if _, serr := fs.Stat(fsys, p); escapes(serr) {
				problem = errOutside
				return fs.SkipAll
			}
		}
		return nil
	})
	return problem
}

func (s *Server) readAll(rel string) ([]byte, error) {
	f, err := s.root.Open(native(rel))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// writeAll writes data to rel, keeping the mode of an existing file.
func (s *Server) writeAll(rel string, data []byte) error {
	f, err := s.root.OpenFile(native(rel), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// mkdirAll creates the folder rel and its parents.
func (s *Server) mkdirAll(rel string) error {
	if rel == "." {
		return nil
	}
	cur := ""
	for _, part := range strings.Split(rel, "/") {
		cur = path.Join(cur, part)
		if err := s.root.Mkdir(native(cur), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// ── read ─────────────────────────────────────────────────────────────────────

func readFile(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path string `json:"path"`
	}
	if msg := decodeArgs(args, &a, "path"); msg != "" {
		return errorf("%s", msg)
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	s.fsMu.RLock()
	defer s.fsMu.RUnlock()

	fi, err := s.root.Stat(native(rel))
	if escapes(err) {
		return errorf(errOutside)
	}
	if err != nil || !fi.Mode().IsRegular() {
		return errorf("Error: not a file: %s", a.Path)
	}
	if limit := s.fileLimit(); fi.Size() > limit {
		return errorf("Error: file too large (%d bytes, max %d): %s", fi.Size(), limit, a.Path)
	}
	data, err := s.readAll(rel)
	if err != nil {
		return errorf("Error: %v", err)
	}
	text, enc := decodeText(data)
	if enc.isUTF8() {
		text = strings.ToValidUTF8(text, "\uFFFD")
	}
	return Result{Text: text}
}

func listDirectory(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path string `json:"path"`
	}
	if msg := decodeArgs(args, &a, "path"); msg != "" {
		return errorf("%s", msg)
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	s.fsMu.RLock()
	defer s.fsMu.RUnlock()

	fsys := s.root.FS()
	fi, err := fs.Stat(fsys, rel)
	if escapes(err) {
		return errorf(errOutside)
	}
	if err != nil || !fi.IsDir() {
		return errorf("Error: not a directory: %s", a.Path)
	}
	entries, err := fs.ReadDir(fsys, rel)
	if err != nil {
		return errorf("Error: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		isDir := e.IsDir()
		if e.Type()&fs.ModeSymlink != 0 {
			if fi, err := fs.Stat(fsys, path.Join(rel, e.Name())); err == nil && fi.IsDir() {
				isDir = true
			}
		}
		if isDir {
			names = append(names, e.Name()+"/")
		} else {
			names = append(names, e.Name())
		}
	}
	return textResult(strings.Join(names, "\n"))
}

func searchContent(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path  string `json:"path"`
		Query string `json:"query"`
	}
	if msg := decodeArgs(args, &a, "path", "query"); msg != "" {
		return errorf("%s", msg)
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	s.fsMu.RLock()
	defer s.fsMu.RUnlock()

	fsys := s.root.FS()
	fi, err := fs.Stat(fsys, rel)
	if escapes(err) {
		return errorf(errOutside)
	}
	if err != nil || !fi.IsDir() {
		return errorf("Error: not a directory: %s", a.Path)
	}
	for _, part := range strings.Split(rel, "/") {
		if skipDirs[part] {
			return Result{Text: "No matches."}
		}
	}

	limit := s.fileLimit()
	var hits []string
	totalRunes := 0
	err = fs.WalkDir(fsys, rel, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable: skip it
		}
		if d.IsDir() {
			if p != rel && skipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		var info fs.FileInfo
		if !d.Type().IsRegular() { // a symlink: only to a file inside the folder
			info, err = fs.Stat(fsys, p)
			if err != nil || !info.Mode().IsRegular() {
				return nil
			}
		} else {
			info, err = d.Info()
			if err != nil {
				return nil
			}
		}
		if info.Size() > limit {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil
		}
		text, enc := decodeText(data)
		if !isText(text, enc) || len(text) == 0 {
			return nil
		}
		rem := strings.TrimSuffix(text, "\n")
		for lineNo := 1; ; lineNo++ {
			var line string
			idx := strings.IndexByte(rem, '\n')
			if idx >= 0 {
				line, rem = rem[:idx], rem[idx+1:]
			} else {
				line = rem
			}
			line = strings.TrimSuffix(line, "\r")
			if strings.Contains(line, a.Query) {
				hit := fmt.Sprintf("%s:%d: %s", p, lineNo, line)
				if len(hits) > 0 {
					totalRunes++ // '\n'
				}
				totalRunes += utf8.RuneCountInString(hit)
				hits = append(hits, hit)
				if totalRunes > maxOutput {
					return errSearchLimit
				}
			}
			if idx < 0 {
				break
			}
		}
		return nil
	})
	if ctx.Err() != nil {
		return errorf("Error: cancelled")
	}
	if err != nil && !errors.Is(err, errSearchLimit) {
		return errorf("Error: %v", err)
	}
	if len(hits) == 0 {
		return textResult("No matches.")
	}
	return textResult(truncate(strings.Join(hits, "\n")))
}

// ── write ────────────────────────────────────────────────────────────────────

func writeFile(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if msg := decodeArgs(args, &a, "path", "content"); msg != "" {
		return errorf("%s", msg)
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	s.fsMu.Lock()
	defer s.fsMu.Unlock()

	if msg := s.checkWrite(rel); msg != "" {
		return errorf("%s", msg)
	}
	if fi, err := s.root.Stat(native(rel)); err == nil && fi.IsDir() {
		return errorf("Error: is a directory: %s", a.Path)
	} else if escapes(err) {
		return errorf(errOutside)
	}
	if err := s.mkdirAll(path.Dir(rel)); err != nil {
		if escapes(err) {
			return errorf(errOutside)
		}
		return errorf("Error: %v", err)
	}
	// Re-check once parent folders exist so EvalSymlinks also resolves Windows
	// 8.3 short names or normalized folder names on disk.
	if msg := s.checkWrite(rel); msg != "" {
		return errorf("%s", msg)
	}
	if err := s.writeAll(rel, []byte(a.Content)); err != nil {
		if escapes(err) {
			return errorf(errOutside)
		}
		return errorf("Error: %v", err)
	}
	return textResult(fmt.Sprintf("Wrote %d chars to %s", utf8.RuneCountInString(a.Content), rel))
}

func editFile(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path    string `json:"path"`
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
	}
	if msg := decodeArgs(args, &a, "path", "old_text", "new_text"); msg != "" {
		return errorf("%s", msg)
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	s.fsMu.Lock()
	defer s.fsMu.Unlock()

	if msg := s.checkWrite(rel); msg != "" {
		return errorf("%s", msg)
	}
	fi, err := s.root.Stat(native(rel))
	if escapes(err) {
		return errorf(errOutside)
	}
	if err != nil || !fi.Mode().IsRegular() {
		return errorf("Error: not a file: %s", a.Path)
	}
	if limit := s.fileLimit(); fi.Size() > limit {
		return errorf("Error: file too large (%d bytes, max %d): %s", fi.Size(), limit, a.Path)
	}
	data, err := s.readAll(rel)
	if err != nil {
		return errorf("Error: %v", err)
	}
	// UTF-8 without a byte order mark is edited byte for byte, so nothing
	// outside the edit changes. UTF-16 and UTF-8 with a byte order mark are
	// decoded, and written back the same way.
	text, enc := decodeText(data)

	oldText, newText := a.OldText, a.NewText
	count := strings.Count(text, oldText)
	if count == 0 && strings.Contains(text, "\r\n") && strings.Contains(oldText, "\n") {
		// The model sends \n, the file has \r\n: match in the file's style.
		crlf := func(s string) string {
			return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
		}
		oldText, newText = crlf(oldText), crlf(newText)
		count = strings.Count(text, oldText)
	}
	if count != 1 {
		return errorf("Error: old_text found %d times (must be exactly 1)", count)
	}
	if err := s.writeAll(rel, encodeText(strings.Replace(text, oldText, newText, 1), enc)); err != nil {
		return errorf("Error: %v", err)
	}
	return textResult("Edited " + rel)
}
