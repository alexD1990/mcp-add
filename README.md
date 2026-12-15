# mcp-add

Give any project folder its own MCP server in Claude Desktop or Google Antigravity, with one command.

```sh
cd ~/projects/my-repo
mcp add
```

`mcp` writes a small Python MCP server into `.mcp/` in the folder and adds it to Claude Desktop, Antigravity or both: whichever you have installed. After you restart the app, it can read the project, and if you allow it, edit files and make git commits. Nothing outside the folder is reachable.

![mcp add](docs/add.gif)

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
```

![Install](docs/install.gif)

The script downloads the latest release for your OS and CPU, checks its checksum, and puts `mcp` in `~/.local/bin`. It works on Linux, macOS and inside WSL. From WSL, Claude Desktop and Antigravity on the Windows side are found automatically. Without WSL, see [Windows](#windows) below.

To choose a version or another install folder:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_VERSION=v0.1.0 MCP_INSTALL_DIR=/usr/local/bin sh
```

### Windows

In **PowerShell**:

```powershell
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

In **Command Prompt** (cmd):

```bat
powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex"
```

(On a Norwegian keyboard, `\` is the key left of Backspace and `|` is the key left of `1`.)

The script downloads the latest release for your CPU, checks its checksum, puts `mcp.exe` in `%LOCALAPPDATA%\Programs\mcp-add` and adds that folder to your user `PATH`. No administrator rights are needed. **Close the terminal window and open a new one afterwards** (a new tab isn't always enough), then check that it works:

```powershell
mcp version
mcp status
```

`mcp add` needs Python 3.10 or newer. Install it from [python.org](https://www.python.org/downloads/windows/) and tick **Add python.exe to PATH** in the installer. (The `python` that opens the Microsoft Store doesn't count; the install script tells you if no Python is found.)

To choose a version or another folder, set the same variables as for `install.sh` first:

```powershell
$env:MCP_VERSION = "v0.1.0"; $env:MCP_INSTALL_DIR = "C:\tools\mcp"
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

```bat
set MCP_VERSION=v0.1.0
powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex"
```

If something goes wrong, see [Installing on Windows: troubleshooting](docs/install-windows-troubleshooting.md). It's written so you can also hand it to an AI assistant that has a terminal.

To uninstall, delete `%LOCALAPPDATA%\Programs\mcp-add` and remove it from your user `PATH` (Settings → System → About → Advanced system settings → Environment Variables). Run `mcp remove` in your project folders first if you want their servers gone too.

**Other ways to install**

