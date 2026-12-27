package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ── the user's own tools ─────────────────────────────────────────────────────

// CustomGroup is the group of the user's own tools. It is not one of Groups:
// they come from .mcp/tools.json, not from the groups in .mcp/config.json.
const CustomGroup = "custom"

const (
	maxCustomTools         = 20
	maxCustomDescription   = 500
	defaultCustomTimeout   = 120
	maxCustomTimeout       = 1800
	customToolsFileVersion = 1
)

// CustomTool is a fixed command that the user made into a tool. It takes no
// arguments from the model.
type CustomTool struct {
	Name        string
	Description string
	Command     []string // the program and its arguments; no shell is involved
	Timeout     time.Duration
}

var customName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// ParseCustomTools reads the contents of a .mcp/tools.json. It is strict: a
// file with anything wrong in it gives no tools at all.
func ParseCustomTools(data []byte) ([]CustomTool, error) {
	var file struct {
		Version int               `json:"version"`
		Tools   []json.RawMessage `json:"tools"`
	}
	data = bytes.TrimPrefix(data, bomUTF8)
	if !utf8.Valid(data) {
		return nil, errors.New("not UTF-8 text: save it as UTF-8")
	}
	if err := decodeStrict(data, &file); err != nil {
		return nil, err
	}
	if file.Version != customToolsFileVersion {
		return nil, fmt.Errorf(`"version" must be %d`, customToolsFileVersion)
	}
	if len(file.Tools) > maxCustomTools {
		return nil, fmt.Errorf("%d tools; at most %d are allowed", len(file.Tools), maxCustomTools)
	}
	var tools []CustomTool
	seen := map[string]bool{}
	for i, raw := range file.Tools {
		t, err := parseCustomTool(raw)
		if err == nil && seen[t.Name] {
			err = errors.New(`"name" is used twice`)
		}
		if err != nil {
			label := fmt.Sprintf("tool %d", i+1)
			if t.Name != "" {
				label += fmt.Sprintf(" (%q)", t.Name)
			}
			return nil, fmt.Errorf("%s: %w", label, err)
		}
		seen[t.Name] = true
		tools = append(tools, t)
	}
	return tools, nil
}

func parseCustomTool(raw json.RawMessage) (CustomTool, error) {
	var in struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Command     []string `json:"command"`
		Timeout     *int     `json:"timeout"`
	}
	if err := decodeStrict(raw, &in); err != nil {
		return CustomTool{Name: in.Name}, err
	}
	t := CustomTool{Name: in.Name, Description: strings.TrimSpace(in.Description), Command: in.Command, Timeout: defaultCustomTimeout * time.Second}
	switch {
	case in.Name == "":
		return t, errors.New(`"name" is missing`)
	case !customName.MatchString(in.Name):
		return t, errors.New(`"name" must be 1-40 lowercase letters, digits and _, starting with a letter`)
	case isBuiltIn(in.Name):
		return t, errors.New(`"name" is the name of a built-in tool`)
	case t.Description == "":
		return t, errors.New(`"description" is missing: it tells the AI when to use the tool`)
	case utf8.RuneCountInString(t.Description) > maxCustomDescription:
		return t, fmt.Errorf(`"description" is over %d characters`, maxCustomDescription)
	case hasControl(t.Description):
		return t, errors.New(`"description" has a line break or another control character`)
	case len(in.Command) == 0 || strings.TrimSpace(in.Command[0]) == "":
		return t, errors.New(`"command" must be a list that starts with a program, like ["npm", "run", "lint"]`)
	case strings.HasPrefix(in.Command[0], "~"):
		return t, errors.New(`"command" can't start with ~: there is no shell to expand it. Write the whole path`)
	}
	for _, arg := range in.Command {
		if hasControl(arg) {
			return t, errors.New(`"command" has a line break or another control character`)
		}
	}
	if in.Timeout != nil {
		if *in.Timeout < 1 || *in.Timeout > maxCustomTimeout {
			return t, fmt.Errorf(`"timeout" must be 1-%d seconds`, maxCustomTimeout)
		}
		t.Timeout = time.Duration(*in.Timeout) * time.Second
	}
	return t, nil
}

