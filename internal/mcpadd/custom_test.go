package mcpadd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const lintTools = `{"version": 1, "tools": [{"name": "lint", "description": "Run the linter.", "command": ["mylint", "--fix", "a b"]}]}`

// customFixture is a folder set up with mcp add, in a home folder of its own.
type customFixture struct {
	addFixture
	file, approvals string
}

func newCustomFixture(t *testing.T) customFixture {
	t.Helper()
	f := customFixture{addFixture: newAddFixture(t)}
	f.add(t, "", Options{Client: "claude"})
	f.file = customFile(f.repo)
	f.approvals = filepath.Join(f.home, ".mcp-add", "approvals.json")
	return f
}

func runCustom(dir, input string) (string, error) {
	var out strings.Builder
	err := Custom(Options{Dir: dir}, NewUI(strings.NewReader(input), &out, false))
	return out.String(), err
}

func (f customFixture) custom(t *testing.T, input string) string {
	t.Helper()
	out, err := runCustom(f.repo, input)
	if err != nil {
		t.Fatalf("mcp custom: %v\n%s", err, out)
	}
	return out
}

// served are the names of the custom tools that mcp serve would offer.
func served(dir string) string {
	tools, _ := ApprovedCustomTools(dir)
	var names []string
	for _, t := range tools {
		names = append(names, t.Name)
	}
	return strings.Join(names, ",")
}

func (f customFixture) wantServed(t *testing.T, when, want string) {
	t.Helper()
	if got := served(f.repo); got != want {
		t.Errorf("%s: serves %q, want %q", when, got, want)
	}
}

func TestCustomFlow(t *testing.T) {
	f := newCustomFixture(t)
	config := readText(t, localConfig(f.repo))

	out := f.custom(t, "")
	if !strings.Contains(out, "Created "+f.file) || !strings.Contains(out, `"command": ["npm", "run", "lint"]`) {
		t.Errorf("first run:\n%s", out)
	}
	if got := readText(t, f.file); got != emptyCustom {
		t.Errorf("new file: %q", got)
	}
	if out := f.custom(t, "y\n"); !strings.Contains(out, "No tools yet") || strings.Contains(out, "Approve?") {
		t.Errorf("empty list:\n%s", out)
	}
	f.wantServed(t, "empty list", "")

	writeFile(t, f.file, lintTools)
	f.wantServed(t, "before approval", "")
	for _, no := range []string{"", "\n", "n\n"} {
		out = f.custom(t, no)
		for _, want := range []string{`mylint --fix "a b"`, `"Run the linter."`, "120 s", "was not found", "rights", "Not approved"} {
			if !strings.Contains(out, want) {
				t.Errorf("answer %q: output missing %q:\n%s", no, want, out)
			}
		}
		f.wantServed(t, "after no", "")
	}

	if out := f.custom(t, "y\n"); !strings.Contains(out, "Approved.") || !strings.Contains(out, "- Restart Claude Desktop\n") || strings.Contains(out, "OpenCode") {
		t.Errorf("approving:\n%s", out)
	}
	f.wantServed(t, "approved", "lint")
	if out := f.custom(t, ""); !strings.Contains(out, "Already approved") || strings.Contains(out, "Approve?") {
		t.Errorf("again:\n%s", out)
	}
	if got := readText(t, localConfig(f.repo)); got != config {
		t.Errorf("config.json was changed:\n%s", got)
	}

	// One changed byte, even one that means nothing, turns them off.
	writeFile(t, f.file, lintTools+"\n")
	f.wantServed(t, "changed", "")
	if _, problem := ApprovedCustomTools(f.repo); problem != notApproved {
		t.Errorf("problem = %q", problem)
	}
	writeFile(t, f.file, lintTools)
	f.wantServed(t, "changed back", "lint")
}

// --yes must not approve anything.
func TestCustomIgnoresYes(t *testing.T) {
	f := newCustomFixture(t)
	writeFile(t, f.file, lintTools)
	if err := Custom(Options{Dir: f.repo}, NewUI(strings.NewReader(""), &strings.Builder{}, true)); err != nil {
		t.Fatal(err)
	}
	f.wantServed(t, "--yes", "")
}

func TestCustomNewApprovalReplacesOld(t *testing.T) {
	f := newCustomFixture(t)
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	other := strings.ReplaceAll(lintTools, "lint", "other")
	writeFile(t, f.file, other)
	f.custom(t, "y\n")
	f.wantServed(t, "new", "other")
	writeFile(t, f.file, lintTools)
	f.wantServed(t, "old content back", "")
}

