package mcpadd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const commentedConfig = `// my notes
{
  "theme": "system", // keep
  "mcp": {"servers": {}},
}
`

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// realTempDir is t.TempDir with symlinks and Windows short names resolved,
// the way backup paths are reported.
func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func backupsIn(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, "*.bak*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStripCommentsReportsComments(t *testing.T) {
	for in, want := range map[string]bool{
		`{"a": 1}`:                            false,
		`{"a": 1,}`:                           false,
		`{"url": "https://example.com/a//b"}`: false,
		`{"a": "/* no */", "b": "\" // no"}`:  false,
		"{} // yes":                           true,
		`{/* yes */"a": 1}`:                   true,
	} {
		if _, got := stripComments([]byte(in)); got != want {
			t.Errorf("stripComments(%s) found = %v, want %v", in, got, want)
		}
	}
}

func TestBackupOnlyWhenCommentsWouldBeLost(t *testing.T) {
	for _, c := range []struct {
		name, content string
		client        *Client
		want          bool
	}{
		{"comments", commentedConfig, OpenCode, true},
		{"trailing comma", `{"mcp": {"servers": {},},}`, OpenCode, false},
		{"slashes in a string", `{"u": "https://example.com//a"}`, OpenCode, false},
		{"missing file", "", OpenCode, false},
	} {
		dir := realTempDir(t)
		path := filepath.Join(dir, "opencode.json")
		if c.content != "" {
			writeFile(t, path, c.content)
		}
		backup, err := writeClientConfig(c.client, path, map[string]any{"new": true})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if readJSON(t, path)["new"] != true {
			t.Errorf("%s: config not written", c.name)
		}
		if (backup != "") != c.want || (len(backupsIn(t, dir)) > 0) != c.want {
			t.Errorf("%s: backup = %q, files %v, want one: %v", c.name, backup, backupsIn(t, dir), c.want)
		}
		if c.want && (backup != path+".bak" || readText(t, backup) != c.content) {
			t.Errorf("%s: backup %q differs from the original", c.name, backup)
		}
	}
}

func TestBackupNeverOverwritesAnOlderCopy(t *testing.T) {
	path := filepath.Join(realTempDir(t), "opencode.jsonc")
	write := func(content string) string {
		t.Helper()
		writeFile(t, path, content)
		b, err := writeClientConfig(OpenCode, path, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	writeFile(t, path+".bak", "the user's own copy")
	if b := write("{} // one"); b != path+".bak.2" {
		t.Errorf("first: %q", b)
	}
	if b := write("{} // two"); b != path+".bak.3" {
		t.Errorf("second: %q", b)
	}
	if b := write("{} // one"); b != path+".bak.2" {
		t.Errorf("same content again: %q, want the copy that has it", b)
	}
	if got := readText(t, path+".bak"); got != "the user's own copy" {
		t.Errorf(".bak was changed: %q", got)
	}
}

func TestBackupKeepsMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix file modes")
	}
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	writeFile(t, path, commentedConfig)
	for _, mode := range []os.FileMode{0o600, 0o664} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, commentedConfig)
		_ = os.Remove(path + ".bak")
		b, err := writeClientConfig(OpenCode, path, map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(b); err != nil || fi.Mode().Perm() != mode {
			t.Errorf("backup mode %v %v, want %v", fi.Mode().Perm(), err, mode)
		}
	}
}

func TestBackupGoesNextToTheRealFile(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "opencode.jsonc")
	link := filepath.Join(dir, "config", "opencode.jsonc")
	mkdir(t, filepath.Dir(real))
	mkdir(t, filepath.Dir(link))
	writeFile(t, real, commentedConfig)
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if _, err := writeClientConfig(OpenCode, link, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if readText(t, real+".bak") != commentedConfig {
		t.Error("backup differs from the original")
	}
	if b := backupsIn(t, filepath.Dir(link)); len(b) > 0 {
		t.Errorf("backup next to the symlink: %v", b)
	}
}

func TestConfigIsLeftAloneWhenBackupFails(t *testing.T) {
	// A name that is just short enough for the config and too long with .bak
	// makes only the backup fail, on every system.
	dir := t.TempDir()
	path := filepath.Join(dir, strings.Repeat("x", 250)+".json")
	if err := os.WriteFile(path, []byte(commentedConfig), 0o644); err != nil {
		t.Skipf("can't make a file with a long name: %v", err)
	}
	b, err := writeClientConfig(OpenCode, path, map[string]any{"new": true})
	if err == nil || b != "" || !strings.Contains(err.Error(), "was not changed") {
		t.Errorf("got %q, %v", b, err)
	}
	if got := readText(t, path); got != commentedConfig {
		t.Errorf("config was changed:\n%s", got)
	}
}

// Every command that writes an app's config saves the original and says so.
func TestCommandsBackUpComments(t *testing.T) {
	addComment := func(t *testing.T, path string) string {
		t.Helper()
		text := "// my notes\n" + readText(t, path)
		writeFile(t, path, text)
		return text
	}
	check := func(t *testing.T, f openCodeFixture, original, output string) {
		t.Helper()
		backup := resolveTargetPath(f.cfg) + ".bak"
		if got := readText(t, backup); got != original {
			t.Errorf("backup differs from the original:\n%s", got)
		}
		if n := strings.Count(output, backup); n != 1 {
			t.Errorf("backup named %d times, want once:\n%s", n, output)
		}
		readJSON(t, f.cfg) // plain JSON again
	}

	t.Run("add", func(t *testing.T) {
		f := newOpenCodeFixture(t)
		original := addComment(t, f.cfg)
		check(t, f, original, f.add(t, "", Options{}))
	})
	t.Run("remove", func(t *testing.T) {
		f := newOpenCodeFixture(t)
		f.add(t, "", Options{})
		original := addComment(t, f.cfg)
		var out strings.Builder
		if err := Remove(Options{Dir: f.repo}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
			t.Fatal(err)
		}
		check(t, f, original, out.String())
	})
	t.Run("status cleanup", func(t *testing.T) {
		f := newOpenCodeFixture(t)
		f.add(t, "", Options{})
		if err := os.RemoveAll(f.repo); err != nil {
			t.Fatal(err)
		}
		original := addComment(t, f.cfg)
		var out strings.Builder
		if err := Status(Options{Dir: f.home}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
			t.Fatal(err)
		}
		check(t, f, original, out.String())
	})
	t.Run("status moved binary", func(t *testing.T) {
		f := newOpenCodeFixture(t)
		f.add(t, "", Options{})
		if err := os.Remove(f.exe); err != nil {
			t.Fatal(err)
		}
		fakeExe(t)
		original := addComment(t, f.cfg)
		var out strings.Builder
		if err := Status(Options{Dir: f.repo}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
			t.Fatal(err)
		}
		check(t, f, original, out.String())
	})
	t.Run("status without changes", func(t *testing.T) {
		f := newOpenCodeFixture(t)
		f.add(t, "", Options{})
		original := addComment(t, f.cfg)
		if err := Status(Options{Dir: f.repo}, testUI("")); err != nil {
			t.Fatal(err)
		}
		if readText(t, f.cfg) != original || len(backupsIn(t, filepath.Dir(f.cfg))) > 0 {
			t.Error("status touched the config without being asked to")
		}
	})
}
