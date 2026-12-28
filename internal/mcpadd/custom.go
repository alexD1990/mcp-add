package mcpadd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

// The user's own tools are in .mcp/tools.json. The file decides what runs on
// the machine and can come from someone else (a cloned repo, a git pull), so
// it counts only after the user has approved exactly its content: the hash of
// it is kept in ~/.mcp-add/approvals.json, outside the project.

const (
	maxCustomFile = 1 << 20
	emptyCustom   = "{\n  \"version\": 1,\n  \"tools\": []\n}\n"
)

func customFile(dir string) string { return filepath.Join(dir, ".mcp", "tools.json") }

// readCustomFile returns the content of dir/.mcp/tools.json, and whether it
// is there.
func readCustomFile(dir string) (data []byte, exists bool, err error) {
	ok, err := checkMCPDir(dir)
	if err != nil {
		return nil, true, err
	}
	if !ok {
		return nil, false, nil
	}
	path := customFile(dir)
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		return nil, true, fmt.Errorf("%s must not be a symlink", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, maxCustomFile+1))
	if err == nil && len(data) > maxCustomFile {
		err = fmt.Errorf("%s is over 1 MiB", path)
	}
	return data, true, err
}

// parseCustom is ParseCustomTools with the file named in the error.
func parseCustom(dir string, data []byte) ([]mcpserver.CustomTool, error) {
	tools, err := mcpserver.ParseCustomTools(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", customFile(dir), err)
	}
	return tools, nil
}

// ── approvals ────────────────────────────────────────────────────────────────

type approvals struct {
	Version  int               `json:"version"`
	Approved map[string]string `json:"approved"`          // project folder → SHA-256 of its tools.json
	Configs  map[string]string `json:"configs,omitempty"` // project folder → SHA-256 of its .mcp/config.json
}

// approvalsPath is where approvals are kept. It fails without a home folder,
// where the path would be relative and a project could bring its own, and
// when it is inside dir, where the AI could write it.
func approvalsPath(dir string) (string, error) {
	h := homeDir()
	if !filepath.IsAbs(h) {
		return "", errors.New("can't find your home folder, where approvals are kept")
	}
	folder := filepath.Join(h, ".mcp-add")
	path := filepath.Join(folder, "approvals.json")
	// Both may be symlinks into a project, a dotfiles repo for example.
	for _, p := range []string{folder, filepath.Dir(resolveTargetPath(path))} {
		if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
			if isInside(real, dir) {
				return "", errSettingsInside(dir)
			}
		}
		if isInside(p, dir) {
			return "", errSettingsInside(dir)
		}
	}
	return path, nil
}

func errSettingsInside(dir string) error {
	return fmt.Errorf("custom tools can't be used in %s: mcp keeps its own settings inside it", dir)
}

// isInside reports whether p is dir or somewhere in it.
func isInside(p, dir string) bool {
	for {
		if sameDir(p, dir) {
			return true
		}
		up := filepath.Dir(p)
		if up == p {
			return false
		}
		p = up
	}
}

