package mcpadd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// ErrAborted means the user declined a prompt. Callers should exit 0.
var ErrAborted = errors.New("aborted")

// RegisterServer puts entry under name in client c's config at configPath,
// keeping everything else in the file. When name is already our server for
// dir (from this or an older mcp add), it is updated without asking and
// keeps the fields the app added; anything else under that name is only
// replaced after asking.
func (u *UI) RegisterServer(c *Client, configPath, name, dir string, entry map[string]any) error {
	cfg, err := readClientConfig(c, configPath)
	if err != nil {
		return err
	}

	servers, err := c.serversForWrite(cfg, configPath)
	if err != nil {
		return err
	}

	if old, exists := servers[name]; exists {
		if e, ours := parseEntry(name, old); ours && e.isForHere(dir) {
			servers[name] = mergeEntry(old, entry)
		} else {
			u.Warnf("'%s' is already configured in %s, for something else.", name, c.Name)
			if !u.Confirm("Overwrite it?", false) {
				return ErrAborted
			}
			servers[name] = entry
		}
	} else {
		servers[name] = entry
	}
	backup, err := writeClientConfig(c, configPath, cfg)
	if err != nil {
		return err
	}
	u.backupNote(c, backup)
	return nil
}

// writeClientConfig writes cfg to a client's config. The file is written as
// plain JSON, so when the client accepts JSONC and the file has comments, the
// original is saved next to it first. Returns the path of that copy, or "".
// If the copy can't be made, the config is left as it is.
func writeClientConfig(c *Client, path string, cfg map[string]any) (backup string, err error) {
	if c != nil && c.jsonc {
		if backup, err = backupComments(path); err != nil {
			return "", err
		}
	}
	return backup, writeJSONAtomic(path, cfg)
}

// backupComments copies the config at path, byte for byte, when it has
// comments. The copy goes next to the real file (path may be a symlink) and
// keeps its mode, since a config can hold secrets.
func backupComments(path string) (string, error) {
	path = resolveTargetPath(path)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	if _, found := stripComments(data); !found {
		return "", nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", path, err)
	}
	backup, err := writeBackup(path, data, fi.Mode().Perm())
	if err != nil {
		return "", fmt.Errorf("%s has comments that would be lost, and saving a copy of it failed, so it was not changed: %w", path, err)
	}
	return backup, nil
}

// writeBackup saves data as path.bak, or path.bak.2, .3, ... when there are
// older copies. An older copy is never overwritten; one with the same content
// is used as it is.
func writeBackup(path string, data []byte, mode fs.FileMode) (string, error) {
	for n := 1; ; n++ {
		name := path + ".bak"
		if n > 1 {
			name = fmt.Sprintf("%s.%d", name, n)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			if fi, err := os.Lstat(name); err == nil && fi.Mode().IsRegular() {
				if old, err := os.ReadFile(name); err == nil && bytes.Equal(old, data) {
					return name, nil
				}
			}
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Chmod(name, mode)
		}
		if err != nil {
			_ = os.Remove(name)
			return "", err
		}
		return name, nil
	}
}

// backupNote tells where writeClientConfig saved the original, if it did.
func (u *UI) backupNote(c *Client, backup string) {
	if backup != "" {
		u.Printf("  Comments in the %s config can't be kept. The original is saved as:\n    %s\n", c.Name, backup)
	}
}

// readClientConfig reads a client's config, accepting JSONC when the client
// supports it.
func readClientConfig(c *Client, path string) (map[string]any, error) {
	return readConfigAs(path, c != nil && c.jsonc)
}

// readConfig parses a JSON config file. A missing or empty file gives an empty map.
func readConfig(path string) (map[string]any, error) {
	return readConfigAs(path, false)
}

