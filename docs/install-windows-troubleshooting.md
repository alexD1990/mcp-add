# Installing mcp-add on Windows: steps and troubleshooting

Written so a person **or an AI agent with a terminal** (Gemini in Antigravity,
Claude, Copilot, ...) can follow it on a Windows machine without WSL.

Agents: run the commands in **PowerShell**, one step at a time, read the
output, and use the table in step 5 when something fails. Do not disable
antivirus, change execution policy for the machine, or run anything as
administrator. Everything here works as a normal user.

## 1. Check the basics

```powershell
$PSVersionTable.PSVersion
$env:PROCESSOR_ARCHITECTURE
Test-Path "$env:APPDATA\Claude"
Test-Path "$env:USERPROFILE\.gemini"
```

- No Python is needed: the server is built into `mcp.exe`.
- `Claude` / `.gemini` show whether Claude Desktop and Antigravity have been
  started at least once. Start each app once if they are `False`.

## 2. Check that the release exists

```powershell
$r = Invoke-RestMethod "https://api.github.com/repos/alexD1990/mcp-add/releases/latest" -Headers @{ 'User-Agent' = 'mcp-add' }
$r.tag_name; $r.assets.name
```

Expect `mcp_<version>_windows_amd64.zip` (or `_arm64`) and `checksums.txt`
in the list.

## 3. Install

```powershell
irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
```

Then **open a new PowerShell window** (PATH changes only reach new windows) and run:

```powershell
mcp version     # should print: mcp <version>
mcp status
```

To test a pre-release instead of the latest stable release, set `MCP_VERSION`
and use the script from `dev`:

```powershell
$env:MCP_VERSION = "vX.Y.Z-rc.1"
irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex
```

## 4. Try it

```powershell
mkdir "$env:USERPROFILE\Documents\mcp-test" -Force; cd "$env:USERPROFILE\Documents\mcp-test"
"hello" | Out-File README.md
mcp add --client all
mcp status
```

Restart Claude Desktop and Antigravity. Both should list a server named `mcp-test`.

## 5. If something fails

| Symptom | Likely cause | Fix |
|---|---|---|
| `irm` gives **404** | URL typo, or a pre-release script was requested from `main` | Check the URL in step 3 |
| `download failed: .../mcp_..._windows_...zip` | Typo in `MCP_VERSION` (if set), or network/proxy error | Clear `$env:MCP_VERSION` (or compare with the release tag) and retry |
| `checksum mismatch` | Download cut off or altered by a proxy | Run step 3 again |
| `could not write ...mcp.exe` or the file disappears | Windows Security quarantined the new, unsigned `mcp.exe` | Windows Security → Virus & threat protection → Protection history. Report it; don't disable protection |
| `Expand-Archive` error | Old PowerShell or blocked zip | Use the manual install below |
| `mcp : The term 'mcp' is not recognized` | Old window | Open a new window, or run `& "$env:LOCALAPPDATA\Programs\mcp-add\mcp.exe" version` |
| `mcp version` prints `MCP version ...` | The MCP Python SDK's `mcp.exe` comes first on PATH | Run the full path above, or reinstall with `$env:MCP_BIN_NAME = "mcp-add"` |
| A server shows **Failed** in the app | See its log | Claude Desktop: Settings → Developer → the server → **View logs**, or `%LOCALAPPDATA%\Claude\logs\mcp-server-<name>.log`. Lines from the server start with `mcp serve:` |
| `Claude Desktop config not found` | Claude Desktop never opened, or opened without a config file | Open Claude Desktop → Settings → Developer → Edit Config, then run again |
| `no config found for ... Antigravity` | Antigravity never started | Start Antigravity once, then run again |

**Manual install** (if the script keeps failing): open
https://github.com/alexD1990/mcp-add/releases, download
`mcp_<version>_windows_amd64.zip`, extract `mcp.exe` to
`%LOCALAPPDATA%\Programs\mcp-add`, and run it with its full path.

## 6. Report

Agents: when done, or when stuck, write a short report to the Desktop so it
can be read or photographed and sent to the developer:

```powershell
$report = "$env:USERPROFILE\Desktop\mcp-add-report.txt"
```

Include: which step failed, the **exact** error text (first lines, verbatim),
the output of steps 1 and 2, what you tried, and whether `mcp version` and
`mcp status` work. Keep it under 40 lines.
