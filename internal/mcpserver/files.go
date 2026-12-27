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

// secretFileName reports whether name is a secret file that read_file and
// search_content must not expose.
func secretFileName(name string) bool {
	n := strings.ToLower(strings.TrimRight(name, ". "))
	if n == ".env" {
		return true
	}
	if strings.HasPrefix(n, ".env.") {
		switch n {
		case ".env.example", ".env.sample", ".env.template":
			return false
		}
		return true
	}
	switch n {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa",
		".npmrc", ".netrc", ".pypirc", "credentials.json":
		return true
	}
	switch path.Ext(n) {
	case ".pem", ".key", ".p12", ".pfx":
		return true
	}
	return false
}

// secretPath reports whether rel names a .git file or a secret file.
func secretPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, part := range parts {
		p := strings.TrimRight(part, ". ")
		if strings.EqualFold(p, ".git") {
			return true
		}
	}
	if len(parts) == 0 {
		return false
	}
	return secretFileName(parts[len(parts)-1])
}

func (s *Server) fileLimit() int64 {
	if s.maxFileBytes > 0 {
		return s.maxFileBytes
	}
	return defaultMaxFileBytes
}

func (s *Server) listLimit() int {
	if s.maxListEntries > 0 {
		return s.maxListEntries
	}
	return defaultMaxListEntries
}

