# Changelog

All notable changes to `mcp` are listed here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.5.1] - 2026-12-28

### Security

- `.mcp/config.json` tool groups beyond `read` and `git_read` now require
  out-of-tree approval in `~/.mcp-add/approvals.json`, recorded by `mcp add -w`
  (and cleared by `mcp remove`). Unapproved or modified configs are restricted
  to read-only tools by `mcp serve` and flagged in `mcp status`. **Existing
  projects using `-w` must run `mcp add -w` once after upgrading** to approve
  their `.mcp/config.json`.
- `read_file` and `search_content` now refuse `.git/` and common secret files
  (`.env`, `.env.*` except `.env.example`/`.env.sample`/`.env.template`,
  `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa`, `id_ed25519`, `id_ecdsa`,
  `id_dsa`, `.npmrc`, `.netrc`, `.pypirc`, and `credentials.json`).
- `mcp serve` and `mcp add` refuse symlinked `.mcp/` directories and files,
  cap `.mcp/config.json` and `.mcp/server.py` at 64 KiB, strip control
  characters from server and tool names, and never trust Python commands from
  `.mcp/config.json`.
- `git_commit` and `git_branch` delete now disable repository hooks
  (`core.hooksPath=/dev/null`), `git_branch` checks Windows 8.3 short-name
  aliases against protected paths, and Windows `.bat`/`.cmd` execution rejects
  unsafe shell metacharacters including `\r` and `\n`.
- Release artifacts now include GitHub build provenance attestations for
  `checksums.txt`, verified by `install.sh` and `install.ps1` when an
  authenticated `gh` CLI with attestation support is available.

### Fixed

- OpenCode: `mcp add`, `mcp status`, `mcp remove`, and `mcp custom` now note
  how to restart OpenCode's background service so config changes take effect.

## [0.5.0] - 2026-12-22

### Added

- OpenCode support: `mcp add`, `mcp status` and `mcp remove` manage servers in
  `~/.config/opencode/opencode.json` (or `.jsonc`, including comments and
  trailing commas) under `mcp.servers`. Use `--client opencode` to pick it
  explicitly; it is detected and offered like the other clients. Requires
  OpenCode v2.
- OpenCode's config is written back as plain JSON. When it has comments, the
  original is first saved next to it as `opencode.jsonc.bak` (never overwriting
  an older copy), and `mcp` says where. If the copy can't be made, the config is
  left unchanged.
- Inside WSL, an OpenCode installed in WSL is preferred to one on Windows.
  Claude Desktop and Antigravity are still looked for on Windows first.
- `move_file` and `delete_file` (with `-w`): move, rename or delete one regular
  file. `move_file` creates missing folders and never overwrites; neither works
  on folders, symlinks or anything in `.git/` or `.mcp/`. **Servers that already
  have the write tools get these two when `mcp` is upgraded**, without running
  `mcp add` again.
- `js_test` (`js` group) for JavaScript and TypeScript: runs the `test` script in
  `package.json` with the project's package manager (npm, pnpm, yarn or bun).
  `mcp add -w` adds it when there is such a script; **run `mcp add -w` again in
  projects you set up earlier.**
- `mcp custom`: make your own commands into tools. It creates `.mcp/tools.json`,
  checks it, shows what each tool runs and asks for approval. Custom tools are
  off until you approve them, and again whenever the file changes. Existing
  projects need no changes, and `.mcp/config.json` keeps its format.
- `mcp add -w` says when the AI can now change files and run the project's tests.

### Fixed

- Claude Desktop on Windows: when an older config is left behind in
  `%APPDATA%\Claude`, `mcp` now uses the one that the packaged (MSIX) app reads,
  in `%LOCALAPPDATA%\Claude-Data` or `%LOCALAPPDATA%\Packages`. Before, `mcp add`
  reported success but the server never showed up. `mcp status` tells when
  servers are still in the older config, and offers to remove them.
- `git_branch` could switch to a branch with files in `.mcp/`, which it is meant
  to refuse, when the branch was only on a remote, shared its name with a tag,
  was given as `a...b` in `from`, or had a very long file list. It now checks
  every file of exactly the commit it switches to, and refuses when it can't.
- Long output from `go_build`, `go_test`, `pytest` and `js_test` lost its end,
  where the failures and totals are. Now the middle is left out instead, with a
  note that says how much.

### Changed

- Programs are looked for in more places when they aren't on the app's `PATH`:
  nvm, fnm, Volta, mise, asdf, bun and pnpm folders, and the usual ones on
  Windows. Inside WSL, a Linux program is preferred to a Windows one.
- `.mcp/config.json` may contain the new `js` group. `mcp` 0.4.0 and older refuse
  to start a server with it, which matters when the same folder is used from both
  Windows and WSL: upgrade `mcp` on both sides.
- Building from source needs Go 1.26.

