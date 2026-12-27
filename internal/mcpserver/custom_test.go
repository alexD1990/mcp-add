package mcpserver

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func toolsJSON(tools ...string) string {
	return `{"version": 1, "tools": [` + strings.Join(tools, ",") + `]}`
}

func TestParseCustomToolsValid(t *testing.T) {
	tools, err := ParseCustomTools([]byte("\xEF\xBB\xBF" + toolsJSON(
		`{"name": "lint", "description": " Kjør ESLint på prosjektet. ", "command": ["npm", "run", "lint"], "timeout": 1800}`,
		`{"name": "dbt_run2", "description": "x", "command": ["dbt", ""]}`)))
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools[0].Name != "lint" || tools[0].Description != "Kjør ESLint på prosjektet." ||
		strings.Join(tools[0].Command, "|") != "npm|run|lint" || tools[0].Timeout != 30*time.Minute ||
		tools[1].Timeout != 2*time.Minute || len(tools[1].Command) != 2 {
		t.Errorf("%+v", tools)
	}
	for _, empty := range []string{`{"version":1,"tools":[]}`, `{"version":1}`} {
		if tools, err := ParseCustomTools([]byte(empty)); err != nil || len(tools) != 0 {
			t.Errorf("%s: %v %v", empty, tools, err)
		}
	}
}

func TestParseCustomToolsInvalid(t *testing.T) {
	tool := func(name, description, command, more string) string {
		return toolsJSON(fmt.Sprintf(`{"name": %q, "description": %q, "command": %s%s}`, name, description, command, more))
	}
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf(`{"name": "t%d", "description": "x", "command": ["x"]}`, i)
	}
	for _, c := range []struct{ name, in, want string }{
		{"empty file", "", "ends too early"},
		{"cut off", `{"version": 1, "tools": [`, "not valid JSON"},
		{"comma", "{\n\"version\": 1,\n}", "line 3"},
		{"more after it", toolsJSON() + `{}`, "after the end"},
		{"not UTF-8", "{\"version\": 1, \"x\": \"\xff\"}", "UTF-8"},
		{"no version", `{"tools": []}`, `"version" must be 1`},
		{"newer version", `{"version": 2, "tools": []}`, `"version" must be 1`},
		{"unknown field", `{"version": 1, "tool": []}`, `unknown field "tool"`},
		{"unknown field in tool", tool("lint", "x", `["x"]`, `, "shell": true`), `tool 1 ("lint"): unknown field "shell"`},
		{"too many", toolsJSON(many...), "at most 20"},
		{"no name", tool("", "x", `["x"]`, ""), `tool 1: "name" is missing`},
		{"capital", tool("Lint", "x", `["x"]`, ""), `"name" must be`},
		{"dash", tool("my-lint", "x", `["x"]`, ""), `"name" must be`},
		{"digit first", tool("1lint", "x", `["x"]`, ""), `"name" must be`},
		{"long name", tool(strings.Repeat("a", 41), "x", `["x"]`, ""), `"name" must be`},
		{"line break in name", tool("lint\n", "x", `["x"]`, ""), `"name" must be`},
		{"built in", tool("read_file", "x", `["x"]`, ""), "built-in tool"},
		{"built in but off", tool("go_test", "x", `["x"]`, ""), "built-in tool"},
		{"twice", toolsJSON(many[0], many[0]), `tool 2 ("t0"): "name" is used twice`},
		{"no description", tool("lint", "  ", `["x"]`, ""), `"description" is missing`},
		{"long description", tool("lint", strings.Repeat("æ", 501), `["x"]`, ""), "over 500"},
		{"escape in description", toolsJSON(`{"name": "lint", "description": "a\u001b[2Jb", "command": ["x"]}`), "control character"},
		{"no command", tool("lint", "x", `[]`, ""), `"command" must be a list`},
		{"empty program", tool("lint", "x", `[" "]`, ""), `"command" must be a list`},
		{"command as text", tool("lint", "x", `"npm run lint"`, ""), "command"},
		{"home", tool("lint", "x", `["~/bin/lint"]`, ""), "can't start with ~"},
		{"NUL in command", tool("lint", "x", `["x", "a\u0000b"]`, ""), "control character"},
		{"line break in command", tool("lint", "x", `["x", "a\nb"]`, ""), "control character"},
		{"timeout 0", tool("lint", "x", `["x"]`, `, "timeout": 0`), `"timeout" must be 1-1800`},
		{"timeout too long", tool("lint", "x", `["x"]`, `, "timeout": 1801`), `"timeout" must be 1-1800`},
		{"timeout as text", tool("lint", "x", `["x"]`, `, "timeout": "60"`), "timeout"},
	} {
		tools, err := ParseCustomTools([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) || tools != nil {
			t.Errorf("%s: %v, %v; want error with %q", c.name, tools, err, c.want)
		}
	}
	if tools, err := ParseCustomTools([]byte(toolsJSON(many[:20]...))); err != nil || len(tools) != 20 {
		t.Errorf("20 tools: %v", err)
	}
}