func (s *Server) searchHitLimit() int {
	if s.maxSearchHits > 0 {
		return s.maxSearchHits
	}
	return defaultMaxSearchHits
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

// splitLinesPreserve splits text into lines while keeping each line's original
// line ending. A single trailing '\n' does not create an extra empty line.
func splitLinesPreserve(text string) []string {
	if text == "" {
		return nil
	}
	var lines []string
	rem := text
	for len(rem) > 0 {
		idx := strings.IndexByte(rem, '\n')
		if idx < 0 {
			lines = append(lines, rem)
			break
		}
		lines = append(lines, rem[:idx+1])
		rem = rem[idx+1:]
	}
	return lines
}

// countLines counts lines in text using the same rule as splitLinesPreserve.
func countLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

func readFile(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path      string `json:"path"`
		StartLine *int   `json:"start_line"`
		EndLine   *int   `json:"end_line"`
	}
	if msg := decodeArgs(args, &a, "path"); msg != "" {
		return errorf("%s", msg)
	}
	if a.StartLine != nil && *a.StartLine < 1 {
		return errorf("Error: start_line must be >= 1")
	}
	if a.EndLine != nil && *a.EndLine < 1 {
		return errorf("Error: end_line must be >= 1")
	}
	if a.StartLine != nil && a.EndLine != nil && *a.EndLine < *a.StartLine {
		return errorf("Error: end_line must be >= start_line")
	}
	rel, ok := cleanRel(a.Path)
	if !ok {
		return errorf(errOutside)
	}
	if secretPath(rel) {
		return errorf("Error: reading secret files is not allowed: %s", a.Path)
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

	// Fast path: full file with no line range and within limits is returned byte-exact.
	if a.StartLine == nil && a.EndLine == nil &&
		(s.maxReadLines <= 0 || (countLines(text) <= s.maxReadLines && utf8.RuneCountInString(text) <= maxOutput)) {
		return Result{Text: text}
	}

	if len(text) == 0 {
		if a.StartLine != nil && *a.StartLine > 1 {
			return errorf("Error: start_line %d exceeds file length (0 lines)", *a.StartLine)
		}
		return Result{Text: ""}
	}

	lines := splitLinesPreserve(text)
	totalLines := len(lines)
	if a.StartLine != nil && *a.StartLine > totalLines {
		return errorf("Error: start_line %d exceeds file length (%d lines)", *a.StartLine, totalLines)
	}
	start := 1
	if a.StartLine != nil {
		start = *a.StartLine
	}
	var end int
	switch {
	case a.EndLine != nil:
		end = min(*a.EndLine, totalLines)
	case s.maxReadLines > 0:
		end = min(start+s.maxReadLines-1, totalLines)
	default:
		end = totalLines
	}

	var b strings.Builder
	runeCount := 0
	actualEnd := start - 1
	for i := start - 1; i < end; i++ {
		ln := lines[i]
		lnRunes := utf8.RuneCountInString(ln)
		if i == start-1 && lnRunes > maxOutput {
			b.WriteString(truncate(ln))
			actualEnd = start
			break
		}
		if runeCount+lnRunes > maxOutput {
			break
		}
		b.WriteString(ln)
		runeCount += lnRunes
		actualEnd = i + 1
	}
	out := b.String()
	if start > 1 || actualEnd < totalLines {
		out = strings.TrimSuffix(out, "\n")
		out = strings.TrimSuffix(out, "\r")
		out += fmt.Sprintf("\n... [mcp: truncated, showing lines %d-%d of %d; pass start_line and end_line to read more — use edit_file rather than write_file on partial reads]", start, actualEnd, totalLines)
	}
	return Result{Text: out}
}

func listDirectory(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path  string `json:"path"`
		Depth *int   `json:"depth"`
		Glob  string `json:"glob"`
	}
	if msg := decodeArgs(args, &a, "path"); msg != "" {
		return errorf("%s", msg)
	}
	depth := 1
	if a.Depth != nil {
		depth = *a.Depth
	}
	if depth < 1 {
		depth = 1
	} else if depth > 5 {
		depth = 5
	}
	if a.Glob != "" {
		if _, err := path.Match(a.Glob, "x"); err != nil {
			return errorf("Error: invalid glob pattern: %s", a.Glob)
		}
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

	limit := s.listLimit()
	if depth == 1 && a.Glob == "" {
		entries, err := fs.ReadDir(fsys, rel)
		if err != nil {
			return errorf("Error: %v", err)
		}
		truncated := false
		if len(entries) > limit {
			entries = entries[:limit]
			truncated = true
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
		out := strings.Join(names, "\n")
		if truncated {
			out += fmt.Sprintf("\n... (showing %d entries; narrow path, depth or glob)", len(names))
		}
		return textResult(out)
	}

	const maxVisited = 10_000
	var names []string
	truncated := false
	visited := 0
	var walk func(dir, prefix string, curDepth int)
	walk = func(dir, prefix string, curDepth int) {
		if ctx.Err() != nil {
			return
		}
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if ctx.Err() != nil || truncated {
				return
			}
			visited++
			if visited > maxVisited {
				truncated = true
				return
			}
			name := e.Name()
			fullPath := path.Join(dir, name)
			relEntry := name
			if prefix != "" {
				relEntry = prefix + "/" + name
			}
			isSymlink := e.Type()&fs.ModeSymlink != 0
			isDir := e.IsDir()
			if isSymlink {
				fi, err := fs.Stat(fsys, fullPath)
				if err != nil {
					continue // escapes(err) or broken symlink
				}
				isDir = fi.IsDir()
			}

			include := true
			if a.Glob != "" {
				include, _ = path.Match(a.Glob, name)
			}
			if include {
				if len(names) >= limit {
					truncated = true
					return
				}
				if isDir {
					names = append(names, relEntry+"/")
				} else {
					names = append(names, relEntry)
				}
			}

			if isDir && !isSymlink && curDepth < depth && !skipDirs[name] {
				walk(fullPath, relEntry, curDepth+1)
			}
		}
	}
	walk(rel, "", 1)
	if ctx.Err() != nil {
		return errorf("Error: cancelled")
	}

	out := strings.Join(names, "\n")
	if truncated {
		out += fmt.Sprintf("\n... (showing %d entries; narrow path, depth or glob)", len(names))
	}
	return textResult(out)
}

func clipMatchLine(line, query string, maxRunes int) string {
	if maxRunes <= 0 || len(line) <= maxRunes {
		return line
	}
	byteIdx := strings.Index(line, query)
	if byteIdx < 0 {
		n, pos := 0, 0
		for pos < len(line) && n < maxRunes {
			_, size := utf8.DecodeRuneInString(line[pos:])
			pos += size
			n++
		}
		if pos >= len(line) {
			return line
		}
		return line[:pos] + "..."
	}
	margin := (maxRunes + 1) * utf8.UTFMax
	winStart := byteIdx - margin
	if winStart < 0 {
		winStart = 0
	}
	for winStart < byteIdx && !utf8.RuneStart(line[winStart]) {
		winStart++
	}
	matchEndByte := byteIdx + len(query)
	winEnd := matchEndByte + margin
	if winEnd >= len(line) {
		winEnd = len(line)
	} else {
		for winEnd > matchEndByte && !utf8.RuneStart(line[winEnd]) {
			winEnd--
		}
	}

	window := line[winStart:winEnd]
	runes := []rune(window)
	if winStart == 0 && winEnd == len(line) && len(runes) <= maxRunes {
		return line
	}
	matchStart := utf8.RuneCountInString(line[winStart:byteIdx])
	matchLen := utf8.RuneCountInString(query)
	if matchLen >= maxRunes {
		var b strings.Builder
		if winStart > 0 || matchStart > 0 {
			b.WriteString("...")
		}
		b.WriteString(query)
		if winEnd < len(line) || matchStart+matchLen < len(runes) {
			b.WriteString("...")
		}
		return b.String()
	}
	ctx := (maxRunes - matchLen) / 2
	start := matchStart - ctx
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = max(0, end-maxRunes)
	}
	var b strings.Builder
	if winStart > 0 || start > 0 {
		b.WriteString("...")
	}
	b.WriteString(string(runes[start:end]))
	if winEnd < len(line) || end < len(runes) {
		b.WriteString("...")
	}
	return b.String()
}

