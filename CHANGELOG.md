# Changelog

All notable changes to `mcp` are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- `mcp serve [dir]`: a built-in MCP server in Go, so the server no longer
  needs Python or the `mcp` package. It has the same tools as the generated
  `server.py`, with the same descriptions. `mcp add` doesn't use it yet; to
  try it, point an app's entry for a folder at
  `{"command": "/path/to/mcp", "args": ["serve", "/path/to/folder"]}`. It
  reads the tool groups from `.mcp/config.json` (`"groups": [...]`), or, for
  a folder set up by an older `mcp add`, from the tools in its `server.py`.
- The built-in server refuses to write inside `.mcp/` as well as `.git/`,
  also through symlinks inside the folder, so a server with write tools
  can't give itself more tools.
- `git_commit` refuses `.` (the whole folder) and takes paths literally, so
  `*.json` is a file name and not a pattern.
- `edit_file` matches `\n` in `old_text` against files with `\r\n` line
  endings, and keeps the file's line endings and bytes outside the edit.
- Commands are killed with everything they started when they time out or
  the app cancels the call.

### Changed

- Go 1.24 or newer is needed to build (`os.Root`).

## [0.2.0] - 2026-12-15

Tested on Windows 11 (no WSL) with Claude Desktop (MSIX) and Antigravity,
and in WSL against the Windows apps.

### Added

- Google Antigravity support. `mcp add --client antigravity` adds the server
  to `~/.gemini/config/mcp_config.json`, the config shared by Antigravity 2.0,
  the Antigravity IDE and the Antigravity CLI. The file is created if
  Antigravity is installed but has no MCP config yet, and the pre-2.0
  `~/.gemini/antigravity/mcp_config.json` is used when it's the only one.
- `--client` on every command: `claude`, `antigravity`, `claude,antigravity`
  or `all`.
- `mcp status` shows one table per app, and `mcp remove` removes the server
  from every app that has it.
- `install.ps1`: install on Windows without WSL, from PowerShell or cmd. Puts
  `mcp.exe` in `%LOCALAPPDATA%\Programs\mcp-add`, adds it to the user `PATH`
  and warns when no Python is found.
- Tags like `v0.2.0-rc.1` are published as GitHub pre-releases, which the
  install scripts only install when asked for by `MCP_VERSION`.
- Tests run on Linux, macOS and Windows, on `main` and `dev`.
- Claude Desktop is found under any MSIX package name
  (`%LOCALAPPDATA%\Packages\*Claude_*`), not just one hard-coded name.
- When Claude Desktop has been started but has no
  `claude_desktop_config.json` yet, `mcp` creates it, instead of asking you
  to open Settings → Developer → Edit Config first.
- A clearer error when no supported app is found.
- `mcp add` without `--client` uses the apps you have installed: the only
  one, or, with both, it asks which (Enter or `-y` means both).
- `mcp add` refuses to run in your home folder, the folder holding all home
  folders, or a drive root, since the server could read everything there.
- `mcp status` shows what each server can do in a new **Tools** column:
  `read`, `write` or `read/write`, with `+` when it has more tools (git, go, …).
  A note under the list says which groups the `+` stands for.
- `mcp status -v` (`--verbose`) lists every tool under each server, grouped
  as read, write, git and go, with a line between servers. Long tool lists
  wrap to the width of the table.
- Tools are read from the `@mcp.tool()` functions in each `server.py`, so
  tools you add yourself are shown too, under `other`.

### Changed

- `--config-path` applies to one client; combine it with `--client
  antigravity` for an Antigravity config.
- Config paths entered at the prompt are saved per app in
  `~/.mcp-add/config.json` (`{"config_path": {"claude-desktop": …,
  "antigravity": …}}`). An older single saved path still works for Claude
  Desktop.
- A `.mcp/` folder that no app knows about is listed under **This folder**.
- `mcp status` now prints a header row (Server, Tools, Script) and labels the
  Claude Desktop config path with `config:`.
- A `.mcp/` folder that isn't registered in Claude Desktop is now listed by
  its `server.py` path, like the other servers.

## [0.1.0] - 2026-11-30

### Added

- `mcp add`: create a read-only MCP server in `.mcp/` for a folder and add it
  to Claude Desktop.
- `mcp add -w`: also add write, git and (with `go.mod`) Go tools.
- `mcp remove`: remove a folder's server from Claude Desktop and delete its
  `.mcp/` folder.
- `mcp status`: list servers made by `mcp add`, flag those out of sync and
  offer to clean up.
- Install script for Linux, macOS and WSL.

[Unreleased]: https://github.com/alexD1990/mcp-add/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/alexD1990/mcp-add/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/alexD1990/mcp-add/releases/tag/v0.1.0
