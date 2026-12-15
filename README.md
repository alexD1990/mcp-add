# mcp-add

Give any project folder its own MCP server in **Claude Desktop** and **Google Antigravity**, with one command.

`mcp add` writes a small Python MCP server into `.mcp/` in the folder and registers it with the apps you have installed. After you restart the app, its AI can read the project, and if you allow it, edit files and make git commits. Nothing outside the folder is reachable.

| App | Windows | macOS | Linux | WSL |
|---|---|---|---|---|
| Claude Desktop | ✓ (also the Microsoft Store / MSIX version) | ✓ | unofficial builds (`~/.config/Claude`) | ✓ the Windows app |
| Google Antigravity (2.0, IDE and CLI) | ✓ | ✓ | ✓ | ✓ the Windows app |

## Quick start

**1. Install**

macOS, Linux and WSL:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

On Windows, close the terminal and open a new one afterwards, so it picks up the new `PATH`.

**2. Add a server to a project**

```sh
cd ~/projects/my-repo
mcp add
```

```
Found Claude Desktop and Antigravity. Add the server to:
  1) Both (default)
  2) Claude Desktop
  3) Antigravity
Choice [1]:
  Using Python: /usr/bin/python3

✓ my-repo added successfully (read-only).
  Claude Desktop:    /home/me/.config/Claude/claude_desktop_config.json
  Antigravity:       /home/me/.gemini/config/mcp_config.json
  Server script:     /home/me/projects/my-repo/.mcp/server.py

Next steps:
  1. Restart Claude Desktop
  2. Restart Antigravity (or reload with /mcp in the Antigravity CLI)
  3. Look for my-repo in the MCP servers list
```

**3. Restart the app** and ask it about the project, e.g. *"list the files in my-repo"*.

You need **Python 3.10 or newer**. If no Python has the `mcp` package, `mcp add` offers to install it with pip.

## Install

### macOS, Linux and WSL

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
```

The script downloads the latest release for your OS and CPU, checks its checksum, and puts `mcp` in `~/.local/bin`. Inside WSL, Claude Desktop and Antigravity on the Windows side are found automatically, and their servers are started through `wsl.exe`.

To choose a version, an install folder or another command name:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_VERSION=v0.2.0 MCP_INSTALL_DIR=/usr/local/bin sh
```

### Windows

In **PowerShell** (Start menu → Terminal):

```powershell
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

In **Command Prompt** (cmd):

```bat
powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex"
```

The script downloads the latest release for your CPU, checks its checksum, puts `mcp.exe` in `%LOCALAPPDATA%\Programs\mcp-add` and adds that folder to your user `PATH`. It needs no administrator rights and works in Windows PowerShell 5.1 and PowerShell 7.

**Close the terminal window and open a new one** (a new tab isn't always enough), then check:

```powershell
mcp version
mcp status
```

Install Python from [python.org](https://www.python.org/downloads/windows/) and tick **Add python.exe to PATH**. The `python` that opens the Microsoft Store doesn't count; the install script warns you if it finds no real Python.

To choose a version or folder, set the variables first:

```powershell
$env:MCP_VERSION = "v0.2.0"; $env:MCP_INSTALL_DIR = "C:\tools\mcp"
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

Something not working? See [Installing on Windows: troubleshooting](docs/install-windows-troubleshooting.md). It's written so you can also hand it to an AI assistant that has a terminal.

### Variables

Both install scripts read the same variables:

