// Command mcp scaffolds a local MCP server for a directory and registers it
// with Claude Desktop, Google Antigravity and OpenCode.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/alexD1990/mcp-add/internal/mcpadd"
)

var version = "dev" // set with -ldflags "-X main.version=..."

const usage = `mcp — set up local MCP servers for Claude Desktop, Antigravity and OpenCode, and keep them in sync

Usage:
  mcp add [flags] [dir]      Set up dir's MCP server and add it to the installed
                             apps (asks which when there are several)
  mcp remove [flags] [dir]   Remove dir's server from every client and delete dir/.mcp
  mcp custom [dir]           Make your own commands into tools
  mcp status [flags] [dir]   List servers and their tools, offer to clean up

dir defaults to the current directory.

add:
  By default the server is read-only: read_file, list_directory, search_content
  (plus git_status, git_diff, git_log when the folder is a git repo).
  Running it again only adds tools. A server from an older mcp add (a Python
  .mcp/server.py) is switched to the built-in one.
  -w, --write            Also add write_file, edit_file, move_file, delete_file
                         and git tools (git_status, git_diff, git_log,
                         git_commit, git_branch), plus the ones that run the
                         project's code: go_build and go_test when the folder
                         has a go.mod, pytest in Python projects, and js_test
                         when package.json has a test script
  --name string          Server name in the client (default: directory name)
  --client string        Where to add it, without asking (default: the
                         installed apps; asks when there are several):
                           claude                Claude Desktop
                           antigravity           Google Antigravity (2.0, IDE and CLI)
                           opencode              OpenCode
                           claude,antigravity    both
                           all                   every client that is installed

custom:
  Makes dir/.mcp/tools.json, where you list commands the AI may run (a linter,
  dbt, ...). Run it again to check the file, see the commands and approve them.
  They are off until you do, and again whenever the file changes. Needs a
  folder that is set up with mcp add. There is no --yes for this.

remove:
  Keeps a .mcp/tools.json with your own tools in it.
  --name string          Also remove entries with this name
  --client string        Only these clients (default: every client found)

status:
  Lists servers made by mcp add (or apm add) in each client, with their
  tools: read, write or read/write, and "+" when there are more (git, go, ...).
  Flags entries whose folder or .mcp/ is gone and a dir/.mcp that no client
  knows about, and offers to clean them up. Also offers to point servers at
  this mcp when the one they start has moved, and to switch servers that
  still run a Python .mcp/server.py to the built-in one.
  -v, --verbose          List every tool under each server
  --client string        Only these clients (default: every client found)

Common flags (add, remove, status):
  --config-path string   Path to the client's config file (normally found
                         automatically): claude_desktop_config.json,
                         ~/.gemini/config/mcp_config.json for Antigravity, or
                         ~/.config/opencode/opencode.json for OpenCode.
                         Needs a single --client.
  -y, --yes              Answer yes to every prompt

Other:
  mcp serve [dir]        Run the MCP server for dir over stdin/stdout. The
                         apps start this; you don't need to run it yourself.
  mcp --version
  mcp --help
`

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "add":
		return runCmd("add", args[1:], mcpadd.Run)
	case "custom":
		return runCmd("custom", args[1:], mcpadd.Custom)
	case "remove", "rm":
		return runCmd("remove", args[1:], mcpadd.Remove)
	case "status":
		return runCmd("status", args[1:], mcpadd.Status)
	case "serve":
		// Not through runCmd: stdout is for JSON-RPC only, no UI or prompts.
		return runServe(context.Background(), args[1:], os.Stdin, os.Stdout, os.Stderr)
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	case "-v", "--version", "version":
		fmt.Println("mcp", version)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func runCmd(cmd string, args []string, fn func(mcpadd.Options, *mcpadd.UI) error) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts mcpadd.Options
	var yes bool
	if cmd != "custom" {
		fs.StringVar(&opts.ConfigPath, "config-path", "", "")
		fs.StringVar(&opts.Client, "client", "", "")
		fs.BoolVar(&yes, "yes", false, "")
		fs.BoolVar(&yes, "y", false, "")
	}
	if cmd == "add" || cmd == "remove" {
		fs.StringVar(&opts.Name, "name", "", "")
	}
	if cmd == "add" {
		fs.BoolVar(&opts.Write, "write", false, "")
		fs.BoolVar(&opts.Write, "w", false, "")
	}
	if cmd == "status" {
		fs.BoolVar(&opts.Verbose, "verbose", false, "")
		fs.BoolVar(&opts.Verbose, "v", false, "")
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(usage)
			return 0
		}
		fmt.Fprintf(os.Stderr, "mcp %s: %v\n\n%s", cmd, err, usage)
		return 2
	}
	switch fs.NArg() {
	case 0:
	case 1:
		opts.Dir = fs.Arg(0)
	default:
		fmt.Fprintf(os.Stderr, "too many arguments: %v (flags go before dir)\n", fs.Args())
		return 2
	}

	u := mcpadd.NewUI(os.Stdin, os.Stdout, yes)
	if err := fn(opts, u); err != nil {
		if errors.Is(err, mcpadd.ErrAborted) {
			fmt.Println("Aborted.")
			return 0
		}
		fmt.Fprintf(os.Stderr, "%s %v\n", u.Red("Error:"), err)
		return 1
	}
	return 0
}