- Download an archive from the [releases page](https://github.com/alexD1990/mcp-add/releases), unpack it, and put `mcp` on your `PATH`.
- With Go 1.22+: `go install github.com/alexD1990/mcp-add/cmd/mcp@latest`

**Requirements**

- Claude Desktop and/or Google Antigravity (2.0, IDE or CLI)
- Python 3.10+ with the `mcp` package (version 1.x). If no Python on your machine has it, `mcp add` offers to install it with pip.

### Command name clash

The command is called `mcp`. Other tools can install a command with the same name. The most likely one is the official MCP Python SDK, which adds an `mcp` command when it's installed with its CLI extra (`pip install "mcp[cli]"`). If you have both, the one that comes first on your `PATH` wins. The installer warns you if that isn't this one.

To check which one you get:

```sh
type -a mcp     # lists every mcp on your PATH; the first one is used
mcp version     # this tool prints "mcp 0.1.0"; the Python SDK prints "MCP version ..."
```

To fix it, pick one of these:

- **Install under another name.** Run the installer with `MCP_BIN_NAME`, then use that name instead of `mcp`:

  ```sh
  curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_BIN_NAME=mcp-add sh
  mcp-add add -w
  mcp-add status
  ```

- **Add an alias.** An alias wins over everything on `PATH`, even inside an active virtualenv:

  ```sh
  echo 'alias mcp="$HOME/.local/bin/mcp"' >> ~/.bashrc && source ~/.bashrc
  ```

- **Put `~/.local/bin` first on `PATH`.** This works until you activate a virtualenv that has its own `mcp`, because activating puts the venv first again:

  ```sh
  echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc && source ~/.bashrc
  ```

If you build from source, choose the name with `-o`: `go build -o ~/.local/bin/mcp-add ./cmd/mcp`.

## Usage

### `mcp add`: a read-only server

Run it in the folder you want Claude to see. The server is named after the folder.

```sh
mcp add
mcp add --name my-name     # pick another server name
mcp add ~/projects/other   # set up another folder without cd-ing there
```

The server gets three tools: `read_file`, `list_directory` and `search_content`. Restart the app afterwards to load it.

`mcp add` finds out which apps you have. With only one, it uses that one. With both Claude Desktop and Antigravity, it asks:

```
Found Claude Desktop and Antigravity. Add the server to:
  1) Both (default)
  2) Claude Desktop
  3) Antigravity
Choice [1]:
```

Press Enter for both. With `-y`, it picks both without asking. To choose up front, use [`--client`](#mcp-add---client-antigravity-or-both).

A server can read everything in its folder, so `mcp add` refuses to run in your home folder, the folder that holds all home folders, or the root of a drive. Run it in a project folder.

### `mcp add -w`: let Claude make changes

![mcp add -w](docs/add-write.gif)

`-w` (or `--write`) adds tools for changing the project:

| Tools | Available |
|---|---|
| `read_file`, `list_directory`, `search_content` | always |
| `write_file`, `edit_file` | with `-w` |
| `git_status`, `git_diff`, `git_log`, `git_commit` | with `-w` |
| `go_build`, `go_test` | with `-w`, when the folder has a `go.mod` |

Claude can never write inside `.git/`, and `git_commit` never pushes.

If you run `mcp add` without `-w` on a folder whose server already has write tools, `mcp` warns you before making it read-only.

### `mcp add --client`: Antigravity, or both

`--client` picks the app, without asking:

```sh
mcp add --client claude               # Claude Desktop only
mcp add --client antigravity          # Google Antigravity only
mcp add --client claude,antigravity   # both
mcp add --client all                  # every supported app that is installed
```

Antigravity 2.0, the Antigravity IDE and the Antigravity CLI share one MCP config, `~/.gemini/config/mcp_config.json`, so one `mcp add` covers all three. If that file doesn't exist yet but Antigravity is installed (`~/.gemini/antigravity*` exists), `mcp` creates it. A config from before Antigravity 2.0 (`~/.gemini/antigravity/mcp_config.json`) is used when it's the only one.

After adding, restart Antigravity, or reload the servers with `/mcp` in the Antigravity CLI.

Both apps run the same `.mcp/server.py`, so the tools are the same in both. Running `mcp add -w` for one of them gives the other the write tools too.

### `mcp remove`: remove a server

![mcp remove](docs/remove.gif)

Removes the folder's server from every app that has it (Claude Desktop and Antigravity) and deletes its `.mcp/` folder. Use `--client` to only look in one of them. It shows what it will remove and asks first. If `.mcp/` holds files that `mcp` didn't create, they are kept.

```sh
mcp remove
mcp remove ~/projects/other
```

### `mcp status`: check that everything is in sync

![mcp status](docs/status.gif)

Lists every server that `mcp add` created, in one table per app (Claude Desktop, Antigravity), and checks that each one still has its `server.py`. Apps that aren't installed are left out; `--client` shows just one. Other servers in your config, such as npx servers, are left out.

The **Tools** column shows what each server can do, read from its `server.py`: `read`, `write` or `read/write`. A `+` means it has more tools, such as git or go:

```
Claude Desktop  config: ~/Library/Application Support/Claude/claude_desktop_config.json

    Server   Tools         Script
  ✓ docs     read          /Users/me/projects/docs/.mcp/server.py
  ✓ my-repo  read/write +  /Users/me/projects/my-repo/.mcp/server.py

  + = more tools (git, go). Run mcp status -v to see them.
```

`mcp status -v` lists every tool under each server:

```
  ✓ my-repo  read/write +  /Users/me/projects/my-repo/.mcp/server.py
      read   read_file, list_directory, search_content
      write  write_file, edit_file
      git    git_status, git_diff, git_log, git_commit
      go     go_build, go_test
```

Tools you add to `server.py` yourself are listed under `other`.

### Cleanup

![mcp status with cleanup](docs/status-cleanup.gif)

`mcp status` flags two kinds of problems:

- **script missing**: an app still has the server, but its `.mcp/` folder has been deleted.
- **not registered in …**: the folder you're in has `.mcp/server.py`, but no app knows about it. This happens if you deleted the server inside the app. It's listed under **This folder**.

If it finds any, it lists exactly what it would remove and asks `Cleanup? [y/N]`. Answering no, or just pressing Enter, changes nothing.

## Flags

| Flag | Commands | What it does |
|---|---|---|
| `-w`, `--write` | `add` | Add write, git and (with `go.mod`) Go tools |
| `--name <name>` | `add`, `remove` | Server name (default: the folder name) |
| `--client <list>` | all | `claude`, `antigravity`, both (`claude,antigravity`) or `all`. Default: the installed apps (`add` asks when there are several) |
| `-v`, `--verbose` | `status` | List every tool under each server |
| `--config-path <path>` | all | Use this config file instead of finding it (`claude_desktop_config.json`, or `mcp_config.json` with `--client antigravity`). Needs a single client |
| `-y`, `--yes` | all | Answer yes to every prompt |

Put flags before the folder: `mcp add -w ~/projects/other`.

## What `mcp add` writes

```
my-repo/
└── .mcp/
    ├── server.py     the MCP server (FastMCP), locked to my-repo/
    └── config.json   a copy of the server entry
```

It also adds an entry under `mcpServers` in `claude_desktop_config.json` and/or Antigravity's `mcp_config.json`, and leaves everything else in those files as it was. Both use the same entry: `{"command": "<python>", "args": ["<folder>/.mcp/server.py"]}`. Inside WSL, when the app's config is on the Windows side, the entry starts the server through `wsl.exe`, so the Windows app can run it.

If `mcp add` can't find an app's config, it asks for the path once and remembers it, per app, in `~/.mcp-add/config.json`.

Since `.mcp/` contains paths for your machine only, you'll usually want it in `.gitignore`.

## Releasing

Releases are built by GoReleaser in GitHub Actions. To publish one:

```sh
git tag v0.1.0
git push origin v0.1.0
```

The workflow builds `mcp` for Linux, macOS and Windows (amd64 and arm64), and attaches the archives and `checksums.txt` to a new release. `install.sh` and `install.ps1` pick up the newest release.

### Testing a pre-release

Work that isn't ready goes on the `dev` branch. Tests run there on Linux and Windows; `main` and pull requests also test on macOS, whose runners often have a long queue. To try a build on another machine without publishing it to everyone, tag it as a pre-release:

```sh
git push origin dev
git tag v0.2.0-rc.1 dev
git push origin v0.2.0-rc.1
```

A tag with a `-` in it (`-rc.1`, `-beta.2`) becomes a GitHub **pre-release**. GitHub never counts a pre-release as the latest release, so the normal install commands keep installing the last stable version. Only someone who asks for the tag gets it.

Install it on the test machine with the scripts from the `dev` branch:

```sh
# Linux, macOS, WSL
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.sh | MCP_VERSION=v0.2.0-rc.1 sh
```

```powershell
# Windows PowerShell
$env:MCP_VERSION = "v0.2.0-rc.1"
irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex
```

```bat
:: Windows cmd
set MCP_VERSION=v0.2.0-rc.1
powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex"
```

For the next try, tag `v0.2.0-rc.2`. When it's ready, merge `dev` into `main` and tag `v0.2.0`. To clean up, delete the pre-releases and their tags on GitHub.

## Development

```sh
go test ./...
go build -o ~/.local/bin/mcp ./cmd/mcp
```

No dependencies outside the Go standard library.

## License

[MIT](LICENSE). Built for my own workflow and shared as-is. Issues and pull requests are welcome, but there are no promises.