func searchContent(ctx context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		Path  string `json:"path"`
		Query string `json:"query"`
		Glob  string `json:"glob"`
	}
	if msg := decodeArgs(args, &a, "path", "query"); msg != "" {
		return errorf("%s", msg)
	}
	if a.Query == "" {
		return errorf("Error: query must not be empty")
	}
	if a.Glob != "" {
		if _, err := path.Match(a.Glob, "x"); err != nil {
			return errorf("Error: invalid glob pattern: %s", a.Glob)
		}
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
		if skipDirs[part] || strings.EqualFold(part, ".git") {
			return Result{Text: "No matches."}
		}
	}

	const maxExtraCount = 500
	limit := s.fileLimit()
	maxHits := s.searchHitLimit()
	var hits []string
	totalRunes := 0
	capped := false
	extraHits := 0
	extraLimitHit := false

	err = fs.WalkDir(fsys, rel, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable: skip it
		}
		if d.IsDir() {
			if p != rel && (skipDirs[d.Name()] || strings.EqualFold(d.Name(), ".git")) {
				return fs.SkipDir
			}
			return nil
		}
		if secretPath(p) {
			return nil
		}
		if a.Glob != "" {
			if ok, _ := path.Match(a.Glob, d.Name()); !ok {
				return nil
			}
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
				if !capped {
					clipped := clipMatchLine(line, a.Query, maxSearchLineRunes)
					hit := fmt.Sprintf("%s:%d: %s", p, lineNo, clipped)
					addRunes := utf8.RuneCountInString(hit)
					if len(hits) > 0 {
						addRunes++ // '\n'
					}
					if len(hits) < maxHits && (len(hits) == 0 || totalRunes+addRunes <= maxOutput) {
						hits = append(hits, hit)
						totalRunes += addRunes
					} else {
						capped = true
						extraHits++
					}
				} else {
					extraHits++
				}
				if extraHits >= maxExtraCount {
					extraLimitHit = true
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
	out := truncate(strings.Join(hits, "\n"))
	if extraHits > 0 {
		if extraLimitHit {
			out += fmt.Sprintf("\n... (%d+ more matches; narrow path, glob or query)", extraHits)
		} else {
			out += fmt.Sprintf("\n... (+%d more matches; narrow path, glob or query)", extraHits)
		}
	}
	return textResult(out)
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

// matchLines returns the 1-based line numbers of up to maxLines
// non-overlapping occurrences of substr in text.
func matchLines(text, substr string, maxLines int) []int {
	if substr == "" || maxLines <= 0 {
		return nil
	}
	var lines []int
	lineNo := 1
	pos := 0
	for len(lines) < maxLines {
		idx := strings.Index(text[pos:], substr)
		if idx < 0 {
			break
		}
		lineNo += strings.Count(text[pos:pos+idx], "\n")
		lines = append(lines, lineNo)
		next := pos + idx + len(substr)
		lineNo += strings.Count(text[pos+idx:next], "\n")
		pos = next
	}
	return lines
}

func editFile(_ context.Context, s *Server, args json.RawMessage) Result {
	type editOp struct {
		OldText *string `json:"old_text"`
		NewText *string `json:"new_text"`
	}
	var a struct {
		Path    string   `json:"path"`
		OldText *string  `json:"old_text"`
		NewText *string  `json:"new_text"`
		Edits   []editOp `json:"edits"`
	}
	if msg := decodeArgs(args, &a, "path"); msg != "" {
		return errorf("%s", msg)
	}
	type pair struct {
		oldText string
		newText string
	}
	var ops []pair
	if len(a.Edits) > 0 {
		if a.OldText != nil || a.NewText != nil {
			return errorf("Error: pass either old_text/new_text or edits, not both")
		}
		ops = make([]pair, len(a.Edits))
		for i, e := range a.Edits {
			if e.OldText == nil {
				return errorf("Error: edit %d: missing argument: old_text", i+1)
			}
			if e.NewText == nil {
				return errorf("Error: edit %d: missing argument: new_text", i+1)
			}
			if *e.OldText == "" {
				return errorf("Error: edit %d: old_text must not be empty", i+1)
			}
			ops[i] = pair{oldText: *e.OldText, newText: *e.NewText}
		}
	} else {
		if a.OldText == nil {
			return errorf("Error: missing argument: old_text")
		}
		if a.NewText == nil {
			return errorf("Error: missing argument: new_text")
		}
		if *a.OldText == "" {
			return errorf("Error: old_text must not be empty")
		}
		ops = []pair{{oldText: *a.OldText, newText: *a.NewText}}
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

	crlf := func(s string) string {
		return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
	}
	for i, op := range ops {
		oldText, newText := op.oldText, op.newText
		count := strings.Count(text, oldText)
		if count == 0 && strings.Contains(text, "\r\n") && strings.Contains(oldText, "\n") {
			// The model sends \n, the file has \r\n: match in the file's style.
			oldText, newText = crlf(oldText), crlf(newText)
			count = strings.Count(text, oldText)
		}
		prefix := ""
		if len(ops) > 1 {
			prefix = fmt.Sprintf("edit %d: ", i+1)
		}
		if count == 0 {
			return errorf("Error: %sold_text found 0 times (must be exactly 1)", prefix)
		}
		if count > 1 {
			nums := matchLines(text, oldText, 5)
			parts := make([]string, len(nums))
			for j, n := range nums {
				parts[j] = fmt.Sprint(n)
			}
			return errorf("Error: %sold_text found %d times (at lines %s; must be exactly 1)", prefix, count, strings.Join(parts, ", "))
		}
		text = strings.Replace(text, oldText, newText, 1)
	}
	if err := s.writeAll(rel, encodeText(text, enc)); err != nil {
		return errorf("Error: %v", err)
	}
	if len(ops) > 1 {
		return textResult(fmt.Sprintf("Applied %d edits to %s", len(ops), rel))
	}
	return textResult("Edited " + rel)
}

// regularFile returns the info of the file at rel, or what is wrong with it.
// Symlinks are refused rather than followed, so what is moved or deleted is
// always what the path names. arg is the path as the model gave it.
func (s *Server) regularFile(rel, arg string) (fs.FileInfo, string) {
	fi, err := s.root.Lstat(native(rel))
	switch {
	case escapes(err):
		return nil, errOutside
	case errors.Is(err, fs.ErrNotExist):
		return nil, "Error: file not found: " + arg
	case err != nil:
		return nil, "Error: " + err.Error()
	case fi.IsDir():
		return nil, "Error: is a directory: " + arg
	case !fi.Mode().IsRegular():
		return nil, "Error: not a regular file: " + arg
	}
	return fi, ""
}

func moveFile(_ context.Context, s *Server, args json.RawMessage) Result {
	var a struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if msg := decodeArgs(args, &a, "from", "to"); msg != "" {
		return errorf("%s", msg)
	}
	from, ok := cleanRel(a.From)
	if !ok {
		return errorf(errOutside)
	}
	to, ok := cleanRel(a.To)
	if !ok {
		return errorf(errOutside)
	}
	if from == to {
		return errorf("Error: from and to are the same path: %s", a.From)
	}
	if strings.HasSuffix(a.To, "/") || strings.HasSuffix(a.To, `\`) {
		return errorf("Error: to must include the file name, not just a folder: %s", a.To)
	}
	s.fsMu.Lock()
	defer s.fsMu.Unlock()

	for _, rel := range []string{from, to} {
		if msg := s.checkWrite(rel); msg != "" {
			return errorf("%s", msg)
		}
	}
	src, msg := s.regularFile(from, a.From)
	if msg != "" {
		return errorf("%s", msg)
	}
	dst, err := s.root.Lstat(native(to))
	switch {
	case err == nil:
		// Where the file system ignores case, foo.ts "exists" when renaming
		// Foo.ts to it, but it is the same file.
		caseOnly := path.Dir(from) == path.Dir(to) && strings.EqualFold(from, to) && os.SameFile(src, dst)
		if !caseOnly {
			return errorf("Error: already exists: %s", a.To)
		}
	case escapes(err):
		return errorf(errOutside)
	case !errors.Is(err, fs.ErrNotExist):
		return errorf("Error: %v", err)
	}
	if err := s.mkdirAll(path.Dir(to)); err != nil {
		if escapes(err) {
			return errorf(errOutside)
		}
		return errorf("Error: %v", err)
	}
	// As in writeFile: check again now that the parent folders exist.
	if msg := s.checkWrite(to); msg != "" {
		return errorf("%s", msg)
	}
	if err := s.root.Rename(native(from), native(to)); err != nil {
		if escapes(err) {
			return errorf(errOutside)
		}
		return errorf("Error: %v", err)
	}
	return textResult(fmt.Sprintf("Moved %s to %s", from, to))
}

func deleteFile(_ context.Context, s *Server, args json.RawMessage) Result {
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
	s.fsMu.Lock()
	defer s.fsMu.Unlock()

	if msg := s.checkWrite(rel); msg != "" {
		return errorf("%s", msg)
	}
	// Remove would also take an empty folder, so the type is checked first.
	if _, msg := s.regularFile(rel, a.Path); msg != "" {
		return errorf("%s", msg)
	}
	if err := s.root.Remove(native(rel)); err != nil {
		if escapes(err) {
			return errorf(errOutside)
		}
		return errorf("Error: %v", err)
	}
	return textResult("Deleted " + rel)
}
