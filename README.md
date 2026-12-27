# mcp-add

Let Claude Desktop, Google Antigravity or OpenCode work with a project folder, with one command.

`mcp add` sets up an MCP server for the folder and connects it to your AI apps. The AI can then read the project, and if you allow it, edit files and make git commits. Nothing outside the folder is reachable. The server is built into `mcp`: no Python, no packages.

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

## Quick start

1. Start Claude Desktop, Antigravity or OpenCode (whichever you use) once, so `mcp` can find them.
2. Open a **new** terminal and go to a project folder:

   ```sh
   cd my-project
   mcp add       # the AI can read the project
   mcp add -w    # ...or also edit files and make git commits
   ```

   If you use more than one app, `mcp add` asks which one(s) to use. Press Enter for all of them.
3. Restart the app. Your project shows up as an MCP server named after the folder.
   For OpenCode, run `opencode service restart`: closing it leaves the old server running in the background.

That's it. Run `mcp status` to see your servers, and `mcp remove` in the folder to take one away.

---

## More

### Commands

| Command | What it does |
|---|---|
| `mcp add` | Add a read-only server for this folder (plus git reading in a git repo) |
| `mcp add -w` | Add one that can also write files, use git, and run the project's tests (Go, Python, JavaScript and TypeScript) |
| `mcp custom` | Make your own commands into tools ([more](#your-own-tools)) |
| `mcp status` | List your servers per app, and offer to clean up broken ones |
| `mcp status -v` | Same, with every tool listed |
| `mcp remove` | Remove this folder's server from all apps, and delete its `.mcp/` folder |

All commands take a folder as the last argument, e.g. `mcp add -w ~/projects/other`.

`mcp add` is safe to run again: it only adds tools (with `-w`) and never takes them away. Run it with `--client` to add a folder you already set up to another app.

### Options

| Option | What it does |
|---|---|
| `--client claude` / `antigravity` / `opencode` / `all` | Pick the app without being asked |
| `--name <name>` | Use another server name than the folder name |
| `-y` | Say yes to every question |
| `--config-path <file>` | Use this app config file (with one `--client`) |

### What the server can do

| Tools | When |
|---|---|
| `read_file`, `list_directory`, `search_content` | always |
| `git_status`, `git_diff`, `git_log` | in a git repo (or with `-w`) |
| `write_file`, `edit_file`, `move_file`, `delete_file`, `git_commit`, `git_branch` | with `-w` |
| `go_build`, `go_test` | with `-w`, if the folder has a `go.mod` |
| `pytest` | with `-w`, in a Python project |
| `js_test` | with `-w`, if `package.json` has a `test` script |

It can't write inside `.git/` or `.mcp/` (so it can't give itself more tools). `read_file` and `search_content` also refuse `.git/` and secret files: `.env`, `.env.*` (except `.env.example`, `.env.sample` and `.env.template`), `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa`, `id_ed25519`, `id_ecdsa`, `id_dsa`, `.npmrc`, `.netrc`, `.pypirc` and `credentials.json`. `git_commit` and `git_branch` never push, `git_commit` won't commit `.` (the whole folder), and `git_branch` won't force-delete unmerged branches. `move_file` never overwrites a file, and `delete_file` deletes one file at a time, for good: commit your work first. When enabled with `-w`, `go_build`, `go_test`, `pytest` and `js_test` run the project's own build and test code, with your user's rights. Since the AI can also edit that code, only use `-w` in projects where that is fine. Every app runs the same server, so they get the same tools.

`mcp add` won't run in your home folder or the root of a drive, since the AI could then read everything there.

### Keeping things in sync

`mcp status` marks problems with ✗:

- **folder missing** / **not set up**: an app still has the server, but its folder or `.mcp/` is gone.
- **not registered**: this folder has a server, but no app knows about it.
- **mcp not found**: you moved or renamed `mcp`. Status offers to point the servers at the one you ran.

Servers made by `mcp` 0.2 or older run a Python `.mcp/server.py` and are marked **Python (old)**. Status offers to switch them to the built-in server, with the same tools; `mcp add` in the folder does it too. A `server.py` with tools you added yourself stays on Python.

Each change is asked for separately (`[y/N]`). Nothing changes unless you answer `y`. Servers that run on the other side of WSL (a WSL server seen from Windows, or the other way round) are shown with `·` and left alone.

### Your own tools

`mcp custom` turns commands of your own into tools: a linter, dbt, a script in the project. Run it in a folder that is set up with `mcp add`:

1. `mcp custom` creates `.mcp/tools.json`.
2. List your commands in it:
   ```json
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
   ```
3. `mcp custom` again checks the file, shows what each tool runs and asks you to approve them.
4. Restart the app (OpenCode: `opencode service restart`).

| Field | |
|---|---|
| `name` | Lowercase letters, digits and `_`. Not the name of a built-in tool |
| `description` | Tells the AI when to use the tool |
| `command` | The program and its arguments, each as its own text. There is no shell, so `&&`, `*`, `~` and `$HOME` mean nothing special; put such things in a script. A path like `./scripts/check.sh` is relative to the project |
| `timeout` | Seconds, 1–1800. Default 120 |

The commands are fixed: the AI chooses when to run one, not what is in it.

**Approval.** The file decides what runs on your machine, so it only counts once you have approved exactly what is in it. If it changes, by a `git pull` for example, all custom tools are off until you run `mcp custom` again. Windows and WSL each have their own approvals: approve on the side where `mcp` runs.

Approval does not cover what a command starts in turn. If you approve `npm run lint`, the AI can change what `lint` does in `package.json`, if it has the write tools. And it protects against changes through git and the AI's file tools, not against code that already runs with your rights, such as a test the AI wrote.

### What gets written

- `.mcp/config.json` in your project, with the server's name and tool groups. Add `.mcp/` to `.gitignore`. If a folder comes with a `.mcp/` that no app on your machine uses yet (a cloned repo, say), `mcp add` sets it up read-only unless you add `-w`.
- `.mcp/tools.json`, only if you run `mcp custom`. To share your tools with others, commit this one file (`git add -f .mcp/tools.json`); everyone approves it on their own machine. `git_branch` then refuses to switch branches, since it never touches files in `.mcp/`.
- `~/.mcp-add/approvals.json`, with the custom tools you have approved.
- One entry in each app's config, which starts the server built into `mcp`:
  ```json
  "my-project": {
    "command": "/home/you/.local/bin/mcp",
    "args": ["serve", "/home/you/projects/my-project"],
    "env": { "MCP_ADD": "1" }
  }
  ```
  `MCP_ADD` marks the entries that `mcp status` and `mcp remove` manage. In OpenCode's config the entry lives under `mcp.servers` with the executable and its arguments in one `command` array and `MCP_ADD` under `environment`. Everything else in those files is left alone, also fields the app adds to the entry. OpenCode's config may have comments and trailing commas, but `mcp` writes it back as plain JSON. If the file has comments, the original is saved next to it first, as `opencode.jsonc.bak` (or `.bak.2`, `.bak.3`, …; older copies are never overwritten).

| App | Config file |
|---|---|
| Claude Desktop | Windows, the first of these that is in use: `%LOCALAPPDATA%\Claude-Data\claude_…\`, `%LOCALAPPDATA%\Packages\Claude_…\LocalCache\Roaming\Claude\`, `%APPDATA%\Claude\`<br>macOS: `~/Library/Application Support/Claude/` |
| Antigravity | `~/.gemini/config/mcp_config.json` (shared by Antigravity 2.0, IDE and CLI) |
| OpenCode (v2) | `~/.config/opencode/opencode.json` (or `opencode.jsonc`) |

OpenCode v2 is required: v1 keeps its servers in another place in the config.

From WSL, `mcp` finds the Windows apps and starts the server through `wsl.exe`. OpenCode is different, since it often runs in the terminal: if it is installed in WSL, that one is used, even when Windows has it too. To pick the one on Windows, run `mcp add --client opencode --config-path /mnt/c/Users/<you>/.config/opencode/opencode.json`.

### Troubleshooting

- **`mcp` is not recognized** (Windows): close the terminal and open a new one.
- **No app found**: start the app once, then try again.
- **The server doesn't show up in Claude Desktop on Windows**: Claude Desktop has moved its config, and an older one it no longer reads may still be there. `mcp status` says if your servers are in the older one. To see which file the app uses, open Settings → Developer → **Edit Config**; you can name it with `--client claude --config-path <file>`.
- **OpenCode doesn't show new tools**: it keeps servers running in a background service, also after you close it. Run `opencode service restart`. This stops what OpenCode is doing in other windows.
- **The server doesn't start, or a tool fails**: look at the app's log for the server. In Claude Desktop: Settings → Developer → the server → **View logs** (on Windows the file is `%LOCALAPPDATA%\Claude\logs\mcp-server-<name>.log`). Lines from the server start with `mcp serve:`.
- **`js_test`** runs the `test` script with npm, pnpm, yarn or bun, going by `packageManager` in `package.json` or the lock file. It never installs packages: run `npm install` (or the like) yourself first.
- **A tool says `command not found`** (`go`, `npm`, …): the apps start the server without your shell's `PATH`. `mcp` also looks in the usual places (`/usr/local/go/bin`, `~/go/bin`, `~/.local/bin`, nvm, fnm, Volta, …); if the program is elsewhere, link it into one of them, e.g. `sudo ln -s "$(which go)" /usr/local/bin/go`.
- **Install problems on Windows**: see [the Windows troubleshooting guide](docs/install-windows-troubleshooting.md). You can also give it to an AI assistant with a terminal.
- **`mcp version` prints `MCP version …`**, or the installer warns that another `mcp` comes first on your `PATH`: that's the MCP Python SDK's `mcp` command. If you only installed it for `mcp` 0.2 or older, remove it with `python -m pip uninstall mcp`. Otherwise, reinstall this one under another name with `MCP_BIN_NAME=mcp-add` (see below).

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

**Updating:** run the install command again. The apps keep using the old `mcp` until you restart them (OpenCode: `opencode service restart`). On Windows the installer moves a running `mcp.exe` aside to replace it.

**Uninstall:** run `mcp remove` in your projects, then delete `~/.local/bin/mcp`, or on Windows the folder `%LOCALAPPDATA%\Programs\mcp-add`.

### Development and releases

```sh
go test ./...
go build -o ~/.local/bin/mcp ./cmd/mcp
```

The end-to-end tests run the built program the way a user and an app do, with real git, node, Python and older versions of `mcp` (Linux, not WSL):

```sh
git fetch --tags && go test -tags e2e -count=1 -v ./e2e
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
