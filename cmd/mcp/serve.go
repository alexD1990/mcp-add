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
	"strings"
	"syscall"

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

// serveConfig reads the server name and tool groups for dir from
// .mcp/config.json: {"version": 2, "name": ..., "groups": [...]}. A folder
// set up by an older mcp add has no groups there; then they are the complete
// groups of tools in its .mcp/server.py.
func serveConfig(dir string, log io.Writer) (name string, groups []string, err error) {
	name = filepath.Base(dir)
	cfgPath := filepath.Join(dir, ".mcp", "config.json")
	data, err := os.ReadFile(cfgPath)
	switch {
	case err == nil:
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
			name = cfg.Name
		} else if len(cfg.Servers) == 1 {
			for n := range cfg.Servers {
				name = n
			}
		}
		if cfg.Groups != nil {
			return name, *cfg.Groups, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", nil, err
	}

	pyPath := filepath.Join(dir, ".mcp", "server.py")
	src, err := os.ReadFile(pyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("no server set up in %s (no .mcp/config.json). Run mcp add there first", dir)
	}
	if err != nil {
		return "", nil, err
	}
	groups, rest := mcpserver.CompleteGroups(mcpadd.ParseTools(string(src)))
	fmt.Fprintf(log, "mcp serve: no groups in .mcp/config.json; using the tools in .mcp/server.py\n")
	if len(rest) > 0 {
		fmt.Fprintf(log, "mcp serve: left out (not built in, or part of an incomplete group): %s\n", strings.Join(rest, ", "))
	}
	if groups == nil {
		groups = []string{}
	}
	return name, groups, nil
}
