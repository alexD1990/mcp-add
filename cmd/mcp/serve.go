package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode"

	"github.com/alexD1990/mcp-add/internal/mcpadd"
	"github.com/alexD1990/mcp-add/internal/mcpserver"
)

// runServe runs the MCP server for a folder over stdin and stdout. The apps
// start it; only JSON-RPC goes to stdout, everything else to stderr.
func runServe(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fail := func(code int, format string, a ...any) int {
		fmt.Fprintf(stderr, "mcp serve: "+format+"\n", a...)
		return code
	}
	if len(args) > 1 {
		return fail(2, "too many arguments: %v (usage: mcp serve [dir])", args)
	}
	if len(args) == 1 && strings.HasPrefix(args[0], "-") {
		return fail(2, "usage: mcp serve [dir]. The apps start this; run mcp add to set a folder up")
	}
	dir := "."
	if len(args) == 1 {
		dir = args[0]
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return fail(1, "%v", err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return fail(1, "not a directory: %s", dir)
	}
	if why := mcpadd.TooBroad(dir); why != "" {
		return fail(1, "%s is %s. A server there could read everything in it", dir, why)
	}

	name, groups, err := serveConfig(dir, stderr)
	if err != nil {
		return fail(1, "%v", err)
	}
	srv, err := mcpserver.New(dir, name, version, groups, stderr)
	if err != nil {
		return fail(1, "%v", err)
	}
	defer srv.Close()
	fmt.Fprintf(stderr, "mcp serve: %s for %s, groups %s\n", name, dir, strings.Join(groups, ", "))

	// A problem with the user's own tools never stops the built-in ones.
	custom, problem := mcpadd.ApprovedCustomTools(dir)
	if problem != "" {
		fmt.Fprintf(stderr, "mcp serve: %s\n", problem)
	}
	if len(custom) > 0 {
		names := make([]string, len(custom))
		for i, t := range custom {
			names[i] = t.Name
		}
		srv.AddCustom(custom)
		fmt.Fprintf(stderr, "mcp serve: custom tools %s\n", strings.Join(names, ", "))
	}

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := srv.Serve(ctx, stdin, stdout); err != nil && !errors.Is(err, context.Canceled) {
		return fail(1, "%v", err)
	}
	return 0
}

const maxServeConfigFile = 64 << 10

// readServeFile reads a regular .mcp file without following symlinks and
// refuses oversized files.
func readServeFile(path string) ([]byte, bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, true, fmt.Errorf("%s must not be a symlink", path)
	}
	if !fi.Mode().IsRegular() {
		return nil, true, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > maxServeConfigFile {
		return nil, true, fmt.Errorf("%s is over 64 KiB", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxServeConfigFile+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) > maxServeConfigFile {
		return nil, true, fmt.Errorf("%s is over 64 KiB", path)
	}
	return data, true, nil
}

func stripControl(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func groupsBeyondRead(groups []string) bool {
	for _, g := range groups {
		if g != "read" && g != "git_read" {
			return true
		}
	}
	return false
}

func readOnlyGroups(groups []string) []string {
	out := []string{}
	for _, g := range groups {
		if (g == "read" || g == "git_read") && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

func validateGroups(groups []string) error {
	for _, g := range groups {
		if !slices.Contains(mcpserver.Groups, g) {
			return fmt.Errorf("unknown tool group %q (known: %s)", g, strings.Join(mcpserver.Groups, ", "))
		}
	}
	return nil
}

// serveConfig reads the server name and tool groups for dir from
// .mcp/config.json: {"version": 2, "name": ..., "groups": [...]}. A folder
// set up by an older mcp add has no groups there; then they are the complete
// groups of tools in its .mcp/server.py.
func serveConfig(dir string, log io.Writer) (name string, groups []string, err error) {
	name = filepath.Base(dir)
	if fi, err := os.Lstat(filepath.Join(dir, ".mcp")); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return "", nil, fmt.Errorf("%s must not be a symlink", filepath.Join(dir, ".mcp"))
	}
	cfgPath := filepath.Join(dir, ".mcp", "config.json")
	data, hasCfg, err := readServeFile(cfgPath)
	switch {
	case err != nil:
		return "", nil, err
	case hasCfg:
		var cfg struct {
			Name    string          `json:"name"`
			Groups  *[]string       `json:"groups"`
			Servers map[string]any  `json:"servers"` // version 1
			Version json.RawMessage `json:"version"` // "1.0" or 2
		}
		if err := json.Unmarshal(data, &cfg); err != nil {
			return "", nil, fmt.Errorf("could not read %s: %v", cfgPath, err)
		}
		if cfg.Name != "" {
			name = stripControl(cfg.Name)
		} else if len(cfg.Servers) == 1 {
			for n := range cfg.Servers {
				name = stripControl(n)
			}
		}
		if cfg.Groups != nil {
			groups := *cfg.Groups
			if err := validateGroups(groups); err != nil {
				return "", nil, err
			}
			if groupsBeyondRead(groups) {
				ok, aerr := mcpadd.ConfigApproved(dir, data)
				switch {
				case aerr != nil:
					fmt.Fprintf(log, "mcp serve: warning: could not verify approval for .mcp/config.json: %v; restricting to read/git_read\n", aerr)
					groups = readOnlyGroups(groups)
				case !ok:
					fmt.Fprintf(log, "mcp serve: warning: unapproved tool groups in .mcp/config.json; restricting to read/git_read\n")
					groups = readOnlyGroups(groups)
				}
			}
			return name, groups, nil
		}
	}

	pyPath := filepath.Join(dir, ".mcp", "server.py")
	src, hasPy, err := readServeFile(pyPath)
	if err != nil {
		return "", nil, err
	}
	if !hasPy {
		return "", nil, fmt.Errorf("no server set up in %s (no .mcp/config.json). Run mcp add there first", dir)
	}
	groups, rest := mcpserver.CompleteGroups(mcpadd.ParseTools(string(src)))
	if groupsBeyondRead(groups) {
		fmt.Fprintf(log, "mcp serve: warning: unapproved tool groups in .mcp/server.py; restricting to read/git_read\n")
		groups = readOnlyGroups(groups)
	}
	fmt.Fprintf(log, "mcp serve: no groups in .mcp/config.json; using the tools in .mcp/server.py\n")
	if len(rest) > 0 {
		fmt.Fprintf(log, "mcp serve: left out (not built in, or part of an incomplete group): %s\n", strings.Join(rest, ", "))
	}
	if groups == nil {
		groups = []string{}
	}
	return name, groups, nil
}