func readConfigAs(path string, jsonc bool) (map[string]any, error) {
	cfg := map[string]any{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if jsonc {
			data = stripJSONC(data)
		}
		if len(bytes.TrimSpace(data)) > 0 {
			if err := json.Unmarshal(data, &cfg); err != nil {
				return nil, fmt.Errorf("could not parse %s: %w", path, err)
			}
		}
	case errors.Is(err, fs.ErrNotExist):
	default:
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if cfg == nil { // file contained "null"
		cfg = map[string]any{}
	}
	return cfg, nil
}

// stripJSONC removes // and /* */ comments and trailing commas so JSONC can
// be read by encoding/json. String literals are kept as they are.
func stripJSONC(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	noComments, _ := stripComments(data)
	return stripTrailingCommas(noComments)
}

// stripComments removes // and /* */ comments outside strings. found reports
// whether there were any.
func stripComments(data []byte) (noComments []byte, found bool) {
	noComments = make([]byte, 0, len(data))
	inString, escaped := false, false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if inString {
			noComments = append(noComments, b)
			switch {
			case escaped:
				escaped = false
			case b == '\\':
				escaped = true
			case b == '"':
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			noComments = append(noComments, b)
			continue
		}
		if b == '/' && i+1 < len(data) && data[i+1] == '/' {
			found = true
			i += 2
			for i < len(data) && data[i] != '\n' {
				i++
			}
			if i < len(data) {
				noComments = append(noComments, '\n')
			}
			continue
		}
		if b == '/' && i+1 < len(data) && data[i+1] == '*' {
			found = true
			i += 2
			for i+1 < len(data) && !(data[i] == '*' && data[i+1] == '/') {
				if data[i] == '\n' {
					noComments = append(noComments, '\n')
				}
				i++
			}
			if i+1 >= len(data) {
				// Unterminated comment: leave markers for the parser to reject.
				noComments = append(noComments, '/', '*')
				break
			}
			i++ // skip the '/'
			continue
		}
		noComments = append(noComments, b)
	}
	return noComments, found
}

// stripTrailingCommas removes commas followed only by whitespace before }
// or ]. Comments must be gone already.
func stripTrailingCommas(noComments []byte) []byte {
	out := make([]byte, 0, len(noComments))
	inString, escaped := false, false
	for i := 0; i < len(noComments); i++ {
		b := noComments[i]
		if inString {
			out = append(out, b)
			switch {
			case escaped:
				escaped = false
			case b == '\\':
				escaped = true
			case b == '"':
				inString = false
			}
			continue
		}
		if b == '"' {
			inString = true
			out = append(out, b)
			continue
		}
		if b == ',' {
			j := i + 1
			for j < len(noComments) && (noComments[j] == ' ' || noComments[j] == '	' || noComments[j] == '\n' || noComments[j] == '\r') {
				j++
			}
			if j < len(noComments) && (noComments[j] == '}' || noComments[j] == ']') {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

// resolveTargetPath resolves symlinks on path, including a dangling symlink
// whose target file does not exist yet so writeJSONAtomic creates the target
// instead of replacing the symlink.
func resolveTargetPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		if target, err := os.Readlink(path); err == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(path), target)
			}
			if parent, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
				return filepath.Join(parent, filepath.Base(target))
			}
			return target
		}
	}
	return path
}

func renameWithRetry(src, dst string) error {
	err := os.Rename(src, dst)
	if err == nil || runtime.GOOS != "windows" {
		return err
	}
	for range 4 {
		time.Sleep(40 * time.Millisecond)
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
	}
	return err
}

// writeJSONAtomic writes v as indented JSON via a temp file + rename, so a
// crash never leaves a half-written client config. Keeps existing file mode
// and writes through symlinks.
func writeJSONAtomic(path string, v any) error {
	return writeJSONAtomicMode(path, v, true)
}

// writeJSONAtomicNoFollow is writeJSONAtomic without following symlinks.
func writeJSONAtomicNoFollow(path string, v any) error {
	return writeJSONAtomicMode(path, v, false)
}

func writeJSONAtomicMode(path string, v any, follow bool) error {
	if follow {
		path = resolveTargetPath(path)
	} else if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s must not be a symlink", path)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}

	mode := fs.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".mcp-add-*.tmp")
	if err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename

	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	if err := renameWithRetry(tmpName, path); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