// Emptying or deleting the file and running mcp custom takes the approval
// back, so an old file from git isn't approved.
func TestCustomEmptyOrMissingForgetsApproval(t *testing.T) {
	for name, clear := range map[string]func(t *testing.T, path string){
		"emptied": func(t *testing.T, path string) { writeFile(t, path, emptyCustom) },
		"deleted": func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		f := newCustomFixture(t)
		writeFile(t, f.file, lintTools)
		f.custom(t, "y\n")
		clear(t, f.file)
		f.custom(t, "")
		writeFile(t, f.file, lintTools)
		f.wantServed(t, name, "")
	}
}

func TestCustomRefusals(t *testing.T) {
	f := newCustomFixture(t)
	refuse := func(name, dir, want string) {
		t.Helper()
		if _, err := runCustom(dir, "y\n"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want error with %q", name, err, want)
		}
		if got := served(dir); got != "" {
			t.Errorf("%s: serves %q", name, got)
		}
	}
	bare := filepath.Join(f.home, "bare")
	mkdir(t, bare)
	refuse("not set up", bare, "Run mcp add there first")
	if fileExists(customFile(bare)) {
		t.Error("made a file in a folder that isn't set up")
	}
	refuse("home folder", f.home, "home folder")

	python := filepath.Join(f.home, "python")
	mkdir(t, mcpDir(python))
	writeFile(t, localScript(python), legacyPy([]string{"read"}))
	refuse("Python server", python, "Run mcp add there first to switch")

	writeFile(t, f.file, `{"version": 1, "tools": [{"name": "Lint"}]}`)
	refuse("invalid", f.repo, `tool 1 ("Lint")`)
	writeFile(t, f.file, lintTools+strings.Repeat(" ", maxCustomFile))
	refuse("too big", f.repo, "over 1 MiB")

	target := filepath.Join(f.home, "elsewhere.json")
	writeFile(t, target, lintTools)
	if err := os.Remove(f.file); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(target, f.file) == nil {
		refuse("symlink", f.repo, "not a regular file")
	}
}

// A project can't bring its own approval, or let the AI write one.
func TestCustomApprovalCantComeFromTheProject(t *testing.T) {
	f := newCustomFixture(t)
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	approved := readText(t, f.approvals)

	// No home folder: ".mcp-add" must not be looked for in the current one.
	mkdir(t, filepath.Join(f.repo, ".mcp-add"))
	writeFile(t, filepath.Join(f.repo, ".mcp-add", "approvals.json"), approved)
	t.Chdir(f.repo)
	for _, home := range []string{"", ".", "relative"} {
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		f.wantServed(t, "home "+home, "")
		if _, err := runCustom(f.repo, "y\n"); err == nil {
			t.Errorf("home %q: approved", home)
		}
	}

	// mcp's settings inside the project, straight or through a symlink.
	inside := filepath.Join(f.repo, "home")
	mkdir(t, filepath.Join(inside, ".mcp-add"))
	writeFile(t, filepath.Join(inside, ".mcp-add", "approvals.json"), approved)
	t.Setenv("HOME", inside)
	t.Setenv("USERPROFILE", inside)
	f.wantServed(t, "home in the project", "")

	outside := t.TempDir()
	if os.Symlink(filepath.Join(inside, ".mcp-add"), filepath.Join(outside, ".mcp-add")) == nil {
		t.Setenv("HOME", outside)
		t.Setenv("USERPROFILE", outside)
		f.wantServed(t, "settings linked into the project", "")
	}
}

func TestCustomProjectsAreSeparate(t *testing.T) {
	f := newCustomFixture(t)
	second := filepath.Join(f.home, "projects", "second")
	mkdir(t, second)
	f.add(t, "", Options{Dir: second, Client: "claude"})
	for _, d := range []string{f.repo, second} {
		writeFile(t, customFile(d), lintTools)
	}
	f.custom(t, "y\n")
	if got := served(second); got != "" {
		t.Errorf("the other project serves %q", got)
	}
	if _, err := runCustom(second, "y\n"); err != nil {
		t.Fatal(err)
	}
	if served(second) != "lint" || served(f.repo) != "lint" {
		t.Errorf("both approved: %q %q", served(second), served(f.repo))
	}

	// The same project through a symlink is the same project.
	link := filepath.Join(f.home, "link")
	if err := os.Symlink(f.repo, link); err != nil {
		t.Skipf("symlinks not available: %v", err)
	}
	if got := served(link); got != "lint" {
		t.Errorf("through a symlink: %q", got)
	}
	writeFile(t, f.file, emptyCustom)
	if _, err := runCustom(link, ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.file, lintTools)
	f.wantServed(t, "taken back through the symlink", "")
	if got := served(second); got != "lint" {
		t.Errorf("the other project lost its approval")
	}
}

func TestCustomBrokenApprovalsFile(t *testing.T) {
	f := newCustomFixture(t)
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	writeFile(t, f.approvals, `{"approved":`)
	f.wantServed(t, "broken", "")
	if _, err := runCustom(f.repo, "y\n"); err == nil || !strings.Contains(err.Error(), "approvals.json") {
		t.Errorf("error: %v", err)
	}
	if got := readText(t, f.approvals); got != `{"approved":` {
		t.Errorf("overwritten: %s", got)
	}
}

