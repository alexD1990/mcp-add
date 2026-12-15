# mcp-add

Let Claude Desktop or Google Antigravity work with a project folder, with one command.

`mcp add` puts a small MCP server in the folder and connects it to your AI apps. The AI can then read the project, and if you allow it, edit files and make git commits. Nothing outside the folder is reachable.

## Install

**macOS, Linux, WSL**

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
```

**Windows (PowerShell)**

```powershell
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

**Windows (cmd)**

```bat
powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex"
```

You also need [Python 3.10+](https://www.python.org/downloads/). On Windows, tick **Add python.exe to PATH** when you install it.

## Quick start

1. Start Claude Desktop and/or Antigravity once, so `mcp` can find them.
2. Open a **new** terminal and go to a project folder:

   ```sh
   cd my-project
   mcp add       # the AI can read the project
   mcp add -w    # ...or also edit files and make git commits
   ```

   If you have both apps, `mcp add` asks which one to use. Press Enter for both.
3. Restart the app. Your project shows up as an MCP server named after the folder.

That's it. Run `mcp status` to see your servers, and `mcp remove` in the folder to take one away.

---

## More

### Commands

| Command | What it does |
|---|---|
| `mcp add` | Add a read-only server for this folder |
| `mcp add -w` | Add one that can also write files, use git, and run `go build`/`go test` if there's a `go.mod` |
| `mcp status` | List your servers per app, and offer to clean up broken ones |
| `mcp status -v` | Same, with every tool listed |
| `mcp remove` | Remove this folder's server from all apps, and delete its `.mcp/` folder |

All commands take a folder as the last argument, e.g. `mcp add -w ~/projects/other`.

### Options

| Option | What it does |
|---|---|
| `--client claude` / `antigravity` / `all` | Pick the app without being asked |
| `--name <name>` | Use another server name than the folder name |
| `-y` | Say yes to every question |
| `--config-path <file>` | Use this app config file (with one `--client`) |

### What the server can do

| Tools | When |
|---|---|
| `read_file`, `list_directory`, `search_content` | always |
| `write_file`, `edit_file`, `git_status`, `git_diff`, `git_log`, `git_commit` | with `-w` |
| `go_build`, `go_test` | with `-w`, if the folder has a `go.mod` |

It can't write inside `.git/`, and `git_commit` never pushes. Both apps run the same server, so they get the same tools.

`mcp add` won't run in your home folder or the root of a drive, since the AI could then read everything there.

### Keeping things in sync

`mcp status` marks problems with ✗:

- **script missing**: an app still has the server, but its `.mcp/` folder is gone.
- **not registered**: this folder has a server, but no app knows about it.

It then asks `Cleanup? [y/N]`. Nothing changes unless you answer `y`.

### What gets written

- `.mcp/server.py` and `.mcp/config.json` in your project. Add `.mcp/` to `.gitignore`, since it holds paths for your machine only.
- One entry in each app's config. Everything else in those files is left alone.

| App | Config file |
|---|---|
| Claude Desktop | Windows: `%APPDATA%\Claude\` or, for the Store version, `%LOCALAPPDATA%\Packages\Claude_…\LocalCache\Roaming\Claude\`<br>macOS: `~/Library/Application Support/Claude/` |
| Antigravity | `~/.gemini/config/mcp_config.json` (shared by Antigravity 2.0, IDE and CLI) |

From WSL, `mcp` finds the Windows apps and starts the server through `wsl.exe`.

### Troubleshooting

- **`mcp` is not recognized** (Windows): close the terminal and open a new one.
- **No app found**: start the app once, then try again.
- **Install problems on Windows**: see [the Windows troubleshooting guide](docs/install-windows-troubleshooting.md). You can also give it to an AI assistant with a terminal.
- **`mcp version` prints `MCP version …`**: that's the MCP Python SDK's `mcp` command. Reinstall this one under another name with `MCP_BIN_NAME=mcp-add` (see below).

### Install options

Both install scripts read these variables:

| Variable | Default |
|---|---|
| `MCP_VERSION` | latest release, e.g. `v0.2.0` |
| `MCP_INSTALL_DIR` | `~/.local/bin` (Windows: `%LOCALAPPDATA%\Programs\mcp-add`) |
| `MCP_BIN_NAME` | `mcp` |

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_BIN_NAME=mcp-add sh
```

```powershell
$env:MCP_BIN_NAME = "mcp-add"; irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

Or download from the [releases page](https://github.com/alexD1990/mcp-add/releases), or `go install github.com/alexD1990/mcp-add/cmd/mcp@latest`.

**Uninstall:** run `mcp remove` in your projects, then delete `~/.local/bin/mcp`, or on Windows the folder `%LOCALAPPDATA%\Programs\mcp-add`.

### Development and releases

```sh
go test ./...
go build -o ~/.local/bin/mcp ./cmd/mcp
```

No dependencies outside the Go standard library. Tests run on Linux and Windows on `dev`, plus macOS on `main` and pull requests.

To release, tag and push: `git tag v0.2.0 && git push origin v0.2.0`. GitHub Actions builds for Linux, macOS and Windows.

To test without publishing to everyone, tag a pre-release on `dev` (e.g. `v0.3.0-rc.1`). The install scripts only install it when asked:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.sh | MCP_VERSION=v0.3.0-rc.1 sh
```

```powershell
$env:MCP_VERSION = "v0.3.0-rc.1"; irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex
```

## License

[MIT](LICENSE). Built for my own workflow and shared as-is. Issues and pull requests are welcome, but there are no promises.