// decodeStrict decodes one JSON value and refuses unknown fields and anything
// after it.
func decodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var syntax *json.SyntaxError
		switch {
		case errors.As(err, &syntax):
			line := 1 + bytes.Count(data[:min(int(syntax.Offset), len(data))], []byte("\n"))
			return fmt.Errorf("not valid JSON, line %d: %v", line, err)
		case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
			return errors.New("not valid JSON: it ends too early")
		}
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("not valid JSON: there is something after the end")
	}
	return nil
}

func isBuiltIn(name string) bool {
	for _, t := range allTools {
		if t.Name == name {
			return true
		}
	}
	return false
}

func hasControl(s string) bool { return strings.ContainsFunc(s, unicode.IsControl) }

// customProgram is what to start for command in the folder base: a program
// from PATH and the usual folders, or for a path, one relative to base.
func customProgram(base string, command []string) string {
	p := command[0]
	if !strings.ContainsRune(filepath.ToSlash(p), '/') {
		return lookPath(p)
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return p
}

// CheckCustomCommand looks for reasons why t won't work in dir. problem means
// that it must not be run; warning that the program isn't there (now).
func CheckCustomCommand(dir string, t CustomTool) (problem, warning string) {
	path, err := exec.LookPath(customProgram(dir, t.Command))
	if err != nil {
		warning = fmt.Sprintf("the program %q was not found, or can't be run", t.Command[0])
		if len(t.Command) == 1 && strings.Contains(t.Command[0], " ") {
			warning += ". Write each word as its own text: [" + quoteWords(t.Command[0]) + "]"
		}
		return "", warning
	}
	return commandArgsProblem(runtime.GOOS, path, t.Command[1:]), ""
}

func quoteWords(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		words[i] = fmt.Sprintf("%q", w)
	}
	return strings.Join(words, ", ")
}

// batchProblem says why args can't be given to the program at path on
// Windows. Batch files always run in cmd.exe, which gives some characters in
// arguments a meaning, so another command could hide in them.
func batchProblem(path string, args []string) string {
	ext := strings.ToLower(filepath.Ext(strings.TrimRight(path, ". ")))
	if ext != ".cmd" && ext != ".bat" {
		return ""
	}
	for _, a := range args {
		if i := strings.IndexAny(a, "&|<>^%!\"\r\n"); i >= 0 {
			return fmt.Sprintf("%s is a batch file, and those can't be given an argument with %q in it", filepath.Base(path), a[i])
		}
	}
	return ""
}

// commandArgsProblem checks args for executable path on goos. It is separate
// from runtime.GOOS so the Windows batch-file rule can be tested everywhere.
func commandArgsProblem(goos, path string, args []string) string {
	if goos != "windows" {
		return ""
	}
	return batchProblem(path, args)
}

// AddCustom adds the user's own tools. Call it before Serve, and only with
// tools the user has approved.
func (s *Server) AddCustom(tools []CustomTool) {
	all := append([]*Tool(nil), s.tools...)
	for _, t := range tools {
		all = append(all, &Tool{
			Name:        t.Name,
			Description: t.Description,
			Group:       CustomGroup,
			call: func(ctx context.Context, s *Server, args json.RawMessage) Result {
				var a struct{}
				if msg := decodeArgs(args, &a); msg != "" {
					return errorf("%s", msg)
				}
				if problem, _ := CheckCustomCommand(s.base, t); problem != "" {
					return errorf("Error: %s", problem)
				}
				command := append([]string{customProgram(s.base, t.Command)}, t.Command[1:]...)
				return s.run(ctx, t.Timeout, []string{pathEnv(t.Command[0], "node")}, command...)
			},
		})
	}
	s.tools = all
}
