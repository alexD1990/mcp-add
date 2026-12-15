# mcp-add

Give any project folder its own MCP server in Claude Desktop, with one command.

```sh
cd ~/projects/my-repo
mcp add
```

`mcp` writes a small Python MCP server into `.mcp/` in the folder and adds it to Claude Desktop. After you restart Claude, it can read the project, and if you allow it, edit files and make git commits. Nothing outside the folder is reachable.

![mcp add](docs/add.gif)

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | sh
```

![Install](docs/install.gif)

The script downloads the latest release for your OS and CPU, checks its checksum, and puts `mcp` in `~/.local/bin`. On Windows, run it inside WSL. Claude Desktop on Windows is found automatically.

To choose a version or another install folder:

```sh
curl -fsSL https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.sh | MCP_VERSION=v0.1.0 MCP_INSTALL_DIR=/usr/local/bin sh
```

**Other ways to install**

- Download an archive from the [releases page](https://github.com/alexD1990/mcp-add/releases), unpack it, and put `mcp` on your `PATH`.
- With Go 1.22+: `go install github.com/alexD1990/mcp-add/cmd/mcp@latest`

**Requirements**

- Claude Desktop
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

The server gets three tools: `read_file`, `list_directory` and `search_content`. Restart Claude Desktop afterwards to load it.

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

### `mcp remove`: remove a server

![mcp remove](docs/remove.gif)

Removes the folder's server from Claude Desktop and deletes its `.mcp/` folder. It shows what it will remove and asks first. If `.mcp/` holds files that `mcp` didn't create, they are kept.

```sh
mcp remove
mcp remove ~/projects/other
```

### `mcp status`: check that everything is in sync

![mcp status](docs/status.gif)

Lists every server in Claude Desktop that `mcp add` created, and checks that each one still has its `server.py`. Other servers in your config, such as npx servers, are left out.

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

- **script missing**: Claude Desktop still has the server, but its `.mcp/` folder has been deleted.
- **not registered in Claude Desktop**: the folder you're in has `.mcp/server.py`, but Claude Desktop doesn't know about it. This happens if you deleted the server inside Claude.

If it finds any, it lists exactly what it would remove and asks `Cleanup? [y/N]`. Answering no, or just pressing Enter, changes nothing.

## Flags

| Flag | Commands | What it does |
|---|---|---|
| `-w`, `--write` | `add` | Add write, git and (with `go.mod`) Go tools |
| `--name <name>` | `add`, `remove` | Server name (default: the folder name) |
| `-v`, `--verbose` | `status` | List every tool under each server |
| `--config-path <path>` | all | Use this `claude_desktop_config.json` instead of finding it |
| `-y`, `--yes` | all | Answer yes to every prompt |

Put flags before the folder: `mcp add -w ~/projects/other`.

## What `mcp add` writes

```
my-repo/
└── .mcp/
    ├── server.py     the MCP server (FastMCP), locked to my-repo/
    └── config.json   a copy of the server entry
```

It also adds an entry under `mcpServers` in `claude_desktop_config.json` and leaves everything else in that file as it was. Inside WSL, the entry starts the server through `wsl.exe`, so Claude Desktop on Windows can run it.

If `mcp add` can't find the Claude Desktop config, it asks for the path once and remembers it in `~/.mcp-add/config.json`.

Since `.mcp/` contains paths for your machine only, you'll usually want it in `.gitignore`.

## Releasing

Releases are built by GoReleaser in GitHub Actions. To publish one:

```sh
git tag v0.1.0
git push origin v0.1.0
```

The workflow builds `mcp` for Linux, macOS and Windows (amd64 and arm64), and attaches the archives and `checksums.txt` to a new release. `install.sh` picks up the newest release.

## Development

```sh
go test ./...
go build -o ~/.local/bin/mcp ./cmd/mcp
```

No dependencies outside the Go standard library.

## License

[MIT](LICENSE). Built for my own workflow and shared as-is. Issues and pull requests are welcome, but there are no promises.