func TestBatchProblem(t *testing.T) {
	for _, c := range []struct {
		path string
		args []string
		ok   bool
	}{
		{`C:\x\npm.cmd`, []string{"run", "lint", "--fix=a b", "æ"}, true},
		{`C:\x\npm.cmd`, []string{"run", "a&calc"}, false},
		{`C:\x\npm.CMD`, []string{"%PATH%"}, false},
		{`C:\x\a.bat`, []string{`a"b`}, false},
		{`C:\x\a.bat. `, []string{`a|b`}, false},
		{`C:\x\a.bat`, []string{"a\rb"}, false},
		{`C:\x\a.bat`, []string{"a\nb"}, false},
		{`C:\x\a.bat`, []string{"a^b"}, false},
		{`C:\x\a.bat`, []string{"a>b"}, false},
		{`C:\x\a.bat`, []string{"a!b"}, false},
		{`C:\x\a.exe`, []string{"a&b", "%PATH%"}, true},
	} {
		if got := batchProblem(c.path, c.args); (got == "") != c.ok {
			t.Errorf("%s %q: %q", c.path, c.args, got)
		}
	}
}

// startCustom starts a server for a new folder with only custom tools.
func startCustom(t *testing.T, files map[string]string, tools ...CustomTool) (*client, string) {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return start(t, dir, nil, func(s *Server) { s.AddCustom(tools) }), dir
}

func customTool(command ...string) CustomTool {
	return CustomTool{Name: "mine", Description: "Mine.", Command: command, Timeout: time.Minute}
}

// Arguments reach the program exactly as written: there is no shell.
func TestCustomToolHasNoShell(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	args := []string{"a b", "&& echo hacked", "$HOME", "%PATH%", "*", "'q\"", "; ls", "æ"}
	c, dir := startCustom(t, map[string]string{"x.txt": ""},
		customTool(append([]string{os.Args[0], "-test.run=^TestHelperProcess$", "--", "args"}, args...)...))
	text, isErr := c.call("mine", map[string]any{})
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf("%q in %q", args, real); isErr || text != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
}

func TestCustomToolPrograms(t *testing.T) {
	home := cleanMachine(t)
	// Outside PATH, in a folder only we look in.
	extra := filepath.Join(home, ".volta", "bin")
	if runtime.GOOS == "windows" {
		extra = filepath.Join(home, "AppData", "Roaming", "npm")
	}
	fakeProgram(t, extra, "mylint", "found", "0")
	c, _ := startCustom(t, nil, customTool("mylint", "--all"))
	if text, isErr := c.call("mine", nil); isErr || !strings.HasPrefix(text, "found --all ") {
		t.Errorf("outside PATH: %q %v", text, isErr)
	}

	// A path is relative to the project, wherever the server was started.
	script := "./scripts/check"
	c, dir := startCustom(t, nil, customTool(script, "x"))
	fakeProgram(t, filepath.Join(dir, "scripts"), "check", "from the project", "2")
	if text, _ := c.call("mine", nil); !strings.HasPrefix(text, "exit code 2\nfrom the project x ") {
		t.Errorf("relative path: %q", text)
	}

	// Not there: an error when it is run, and a hint before that.
	c, dir = startCustom(t, nil, customTool("npm run lint"))
	if text, isErr := c.call("mine", nil); !isErr || !strings.Contains(text, "command not found: npm run lint") {
		t.Errorf("missing: %q %v", text, isErr)
	}
	if _, w := CheckCustomCommand(dir, customTool("npm run lint")); !strings.Contains(w, `["npm", "run", "lint"]`) {
		t.Errorf("hint: %q", w)
	}
}

func TestCustomToolBatchFileOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("batch files")
	}
	cleanMachine(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	fakeProgram(t, bin, "mylint", "ran", "0")
	c, dir := startCustom(t, nil, customTool("mylint", "x&echo hacked"))
	if text, isErr := c.call("mine", nil); !isErr || !strings.Contains(text, "batch file") {
		t.Errorf("%q %v", text, isErr)
	}
	if p, _ := CheckCustomCommand(dir, customTool("mylint", "%PATH%")); p == "" {
		t.Error("not refused before approval")
	}
}

func TestCustomToolTimeoutStopsChildren(t *testing.T) {
	addr := filepath.Join(t.TempDir(), "child.addr")
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	t.Setenv("GO_HELPER_ADDR", addr)
	tool := customTool(os.Args[0], "-test.run=^TestHelperProcess$", "--", "parent")
	tool.Timeout = 2 * time.Second
	c, _ := startCustom(t, nil, tool)
	if text, isErr := c.call("mine", nil); !isErr || !strings.Contains(text, "timed out after 2s") {
		t.Fatalf("%q %v", text, isErr)
	}
	assertChildGone(t, addr)
}

func TestCustomToolIsListedAndTakesNoArguments(t *testing.T) {
	c, _ := startCustom(t, nil, customTool("x"))
	if got := c.srv.ToolNames(); len(got) != 1 || got[0] != "mine" {
		t.Errorf("tools: %v", got)
	}
	if s := fmt.Sprint(c.srv.tools[0].schema()); s != "map[properties:map[] type:object]" {
		t.Errorf("schema: %s", s)
	}
	for _, g := range Groups {
		if g == CustomGroup {
			t.Error("custom must not be a group that config.json can turn on")
		}
	}
}