## [0.4.0] - 2026-12-19

### Added

- `list_directory`: optional `depth` (1–5) and `glob` filename filter, skipping
  build/cache directories (`node_modules`, `.git`, …) and symlinked directories
  on recursive listing, capped at 200 entries.
- `read_file`: optional 1-based `start_line` and `end_line` parameters, with a
  default 500-line cap on large files (small files without a range are returned
  byte-exact).
- `search_content`: optional `glob` filename filter, clipping of long single
  lines around the match (250 runes), and a 100-hit cap with a count of
  remaining matches.
- `edit_file`: atomic `edits` list for applying multiple replacements in one
  call, and 1-based line numbers in the error message when `old_text` matches
  more than once.
- `git_diff` and `git_log`: optional `path` filter (literal pathspec after `--`)
  and optional `ref` on `git_diff` (with flag-injection checks).
- `git_branch` (with `-w`): list, switch, create (with optional `from`), or
  safely delete (`git branch -d`, never `-D`) local branches without pushing
  (requires the server folder to be the git repository root and refuses
  switches touching `.mcp/` or `.git/`).
- `go_test`: optional `path` (package directory or `...` pattern) and `filter`
  (`-run=...`) arguments.
- `pytest` tool (`python` group): automatically added by `mcp add -w` in Python
  projects (`pyproject.toml`, `pytest.ini`, `conftest.py`, `setup.py`,
  `setup.cfg`, `tox.ini`, or `requirements*.txt` alongside a `tests/`/`test/`
  folder), resolving project `.venv`/`venv` first, then `uv` (when `uv.lock`
  is present), then global `pytest`/`python -m pytest`, with optional `path`
  (including `file.py::test_name` node IDs) and `filter` (`-k=...`).

### Changed

- `mcp add` (without `-w`) now automatically includes read-only git tools
  (`git_status`, `git_diff`, `git_log` via the `git_read` group) when the
  folder is a git repo; `mcp add -w` upgrades to the full `git` group.
- `read_file` now applies a default 500-line / 50,000-character cap on large
  files, reporting the exact last displayed line with `start_line`/`end_line`
  pagination and a reminder to use `edit_file` rather than `write_file` on
  partial reads.
- `search_content` now caps results at 100 hits (counting up to `500+`
  remaining matches) and rejects an empty `query`.
- Existing servers with the `git` group (including upgraded v0.2 `server.py`
  servers) now also receive `git_branch` (restricted to the git repository
  root, with `.mcp/` protection).
- `.mcp/config.json` written by `v0.4.0` may contain the new `git_read` and
  `python` group names (requires `mcp` `v0.4.0+` if the same folder is shared
  across environments such as Windows and WSL).

### Security

- Git read commands (`git_status`, `git_diff`, `git_log`) run with
  `--no-optional-locks`, `-c core.fsmonitor=false`, `-c diff.external=` (plus
  `--no-ext-diff --no-textconv --relative` on `git_diff`), and are always
  scoped to the server folder with `-- .` when no `path` is given.
- `git_branch` requires the server folder to be the git repository root for
  mutating actions, disables hooks during `git switch`, and refuses branch
  switches when `.mcp/` or `.git/` is tracked in the current index or target
  ref.
- Command semaphore slots are acquired before taking `fsMu`/`gitMu` so queued
  commands never block file reads; `pytest` prefixes path targets with `./`
  and passes `-k=<filter>`; `list_directory` honours cancellation and caps
  recursive traversal at 10,000 visited entries.

## [0.3.1] - 2026-12-17

### Fixed

- `mcp serve`: serialize concurrent `write_file`/`edit_file` and `git_*`
  calls (and cap concurrent external commands) so parallel edits to the
  same file don't lose changes and `git` doesn't collide on
  `.git/index.lock`.
- `git_commit`: use `git commit --only` for the requested paths so
  pre-staged files in the user's index are never pulled in, and check
  subdirectories recursively before staging.
- `read_file`, `edit_file`, `search_content`, and command output: enforce
  size bounds (16 MiB file limit, 1 MiB output buffer per stream, early
  stop at the 50,000-char limit), stream line scanning, skip more build/cache
  directories (`target`, `build`, `out`, `.next`, `vendor`, ...), and reject
  UTF-32 BOM / NUL-byte binary files.
- Windows path checks & process cleanup: block trailing dots/spaces on new
  paths (such as `.mcp.` / `.git.`), re-check paths after creating parent
  folders, and kill child process trees on timeout/cancellation via
  `taskkill /F /T`.
- `mcp serve` protocol: keep responses intact when a client reuses a
  request `id` concurrently, and return `-32600` on invalid requests missing
  `method`.
- WSL/Windows separation: `mcp remove`, `mcp add`, and `mcp status`
  upgrades never delete or silently overwrite entries belonging to the
  other side of WSL, and `mcp remove --name` never deletes third-party
  entries.
