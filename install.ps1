# Install mcp on Windows from a GitHub release.
#
#   irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex
#
# From cmd.exe:
#
#   powershell -c "irm https://raw.githubusercontent.com/alexD1990/mcp-add/main/install.ps1 | iex"
#
# Environment:
#   MCP_VERSION       release tag to install (default: latest stable), e.g. v0.2.0-rc.1
#   MCP_INSTALL_DIR   where to put mcp.exe (default: %LOCALAPPDATA%\Programs\mcp-add)
#   MCP_BIN_NAME      name of the installed command (default: mcp)
#
# Works in Windows PowerShell 5.1 and PowerShell 7. Errors use `throw`, not
# `exit`, so a failure never closes the window the script was piped into.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # the progress bar makes downloads very slow in PowerShell 5.1
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

& {
    $Repo = 'alexD1990/mcp-add'
    $Version = if ($env:MCP_VERSION) { $env:MCP_VERSION } else { 'latest' }
    $BinDir = if ($env:MCP_INSTALL_DIR) { $env:MCP_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\mcp-add' }
    $BinName = if ($env:MCP_BIN_NAME) { $env:MCP_BIN_NAME } else { 'mcp' }

    function Fail([string]$Message) {
        Write-Host "error: $Message" -ForegroundColor Red
        throw $Message
    }

    # A 32-bit PowerShell on 64-bit Windows reports x86 in PROCESSOR_ARCHITECTURE.
    $cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
    switch ($cpu) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { Fail "unsupported architecture '$cpu'" }
    }

    if ($Version -eq 'latest') {
        try {
            $release = Invoke-RestMethod "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ 'User-Agent' = 'mcp-add-installer' }
            $Version = $release.tag_name
        } catch {
            Fail "could not find the latest release of $Repo ($($_.Exception.Message))"
        }
        if (-not $Version) { Fail "could not find the latest release of $Repo" }
    }

    $archive = "mcp_$($Version.TrimStart('v'))_windows_$arch.zip"
    $base = "https://github.com/$Repo/releases/download/$Version"
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("mcp-add-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null

    try {
        Write-Host "Downloading mcp $Version (windows/$arch)..."
        foreach ($file in @($archive, 'checksums.txt')) {
            try {
                Invoke-WebRequest "$base/$file" -OutFile (Join-Path $tmp $file) -UseBasicParsing
            } catch {
                Fail "download failed: $base/$file"
            }
        }

        $line = Get-Content (Join-Path $tmp 'checksums.txt') |
            Where-Object { $_ -match ('\s' + [regex]::Escape($archive) + '$') } |
            Select-Object -First 1
        if (-not $line) { Fail "$archive is not in checksums.txt" }
        $expected = ($line -split '\s+')[0].ToLowerInvariant()
        $actual = (Get-FileHash (Join-Path $tmp $archive) -Algorithm SHA256).Hash.ToLowerInvariant()
        if ($expected -ne $actual) { Fail "checksum mismatch for $archive" }
        Write-Host 'Checksum OK'

        Expand-Archive (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp 'x') -Force
        New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
        $target = Join-Path $BinDir "$BinName.exe"
        try {
            Copy-Item (Join-Path $tmp 'x\mcp.exe') $target -Force
        } catch {
            Fail "could not write $target. Is mcp running? Close it and try again."
        }
        Write-Host "Installed mcp $Version to $target"
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }

    # Add BinDir to the user's PATH. Read and write the registry value as is,
    # so entries like %USERPROFILE%\bin stay unexpanded.
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $userPath = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $entries = @($userPath -split ';' | Where-Object { $_ })
    $onPath = $entries | Where-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ieq $BinDir.TrimEnd('\') }
    if (-not $onPath) {
        $key.SetValue('Path', (($entries + $BinDir) -join ';'), [Microsoft.Win32.RegistryValueKind]::ExpandString)
        # Setting and clearing a variable tells Windows the environment
        # changed, so terminals opened from now on see the new PATH.
        [Environment]::SetEnvironmentVariable('MCP_ADD_PATH_REFRESH', '1', 'User')
        [Environment]::SetEnvironmentVariable('MCP_ADD_PATH_REFRESH', $null, 'User')
        Write-Host ''
        Write-Host "Added $BinDir to your PATH. Close this terminal window and open a new one to use '$BinName'."
        Write-Host "Until then, use the full path: `"$target`" version"
    }
    $key.Close()
    # Appended, like in a new terminal (system PATH, then user PATH), so the
    # check below sees what a new terminal would run.
    if (-not (($env:Path -split ';') | Where-Object { $_.TrimEnd('\') -ieq $BinDir.TrimEnd('\') })) {
        $env:Path = "$env:Path;$BinDir"
    }

    # Warn if another command with the same name comes first on PATH,
    # e.g. the MCP Python SDK's mcp.exe.
    $first = Get-Command $BinName -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($first -and $first.Source -ine $target) {
        Write-Host ''
        Write-Host "warning: '$BinName' on your PATH is $($first.Source), not the one just installed." -ForegroundColor Yellow
        Write-Host "See https://github.com/$Repo#command-name-clash"
    }

    # mcp add needs Python 3.10+. The python.exe in WindowsApps is only a
    # shortcut to the Microsoft Store, not a real Python.
    $python = Get-Command python -CommandType Application -ErrorAction SilentlyContinue |
        Where-Object { $_.Source -notlike '*\WindowsApps\*' } | Select-Object -First 1
    if (-not $python) {
        Write-Host ''
        Write-Host 'Python was not found. mcp add needs Python 3.10 or newer:' -ForegroundColor Yellow
        Write-Host '  https://www.python.org/downloads/windows/'
        Write-Host "  Tick 'Add python.exe to PATH' in the installer, then open a new terminal."
    }
}
