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
Get-Command python -All -ErrorAction SilentlyContinue | Select-Object Source
Test-Path "$env:APPDATA\Claude"
Test-Path "$env:USERPROFILE\.gemini"
```

- `python` must point to a real Python 3.10+, **not** `...\WindowsApps\python.exe`
  (that is only a link to the Microsoft Store). If missing: install from
  https://www.python.org/downloads/windows/ with **Add python.exe to PATH**
  ticked, then open a new PowerShell window.
- `Claude` / `.gemini` show whether Claude Desktop and Antigravity have been
  started at least once. Start each app once if they are `False`.

## 2. Check that the release exists

The version under test is a pre-release, e.g. `v0.2.0-rc.1`.

```powershell
$v = "v0.2.0-rc.1"
$r = Invoke-RestMethod "https://api.github.com/repos/alexD1990/mcp-add/releases/tags/$v" -Headers @{ 'User-Agent' = 'mcp-add' }
$r.tag_name; $r.prerelease; $r.assets.name
```

Expect `mcp_0.2.0-rc.1_windows_amd64.zip` (or `_arm64`) and `checksums.txt`
in the list.

## 3. Install

```powershell
$env:MCP_VERSION = "v0.2.0-rc.1"
irm https://raw.githubusercontent.com/alexD1990/mcp-add/dev/install.ps1 | iex
```

Note the **`dev`** in the URL: `install.ps1` is not on `main` yet, so the
`main` URL gives 404 until the release is final.

Then **open a new PowerShell window** (PATH changes only reach new windows) and run:

```powershell
mcp version     # should print: mcp 0.2.0-rc.1
mcp status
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
| `irm` gives **404** | URL uses `main`, or a typo | Use the `dev` URL in step 3 |
| `download failed: .../mcp_..._windows_...zip` | `MCP_VERSION` not set, so it looked for the stable release; or a typo in the tag | Set `$env:MCP_VERSION` in the **same** window, compare with step 2 |
| `checksum mismatch` | Download cut off or altered by a proxy | Run step 3 again |
| `could not write ...mcp.exe` or the file disappears | Windows Security quarantined the new, unsigned `mcp.exe` | Windows Security → Virus & threat protection → Protection history. Report it; don't disable protection |
| `Expand-Archive` error | Old PowerShell or blocked zip | Use the manual install below |
| `mcp : The term 'mcp' is not recognized` | Old window | Open a new window, or run `& "$env:LOCALAPPDATA\Programs\mcp-add\mcp.exe" version` |
| `mcp version` prints `MCP version ...` | The MCP Python SDK's `mcp.exe` comes first on PATH | Run the full path above, or reinstall with `$env:MCP_BIN_NAME = "mcp-add"` |
| `python not found` / `No Python with a compatible 'mcp' package` | No real Python, or pip install failed | Install Python (step 1), then `python -m pip install "mcp<2"` |
| `Claude Desktop config not found` | Claude Desktop never opened, or opened without a config file | Open Claude Desktop → Settings → Developer → Edit Config, then run again |
| `no config found for ... Antigravity` | Antigravity never started | Start Antigravity once, then run again |

**Manual install** (if the script keeps failing): open
https://github.com/alexD1990/mcp-add/releases, expand the pre-release, download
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
