# Changelog

All notable changes to `mcp` are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- `mcp status` shows what each server can do in a new **Tools** column:
  `read`, `write` or `read/write`, with `+` when it has more tools (git, go, …).
  A note under the list says which groups the `+` stands for.
- `mcp status -v` (`--verbose`) lists every tool under each server, grouped
  as read, write, git and go, with a line between servers. Long tool lists
  wrap to the width of the table.
- Tools are read from the `@mcp.tool()` functions in each `server.py`, so
  tools you add yourself are shown too, under `other`.

### Changed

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

[Unreleased]: https://github.com/alexD1990/mcp-add/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/alexD1990/mcp-add/releases/tag/v0.1.0