// Nothing in the file can change how the terminal shows it.
func TestShowCommand(t *testing.T) {
	for want, command := range map[string][]string{
		"npm run lint":            {"npm", "run", "lint"},
		`echo "a b" "&&" "" "\""`: {"echo", "a b", "&&", "", `"`},
		`x "\u202eabc" "æ"`:       {"x", "\u202eabc", "æ"},
		`"\x1b[2J"`:               {"\x1b[2J"},
	} {
		if got := showCommand(command); got != want {
			t.Errorf("%q: %s, want %s", command, got, want)
		}
	}
}

func TestAddLeavesCustomToolsOff(t *testing.T) {
	// A cloned repo that comes with a tools.json.
	f := newAddFixture(t)
	mkdir(t, mcpDir(f.repo))
	writeFile(t, customFile(f.repo), lintTools)
	for _, write := range []bool{false, true} {
		out := f.add(t, "y\ny\ny\n", Options{Client: "claude", Write: write})
		if !strings.Contains(out, "mcp custom") || !strings.Contains(out, "off until") {
			t.Errorf("write %v: not told about it:\n%s", write, out)
		}
		if got := served(f.repo); got != "" {
			t.Errorf("write %v: serves %q", write, got)
		}
	}
	if got := readText(t, customFile(f.repo)); got != lintTools {
		t.Errorf("tools.json changed: %s", got)
	}
}

func TestStatusShowsCustomTools(t *testing.T) {
	f := newCustomFixture(t)
	status := func() string {
		t.Helper()
		var out strings.Builder
		if err := Status(Options{Dir: f.repo, Verbose: true}, NewUI(strings.NewReader(""), &out, false)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := status(); strings.Contains(out, "custom") {
		t.Errorf("no tools.json:\n%s", out)
	}
	writeFile(t, f.file, lintTools)
	if out := status(); !strings.Contains(out, notApproved) || !strings.Contains(out, "All in sync") {
		t.Errorf("not approved:\n%s", out)
	}
	f.custom(t, "y\n")
	if out := status(); !strings.Contains(out, "custom  lint") || strings.Contains(out, notApproved) {
		t.Errorf("approved:\n%s", out)
	}
	writeFile(t, f.file, "{")
	if out := status(); !strings.Contains(out, "can't be used") {
		t.Errorf("broken:\n%s", out)
	}
}

func TestRemoveKeepsCustomFileButNotApproval(t *testing.T) {
	f := newCustomFixture(t)
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	remove := func() string {
		t.Helper()
		var out strings.Builder
		if err := Remove(Options{Dir: f.repo}, NewUI(strings.NewReader("y\n"), &out, false)); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := remove(); !strings.Contains(out, "but not tools.json") || !strings.Contains(out, "Kept .mcp/tools.json") {
		t.Errorf("output:\n%s", out)
	}
	if got := readText(t, f.file); got != lintTools {
		t.Errorf("tools.json: %s", got)
	}
	if fileExists(localConfig(f.repo)) {
		t.Error("config.json is still there")
	}
	if out := remove(); !strings.Contains(out, "Nothing to remove") {
		t.Errorf("second time:\n%s", out)
	}
	f.add(t, "", Options{Client: "claude"})
	f.wantServed(t, "after remove and add", "")

	// The empty file mcp custom made goes with the rest.
	writeFile(t, f.file, emptyCustom)
	if out := remove(); strings.Contains(out, "tools.json") {
		t.Errorf("empty file:\n%s", out)
	}
	if dirExists(mcpDir(f.repo)) {
		t.Error(".mcp/ is still there")
	}
}

func TestRemoveFromOneAppKeepsApproval(t *testing.T) {
	f := newCustomFixture(t)
	f.add(t, "", Options{Client: "claude,antigravity"})
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	if err := Remove(Options{Dir: f.repo, Client: "claude"}, testUI("y\n")); err != nil {
		t.Fatal(err)
	}
	f.wantServed(t, "Antigravity still uses it", "lint")
}

func TestApprovalsKeepOtherEntries(t *testing.T) {
	f := newCustomFixture(t)
	gone := filepath.Join(f.home, "not", "there")
	mkdir(t, filepath.Dir(f.approvals))
	writeConfigText := `{"version": 1, "approved": {"` + filepath.ToSlash(gone) + `": "abc"}}`
	writeFile(t, f.approvals, writeConfigText)
	writeFile(t, f.file, lintTools)
	f.custom(t, "y\n")
	a, err := readApprovals(f.approvals)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range a.Approved {
		keys = append(keys, k)
	}
	if len(keys) != 2 || !slices.Contains(keys, filepath.ToSlash(gone)) {
		t.Errorf("approvals: %v", keys)
	}
}