func readApprovals(path string) (approvals, error) {
	a := approvals{Version: 1, Approved: map[string]string{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if err := json.Unmarshal(data, &a); err != nil {
		return a, fmt.Errorf("could not read %s: %v", path, err)
	}
	if a.Approved == nil {
		a.Approved = map[string]string{}
	}
	a.Version = 1
	return a, nil
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// isApproved reports whether the user approved exactly data for dir.
func isApproved(dir string, data []byte) (bool, error) {
	path, err := approvalsPath(dir)
	if err != nil {
		return false, err
	}
	a, err := readApprovals(path)
	if err != nil {
		return false, err
	}
	for d, hash := range a.Approved {
		if filepath.IsAbs(d) && sameDir(d, dir) {
			return hash == hashOf(data), nil
		}
	}
	return false, nil
}

// setApproval replaces what is approved for dir with data, or with nothing
// when data is nil.
func setApproval(dir string, data []byte) error {
	path, err := approvalsPath(dir)
	if err != nil {
		return err
	}
	a, err := readApprovals(path)
	if err != nil {
		return err
	}
	changed := false
	for d := range a.Approved {
		if sameDir(d, dir) {
			delete(a.Approved, d)
			changed = true
		}
	}
	if data != nil {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		a.Approved[real] = hashOf(data)
		changed = true
	}
	if !changed {
		return nil
	}
	return writeJSONAtomic(path, a)
}

// isConfigApproved reports whether the user approved exactly data for dir as
// its .mcp/config.json.
func isConfigApproved(dir string, data []byte) (bool, error) {
	path, err := approvalsPath(dir)
	if err != nil {
		return false, err
	}
	a, err := readApprovals(path)
	if err != nil {
		return false, err
	}
	for d, hash := range a.Configs {
		if filepath.IsAbs(d) && sameDir(d, dir) {
			return hash == hashOf(data), nil
		}
	}
	return false, nil
}

// ConfigApproved reports whether data is the approved .mcp/config.json for
// dir. It is for mcp serve.
func ConfigApproved(dir string, data []byte) (bool, error) {
	return isConfigApproved(dir, data)
}

// setConfigApproval replaces the approved .mcp/config.json for dir with data,
// or with nothing when data is nil.
func setConfigApproval(dir string, data []byte) error {
	path, err := approvalsPath(dir)
	if err != nil {
		return err
	}
	a, err := readApprovals(path)
	if err != nil {
		return err
	}
	if a.Configs == nil {
		a.Configs = map[string]string{}
	}
	changed := false
	for d := range a.Configs {
		if sameDir(d, dir) {
			delete(a.Configs, d)
			changed = true
		}
	}
	if data != nil {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		a.Configs[real] = hashOf(data)
		changed = true
	}
	if !changed {
		return nil
	}
	return writeJSONAtomic(path, a)
}

// ── for serve and status ─────────────────────────────────────────────────────

// customTools returns the user's own tools in dir when they are approved.
// Otherwise problem says why there are none, or is "" when there is nothing
// to say. The bytes that are checked are the ones that are used.
func customTools(dir string) (tools []mcpserver.CustomTool, problem string) {
	data, exists, err := readCustomFile(dir)
	if err != nil {
		return nil, err.Error()
	}
	if !exists {
		return nil, ""
	}
	tools, err = parseCustom(dir, data)
	if err != nil {
		return nil, err.Error()
	}
	if len(tools) == 0 {
		return nil, ""
	}
	ok, err := isApproved(dir, data)
	if err != nil {
		return nil, err.Error()
	}
	if !ok {
		return nil, notApproved
	}
	return tools, ""
}

const notApproved = "custom tools not approved (run mcp custom)"

// ApprovedCustomTools is customTools for mcp serve.
func ApprovedCustomTools(dir string) (tools []mcpserver.CustomTool, problem string) {
	return customTools(dir)
}

// customStatus is customTools for a status row: the tool names, and a short
// note.
func customStatus(dir string) (names []string, note string) {
	tools, problem := customTools(dir)
	for _, t := range tools {
		names = append(names, t.Name)
	}
	if problem != "" && problem != notApproved {
		problem = "custom tools can't be used (run mcp custom)"
	}
	return names, problem
}

// ── for remove ───────────────────────────────────────────────────────────────

// keepsCustom reports whether dir has a tools.json that is the user's: any
// but the empty one that mcp custom makes.
func keepsCustom(dir string) bool {
	data, exists, err := readCustomFile(dir)
	return exists && (err != nil || !bytes.Equal(data, []byte(emptyCustom)))
}

// forgetConfigApproval drops the config approval for dir.
func forgetConfigApproval(dir string) error {
	if _, err := approvalsPath(dir); err != nil {
		return nil // nothing can be approved for it
	}
	return setConfigApproval(dir, nil)
}

// forgetCustom drops the approval for dir, and the tools.json if it is the
// empty one that mcp custom made.
func forgetCustom(dir string) error {
	if _, exists, _ := readCustomFile(dir); exists && !keepsCustom(dir) {
		if err := os.Remove(customFile(dir)); err != nil {
			return err
		}
	}
	if _, err := approvalsPath(dir); err != nil {
		return nil // nothing can be approved for it
	}
	return setApproval(dir, nil)
}

// localRemoval describes what removeLocal takes away.
func localRemoval(dir string) string {
	if keepsCustom(dir) {
		return slashDir(mcpDir(dir)) + " (but not tools.json, with your own tools)"
	}
	return slashDir(mcpDir(dir))
}

// keptNote tells what is still in .mcp/ after removeLocal.
func (u *UI) keptNote(dir string) {
	if keepsCustom(dir) {
		u.Printf("  Kept .mcp/tools.json. Its tools need approval again if you set this folder up later.\n")
		return
	}
	u.Warnf(".mcp/ still has other files in it, so it was kept.")
}

// ── mcp custom ───────────────────────────────────────────────────────────────

// Custom is mcp custom: it makes dir/.mcp/tools.json, and once there are
// tools in it, checks them, shows what they run and asks for approval.
func Custom(opts Options, u *UI) error {
	u.Yes = false // approval is always asked for
	dir, err := resolveDir(opts.Dir)
	if err != nil {
		return err
	}
	if why := tooBroad(dir); why != "" {
		return fmt.Errorf("%s is %s, not a project folder", dir, why)
	}
	l, err := readLocal(dir)
	if err != nil {
		return err
	}
	if !l.SetUp() {
		return fmt.Errorf("no server set up in %s. Run mcp add there first", dir)
	}
	if l.UsesPython() {
		return fmt.Errorf("the server in %s still runs .mcp/server.py with Python, and custom tools need the built-in one.\n"+
			"  Run mcp add there first to switch", dir)
	}
	if _, err := approvalsPath(dir); err != nil {
		return err
	}

	data, exists, err := readCustomFile(dir)
	if err != nil {
		return err
	}
	if !exists {
		if err := createCustomFile(dir); err != nil {
			return err
		}
		if err := setApproval(dir, nil); err != nil {
			return err
		}
		u.Printf("\n%s Created %s\n", u.Green("✓"), customFile(dir))
		u.customHelp()
		return nil
	}
	tools, err := parseCustom(dir, data)
	if err != nil {
		return err
	}
	if len(tools) == 0 {
		if err := setApproval(dir, nil); err != nil {
			return err
		}
		u.Printf("\nNo tools yet in %s\n", customFile(dir))
		u.customHelp()
		return nil
	}

	u.Printf("\n%s  %s\n", u.Bold("Custom tools"), u.Dim(customFile(dir)))
	var problems []string
	for _, t := range tools {
		u.Printf("\n  %s\n", u.Bold(t.Name))
		u.Printf("    runs     %s\n", showCommand(t.Command))
		u.Printf("    for      %s\n", strconv.Quote(t.Description))
		u.Printf("    timeout  %d s\n", int(t.Timeout.Seconds()))
		problem, warning := mcpserver.CheckCustomCommand(dir, t)
		if problem != "" {
			problems = append(problems, t.Name+": "+problem)
		}
		if warning != "" {
			u.Printf("    %s  %s\n", u.Yellow("⚠"), warning)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("these can't be approved:\n  %s", strings.Join(problems, "\n  "))
	}

	ok, err := isApproved(dir, data)
	if err != nil {
		return err
	}
	if ok {
		u.Printf("\n%s Already approved. If an app doesn't show them yet:\n", u.Green("✓"))
		u.reloadApps(dir)
		return nil
	}
	u.Warnf("The AI will be able to run these commands whenever it wants, with your user's\n" +
		"   rights. What they start (a script in package.json, say) can change later\n" +
		"   without asking you again. Approve only commands you know.")
	if !u.Confirm("\nApprove?", false) {
		u.Printf("\nNot approved. The server runs without them.\n")
		return nil
	}
	if err := setApproval(dir, data); err != nil {
		return err
	}
	u.Printf("\n%s Approved. To load the tools:\n", u.Green("✓"))
	u.reloadApps(dir)
	u.Printf("  %s\n", u.Dim("If .mcp/tools.json changes, they are off until you run mcp custom again."))
	return nil
}

// reloadApps tells how to restart the apps that have dir's server.
func (u *UI) reloadApps(dir string) {
	found := false
	for _, t := range detected(Clients) {
		refs, err := ourServers(t.c, t.path)
		if err == nil && slices.ContainsFunc(refs, func(e Entry) bool { return e.isForAnySide(dir) }) {
			u.Printf("  - %s\n", t.c.Reload)
			found = true
		}
	}
	if !found {
		u.Printf("  - Restart your app\n")
	}
}

func createCustomFile(dir string) error {
	if _, err := checkMCPDir(dir); err != nil {
		return err
	}
	path := customFile(dir)
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s must not be a symlink", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(emptyCustom)
	return errors.Join(err, f.Close())
}

func (u *UI) customHelp() {
	u.Printf(`
Put your own commands in "tools", for example:

  {
    "version": 1,
    "tools": [
      {
        "name": "lint",
        "description": "Run ESLint on the project.",
        "command": ["npm", "run", "lint"],
        "timeout": 120
      }
    ]
  }

Then run %s again to approve them.
`, u.Bold("mcp custom"))
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// showCommand writes a command so that nothing in it can be mistaken or
// change how the terminal shows it: any word that isn't plain is quoted, with
// special characters escaped.
func showCommand(command []string) string {
	words := make([]string, len(command))
	for i, w := range command {
		if plainWord.MatchString(w) {
			words[i] = w
		} else {
			words[i] = strconv.Quote(w)
		}
	}
	return strings.Join(words, " ")
}
