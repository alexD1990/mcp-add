package mcpadd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testUI(input string) *UI { return NewUI(strings.NewReader(input), io.Discard, false) }

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

var entry = map[string]any{"command": "python", "args": []string{"/x/.mcp/server.py"}}

func TestServerPyToolSets(t *testing.T) {
	cases := []struct {
		name    string
		tmpl    Template
		want    []string
		notWant []string
	}{
		{"read-only", Template{},
			[]string{"def read_file(", "def list_directory(", "def search_content("},
			[]string{"import subprocess", "def write_file(", "def edit_file(", "def git_commit(", "def go_build("}},
		{"write", Template{Write: true},
			[]string{"import subprocess", "def write_file(", "def edit_file(", "def git_status(", "def git_commit(", "def read_file("},
			[]string{"def go_build("}},
		{"write+go", Template{Write: true, Go: true},
			[]string{"def write_file(", "def go_build(", "def go_test("}, nil},
		{"go without write is ignored", Template{Go: true},
			nil, []string{"def go_build(", "def write_file("}},
	}
	for _, c := range cases {
		got := ServerPy("/x", "demo", c.tmpl)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: missing %q", c.name, w)
			}
		}
		for _, w := range c.notWant {
			if strings.Contains(got, w) {
				t.Errorf("%s: unexpected %q", c.name, w)
			}
		}
		if HasWriteTools(got) != c.tmpl.Write {
			t.Errorf("%s: HasWriteTools mismatch", c.name)
		}
	}
}

// TestServerPyCompiles checks every variant is valid Python (skipped without python3).
func TestServerPyCompiles(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not found")
	}
	for _, tmpl := range []Template{{}, {Write: true}, {Write: true, Go: true}} {
		path := filepath.Join(t.TempDir(), "server.py")
		writeFile(t, path, ServerPy("/x", "demo", tmpl))
		out, err := exec.Command(python, "-c",
			"import ast,sys; ast.parse(open(sys.argv[1]).read())", path).CombinedOutput()
		if err != nil {
			t.Errorf("%+v: invalid Python: %s", tmpl, out)
		}
	}
}

func TestServerPyQuoting(t *testing.T) {
	got := ServerPy(`C:\Users\a"b`, "demo", Template{})
	if !strings.Contains(got, `BASE_DIR = Path("C:\\Users\\a\"b").resolve()`) {
		t.Errorf("BASE_DIR not quoted correctly:\n%s", got)
	}
	if !strings.Contains(got, `mcp = FastMCP("demo")`) {
		t.Error("server name missing")
	}
	if strings.Contains(got, "__BASE_DIR__") || strings.Contains(got, "__NAME__") {
		t.Error("placeholder left in output")
	}
}

func TestRegisterCreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "mcp.json")
	if err := testUI("").RegisterServer(Antigravity, path, "demo", entry); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, path)
	if _, ok := cfg["mcpServers"].(map[string]any)["demo"]; !ok {
		t.Fatalf("entry missing: %v", cfg)
	}
}

func TestRegisterPreservesOtherContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"theme":"dark","mcpServers":{"other":{"command":"npx"}}}`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", entry); err != nil {
		t.Fatal(err)
	}
	cfg := readJSON(t, path)
	servers := cfg["mcpServers"].(map[string]any)
	if cfg["theme"] != "dark" || servers["other"] == nil || servers["demo"] == nil {
		t.Fatalf("unexpected config: %v", cfg)
	}
	// Windows has no Unix permission bits to keep.
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode changed to %v", fi.Mode().Perm())
	}
}

func TestRegisterOverwritePrompt(t *testing.T) {
	const orig = `{"mcpServers":{"demo":{"command":"old"}}}`
	cases := []struct {
		input   string
		aborted bool
	}{
		{"n\n", true},
		{"", true}, // EOF / non-interactive must not overwrite
		{"\n", true},
		{"y\n", false},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), "c.json")
		writeFile(t, path, orig)
		err := testUI(c.input).RegisterServer(ClaudeDesktop, path, "demo", entry)
		if c.aborted {
			if !errors.Is(err, ErrAborted) {
				t.Errorf("input %q: want ErrAborted, got %v", c.input, err)
			}
			if data, _ := os.ReadFile(path); string(data) != orig {
				t.Errorf("input %q: file changed", c.input)
			}
			continue
		}
		if err != nil {
			t.Fatalf("input %q: %v", c.input, err)
		}
		demo := readJSON(t, path)["mcpServers"].(map[string]any)["demo"].(map[string]any)
		if demo["command"] != "python" {
			t.Errorf("input %q: entry not overwritten: %v", c.input, demo)
		}
	}
}

func TestRegisterYesSkipsPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"mcpServers":{"demo":{"command":"old"}}}`)
	u := NewUI(strings.NewReader(""), io.Discard, true)
	if err := u.RegisterServer(ClaudeDesktop, path, "demo", entry); err != nil {
		t.Fatal(err)
	}
}

func TestRegisterRejectsNonObjectRoot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{"mcpServers":[]}`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", entry); err == nil {
		t.Fatal("expected error for non-object mcpServers")
	}
}

func TestRegisterRejectsInvalidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	writeFile(t, path, `{ // comment`)
	if err := testUI("").RegisterServer(ClaudeDesktop, path, "demo", entry); err == nil {
		t.Fatal("expected parse error")
	}
	if data, _ := os.ReadFile(path); string(data) != `{ // comment` {
		t.Error("invalid file was modified")
	}
}
