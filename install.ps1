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
    if ($BinName.EndsWith('.exe', [StringComparison]::OrdinalIgnoreCase)) {
        $BinName = $BinName.Substring(0, $BinName.Length - 4)
    }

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
            $resp = Invoke-WebRequest "https://github.com/$Repo/releases/latest" -Method Head -UseBasicParsing
            $finalUri = $resp.BaseResponse.ResponseUri.AbsoluteUri
            if ($finalUri -match '/releases/tag/(v[^/?#]+)') {
                $Version = $Matches[1]
            }
        } catch {
        }
        if ($Version -eq 'latest') {
            try {
                $release = Invoke-RestMethod "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ 'User-Agent' = 'mcp-add-installer' }
                $Version = $release.tag_name
            } catch {
                Fail "could not find the latest release of $Repo ($($_.Exception.Message))"
            }
        }
        if (-not $Version -or $Version -eq 'latest') { Fail "could not find the latest release of $Repo" }
    }
    if ($Version -match '^[0-9]') { $Version = "v$Version" }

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

        $gh = Get-Command gh -ErrorAction SilentlyContinue
        if ($gh) {
            $prevEAP = $ErrorActionPreference
            try {
                $ErrorActionPreference = 'Continue'
                & $gh.Source attestation verify --help *> $null
                $hasAttest = ($LASTEXITCODE -eq 0)
                $hasAuth = $false
                if ($hasAttest) {
                    & $gh.Source auth status *> $null
                    $hasAuth = ($LASTEXITCODE -eq 0)
                }
            } finally {
                $ErrorActionPreference = $prevEAP
            }
            if (-not $hasAttest) {
                Write-Host 'note: gh CLI is too old for attestation verify; skipping release attestation verification' -ForegroundColor Yellow
            } elseif (-not $hasAuth) {
                Write-Host 'note: gh CLI is not logged in; skipping release attestation verification' -ForegroundColor Yellow
            } else {
                Write-Host 'Verifying release attestation...'
                & $gh.Source attestation verify (Join-Path $tmp 'checksums.txt') --repo $Repo
                if ($LASTEXITCODE -ne 0) { Fail 'release attestation verification failed for checksums.txt' }
                Write-Host 'Attestation OK'
            }
        } else {
            Write-Host 'note: gh CLI not found; skipping release attestation verification' -ForegroundColor Yellow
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
        # Copies moved aside by earlier updates, unless still running.
        Get-ChildItem -Path $BinDir -Filter "$BinName.exe.*.old" -ErrorAction SilentlyContinue |
            Remove-Item -Force -ErrorAction SilentlyContinue
        try {
            Copy-Item (Join-Path $tmp 'x\mcp.exe') $target -Force
        } catch {
            # The apps keep `mcp serve` running, and a running .exe can't be
            # overwritten, but it can be renamed. The apps use the new one
            # after a restart.
            try {
                Move-Item $target "$target.$([DateTime]::Now.Ticks).old" -Force
                Copy-Item (Join-Path $tmp 'x\mcp.exe') $target -Force
                Write-Host 'mcp was running. Restart Claude Desktop and Antigravity to use the new version.'
            } catch {
                Fail "could not write $target ($($_.Exception.Message))"
            }
        }
        Write-Host "Installed mcp $Version to $target"
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }

    # Add BinDir to the user's PATH. Read and write the registry value as is,
    # so entries like %USERPROFILE%\bin stay unexpanded.
    $key = $null
    try {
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
    } finally {
        if ($key) { $key.Close() }
    }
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
        Write-Host "See https://github.com/$Repo#troubleshooting"
    }
}