- WSL detection & symlinks: filter out Windows system folders (`Public`,
  `Default`, ...), prioritize the matching `$USER` profile, support custom
  WSL mount roots, omit `-d` when `WSL_DISTRO_NAME` is unset, and match
  folders via `os.SameFile` / `EvalSymlinks`.
- `mcp status` Python upgrades now repoint all installed apps (not only the
  one passed to `--client`), label incomplete built-in groups accurately,
  and preserve the entry's server name.
- `mcp add` re-run in an already-registered folder reuses the registered
  apps without asking which app to use again; config writes follow dangling
  symlinks and retry transient Windows file locks.
- `install.sh` / `install.ps1` and docs: resolve `latest` via GitHub HTTP
  redirects before falling back to the rate-limited API, accept
  `MCP_VERSION` without a leading `v`, handle `.exe` in `MCP_BIN_NAME`,
  suggest `~/.zshrc` on `zsh`/macOS, and point the Windows troubleshooting
  guide at the latest stable release.

## [0.3.0] - 2026-12-17

The server is now built into `mcp`. Python is no longer needed.

Tested on Linux, macOS (CI), WSL (Ubuntu 22.04) and Windows 11 without
WSL, with Claude Desktop and Antigravity, including moving three existing
Python servers to the built-in one.

### Added

- `mcp serve [dir]`: a built-in MCP server in Go, so the server no longer
  needs Python or the `mcp` package. It has the same tools as the generated
  `server.py`, with the same descriptions. The apps start it; `mcp add`
  writes the entry:
  `{"command": "/path/to/mcp", "args": ["serve", "/path/to/folder"], "env": {"MCP_ADD": "1"}}`.
  It reads the tool groups from `.mcp/config.json` (`"groups": [...]`), or,
  for a folder set up by an older `mcp add`, from the tools in its
  `server.py`.
- Servers set up by an older `mcp add` are switched to the built-in server
  by `mcp add` in the folder, without asking, or by `mcp status` (asks). The
  tool groups are kept, every app that ran the old `server.py` is updated,
  and the file is kept as `.mcp/server.py.old`. A `server.py` with tools of
  your own stays on Python; one with only part of a group is asked about.
- `mcp status` offers to point servers at the `mcp` you run when the one
  they start has moved (**mcp not found**).
- `mcp status` and `mcp remove` leave entries for the other side of WSL
  alone (shown with `·`) instead of calling them stale.
- The server finds `go`, `git` and other commands in the usual install
  folders (`/usr/local/go/bin`, `~/go/bin`, `~/.local/bin`, …) when the app
  starts it without a login shell's `PATH`, as `wsl.exe -e` does.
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

- `mcp add` writes `.mcp/config.json` in a new format,
  `{"version": 2, "name": ..., "groups": [...]}`, and no `server.py`.
- `mcp add` can be run again any time: it only adds tool groups (`-w`),
  never takes them away, and no longer asks to overwrite `server.py`. An
  entry that is already this folder's server is updated without asking and
  keeps fields the app added (such as Antigravity's `"disabled": true`).
- A folder with a `.mcp/` that no app on this machine uses yet (a cloned
  repo, say) is set up read-only, unless `-w` is given. This holds with `-y`
  too.
- `mcp status` shows each server's folder (column **Folder**, was
  **Script**), and asks about cleanup, moved binaries and Python servers
  one at a time.
- `install.ps1`: no longer checks for Python. When `mcp.exe` is running
  (the apps keep `mcp serve` running), it is moved aside so the update can
  go ahead; the apps use the new version after a restart.
- Go 1.24 or newer is needed to build (`os.Root`).

### Removed

- The generated Python server (`.mcp/server.py`) and the Python check and
  `pip install "mcp<2"` in `mcp add`.

### Fixed

- `mcp status` on Windows no longer offers to delete servers that were set
  up from WSL (and the other way round) as "script missing".
- Files saved as UTF-16 (what Windows PowerShell 5.1 writes with `Out-File`
  or `>`) or as UTF-8 with a byte order mark are read and searched as text,
  and `edit_file` writes them back in the same encoding. Before, they came
  out with a stray character and a null between every letter, and
  `search_content` skipped them.
- The install scripts' warning about another `mcp` on `PATH` links to the
  README's Troubleshooting section, which now also says how to remove the
  MCP Python SDK's `mcp` if you only had it for an older `mcp`.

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

[Unreleased]: https://github.com/alexD1990/mcp-add/compare/v0.5.0...HEAD
[0.5.0]: https://github.com/alexD1990/mcp-add/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/alexD1990/mcp-add/compare/v0.3.1...v0.4.0
[0.3.1]: https://github.com/alexD1990/mcp-add/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/alexD1990/mcp-add/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/alexD1990/mcp-add/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/alexD1990/mcp-add/releases/tag/v0.1.0