| Variable | Default | |
|---|---|---|
| `MCP_VERSION` | latest stable release | A tag, e.g. `v0.2.0` or a pre-release like `v0.2.0-rc.3` |
| `MCP_INSTALL_DIR` | `~/.local/bin` / `%LOCALAPPDATA%\Programs\mcp-add` | Where the program goes |
| `MCP_BIN_NAME` | `mcp` | The command name, see [Command name clash](#command-name-clash) |

### Other ways to install

- Download an archive from the [releases page](https://github.com/alexD1990/mcp-add/releases), unpack it, and put `mcp` (or `mcp.exe`) on your `PATH`.
- With Go 1.22+: `go install github.com/alexD1990/mcp-add/cmd/mcp@latest`

### Command name clash

The command is called `mcp`. The official MCP Python SDK also installs an `mcp` command when it's installed with its CLI extra (`pip install "mcp[cli]"`). If you have both, the one first on your `PATH` wins. Both install scripts warn you when that isn't this one.

To check which one you get:

```sh
type -a mcp     # macOS, Linux: every mcp on PATH, first one wins
where mcp       # Windows
mcp version     # this tool prints "mcp 0.2.0"; the Python SDK prints "MCP version ..."
```

To fix it, pick one:

- **Install under another name**, then use that name instead of `mcp`:

  ```sh
  curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_BIN_NAME=mcp-add sh
  ```

  ```powershell
  $env:MCP_BIN_NAME = "mcp-add"; irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
  ```

- **Add an alias** (macOS, Linux). It wins over everything on `PATH`, even in a virtualenv:

  ```sh
  echo 'alias mcp="$HOME/.local/bin/mcp"' >> ~/.bashrc && source ~/.bashrc
  ```

- **Put `~/.local/bin` first on `PATH`**. This works until you activate a virtualenv with its own `mcp`:

  ```sh
  echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.bashrc && source ~/.bashrc
  ```

### Uninstall

Run `mcp remove` in each project folder first if you want their servers gone too. Then:

- **macOS, Linux, WSL:** `rm ~/.local/bin/mcp`
- **Windows:** delete `%LOCALAPPDATA%\Programs\mcp-add` and remove it from your user `PATH` (Settings → System → About → Advanced system settings → Environment Variables).

## Usage

### `mcp add`: a read-only server

Run it in the folder you want the AI to see. The server is named after the folder.

```sh
mcp add
mcp add --name my-name     # another server name
mcp add ~/projects/other   # another folder, without cd-ing there
```

The server gets three tools: `read_file`, `list_directory` and `search_content`.

**Which app?** `mcp add` looks for Claude Desktop and Antigravity. With one of them, it uses that one. With both, it asks (see [Quick start](#quick-start)): press Enter for both, or pick one. `-y` picks both without asking, and [`--client`](#--client-choose-the-app) chooses up front. An app counts as installed once it has been started at least once.

**Not your home folder.** A server can read everything in its folder, so `mcp add` refuses to run in your home folder, the folder holding all home folders (`C:\Users`, `/home`, `/Users`) or the root of a drive:

```
Error: /home/me is your home folder. A server there could read everything in it.
  Go to a project folder and run mcp add there, e.g.:
    mkdir my-project && cd my-project && mcp add
```

### `mcp add -w`: let the AI make changes

`-w` (or `--write`) adds tools for changing the project:

| Tools | Available |
|---|---|
| `read_file`, `list_directory`, `search_content` | always |
| `write_file`, `edit_file` | with `-w` |
| `git_status`, `git_diff`, `git_log`, `git_commit` | with `-w` |
| `go_build`, `go_test` | with `-w`, when the folder has a `go.mod` |

The server can never write inside `.git/`, and `git_commit` never pushes.

If you run `mcp add` without `-w` on a folder whose server has write tools, `mcp` warns you before making it read-only. Both apps run the same `.mcp/server.py`, so they always get the same tools.

### `--client`: choose the app

```sh
mcp add --client claude               # Claude Desktop only
mcp add --client antigravity          # Antigravity only
mcp add --client claude,antigravity   # both
mcp add --client all                  # every supported app that is installed
```

`--client` works on `remove` and `status` too, to look at one app only.

Where `mcp` finds each app's config:

| App | Config file |
|---|---|
| Claude Desktop | Windows: `%APPDATA%\Claude\claude_desktop_config.json`, or for the Microsoft Store version `%LOCALAPPDATA%\Packages\Claude_…\LocalCache\Roaming\Claude\…`<br>macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`<br>Linux: `~/.config/Claude/claude_desktop_config.json` |
| Antigravity | `~/.gemini/config/mcp_config.json` (`%USERPROFILE%\.gemini\config\…` on Windows), shared by Antigravity 2.0, the IDE and the CLI. A pre-2.0 `~/.gemini/antigravity/mcp_config.json` is used when it's the only one. |

If an app has been started but has no config file yet, `mcp` creates it. If it can't find an app at all, start the app once, or give the path with `--client` and `--config-path`.

After a change, restart the app. In the Antigravity CLI, `/mcp` reloads the servers without a restart.

### `mcp remove`: remove a server

```sh
mcp remove
mcp remove ~/projects/other
```

```
This will remove:
  - my-repo from Claude Desktop
  - my-repo from Antigravity
  - /home/me/projects/my-repo/.mcp/
Remove? [y/N]
```

It removes the folder's server from every app that has it and deletes its `.mcp/` folder. Files in `.mcp/` that `mcp` didn't create are kept. With `--client`, only that app's entry goes, and `.mcp/` stays if the other app still uses it.

### `mcp status`: check that everything is in sync

```
Claude Desktop  config: /home/me/.config/Claude/claude_desktop_config.json

    Server   Tools         Script
  ✓ docs     read          /home/me/projects/docs/.mcp/server.py
  ✓ my-repo  read/write +  /home/me/projects/my-repo/.mcp/server.py

Antigravity  config: /home/me/.gemini/config/mcp_config.json

    Server   Tools         Script
  ✓ my-repo  read/write +  /home/me/projects/my-repo/.mcp/server.py

  + = more tools (git, go). Run mcp status -v to see them.

✓ All in sync.
```

One table per installed app, listing the servers `mcp add` made. Other servers in the configs, such as npx or uvx servers, are left out and never touched.

The **Tools** column shows what each server can do, read from its `server.py`: `read`, `write` or `read/write`, with `+` for more (git, go). `mcp status -v` lists every tool:

```
  ✓ my-repo  read/write +  /home/me/projects/my-repo/.mcp/server.py
      read   read_file, list_directory, search_content
      write  write_file, edit_file
      git    git_status, git_diff, git_log, git_commit
      go     go_build, go_test
```

Tools you add to `server.py` yourself are listed under `other`.

### Cleanup

`mcp status` also flags what's out of sync:

- **script missing**: an app still has the server, but its `.mcp/` folder is gone.
- **not registered in …**: the folder you're in has `.mcp/server.py`, but no app knows about it, for example because you deleted the server inside the app. It's listed under **This folder**.

```
Claude Desktop  config: /home/me/.config/Claude/claude_desktop_config.json

    Server   Tools         Script
  ✗ docs     -             /home/me/projects/docs/.mcp/server.py  script missing
  ✓ my-repo  read/write +  /home/me/projects/my-repo/.mcp/server.py

This folder

    Server   Tools         Script
  ✗ old      read/write +  /home/me/projects/old/.mcp/server.py  not registered in Claude Desktop or Antigravity

Cleanup will remove:
  - docs from Claude Desktop
  - /home/me/projects/old/.mcp/
Cleanup? [y/N]
```

Answering no, or just pressing Enter, changes nothing.

## Flags

| Flag | Commands | What it does |
|---|---|---|
| `-w`, `--write` | `add` | Add write, git and (with `go.mod`) Go tools |
| `--name <name>` | `add`, `remove` | Server name (default: the folder name) |
| `--client <list>` | all | `claude`, `antigravity`, `claude,antigravity` or `all`. Default: the installed apps; `add` asks when there are several |
| `-v`, `--verbose` | `status` | List every tool under each server |
| `--config-path <path>` | all | Use this config file instead of finding it. Needs a single `--client` |
| `-y`, `--yes` | all | Answer yes to every prompt (and "both" for the app) |

Put flags before the folder: `mcp add -w ~/projects/other`.

## What `mcp add` writes

```
my-repo/
└── .mcp/
    ├── server.py     the MCP server (FastMCP), locked to my-repo/
    └── config.json   a copy of the server entry
```

It also adds an entry under `mcpServers` in each app's config and leaves everything else in those files as it was:

```json
{ "command": "/usr/bin/python3", "args": ["/home/me/projects/my-repo/.mcp/server.py"] }
```

Inside WSL, when the app's config is on the Windows side, the entry starts the server through `wsl.exe` instead.

If you type a config path at a prompt, `mcp` remembers it per app in `~/.mcp-add/config.json`.

Since `.mcp/` holds paths for your machine only, you'll usually want it in `.gitignore`.

## Releasing

Releases are built by GoReleaser in GitHub Actions. To publish one:

```sh
git tag v0.2.0
git push origin v0.2.0
```

The workflow builds `mcp` for Linux, macOS and Windows (amd64 and arm64) and attaches the archives and `checksums.txt` to a new release. `install.sh` and `install.ps1` pick up the newest stable release.

### Testing a pre-release

Work that isn't ready goes on the `dev` branch. Tests run there on Linux and Windows; `main` and pull requests also test on macOS, whose runners often have a long queue. To try a build on another machine without publishing it to everyone, tag a pre-release:

```sh
git push origin dev
git tag v0.3.0-rc.1 dev
git push origin v0.3.0-rc.1
```

A tag with a `-` in it (`-rc.1`, `-beta.2`) becomes a GitHub **pre-release**. GitHub never counts a pre-release as the latest release, so the normal install commands keep installing the last stable version. Install it on the test machine with the scripts from `dev`:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.sh | MCP_VERSION=v0.3.0-rc.1 sh
```

```powershell
$env:MCP_VERSION = "v0.3.0-rc.1"; irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex
```

When it's ready, merge `dev` into `main` and tag the release. Delete the pre-releases and their tags on GitHub to clean up.

## Development

```sh
go test ./...
go build -o ~/.local/bin/mcp ./cmd/mcp
```

No dependencies outside the Go standard library.

## License

[MIT](LICENSE). Built for my own workflow and shared as-is. Issues and pull requests are welcome, but there are no promises.
