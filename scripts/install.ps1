# Install the silphium CLI on Windows from GitHub, Gitee, or GitCode releases.
#
#   irm https://eomecon.com/silphium/install.ps1 | iex
#
# This is the PowerShell counterpart of scripts/install.sh. It downloads the
# windows zip for this machine, verifies it against checksums.txt, extracts
# silphium.exe into the install directory, and adds that directory to the user
# PATH.
#
# Environment variables (matching install.sh where they overlap):
#   SILPHIUM_VERSION      release to install, e.g. v0.1.0 (default: latest)
#   SILPHIUM_SOURCE       download source: github (default), gitee, or gitcode
#   SILPHIUM_REPO         owner/repo to download from (default: eomecon/silphium)
#   SILPHIUM_INSTALL_DIR  directory for silphium.exe (default: $HOME\.local\bin)
#   SILPHIUM_BASE_URL     mirror root that serves silphium_<version>_windows_<arch>.zip
#                         and checksums.txt; requires SILPHIUM_VERSION
#
# This file can also be served at eomecon.com/silphium/install.ps1 from the
# website repo; keep the public copy in sync with this one.

& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    $ps5 = $PSVersionTable.PSVersion.Major -lt 6
    # Windows PowerShell 5.1 defaults to older TLS on some Windows builds.
    try {
        $tls12 = [Net.SecurityProtocolType]::Tls12
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor $tls12
    } catch {
        # Older/newer runtimes may expose TLS differently; the request will
        # report a useful error if the default protocol is unusable.
    }

    function Get-Text([string]$Uri) {
        if ($ps5) {
            return (Invoke-WebRequest -UseBasicParsing -Uri $Uri).Content
        }
        return (Invoke-WebRequest -Uri $Uri).Content
    }

    function Save-File([string]$Uri, [string]$OutFile) {
        if ($ps5) {
            Invoke-WebRequest -UseBasicParsing -Uri $Uri -OutFile $OutFile
        } else {
            Invoke-WebRequest -Uri $Uri -OutFile $OutFile
        }
    }

    function Get-RedirectedTag([string]$Uri) {
        $request = [System.Net.HttpWebRequest]::Create($Uri)
        $request.Method = 'GET'
        $request.AllowAutoRedirect = $false
        $request.Timeout = 15000
        $request.UserAgent = 'silphium-install'
        $response = $request.GetResponse()
        try {
            $location = $response.Headers['Location']
        } finally {
            $response.Close()
        }
        if ([string]::IsNullOrWhiteSpace($location)) {
            throw "no redirect from $Uri"
        }
        $marker = '/tag/'
        $idx = $location.LastIndexOf($marker)
        if ($idx -lt 0) {
            throw "redirect $location has no tag"
        }
        return $location.Substring($idx + $marker.Length).Trim().TrimStart('v')
    }

    # Select architecture. A 32-bit PowerShell on 64-bit Windows reports the
    # real architecture in PROCESSOR_ARCHITEW6432.
    $arch = $env:PROCESSOR_ARCHITECTURE
    if (-not [string]::IsNullOrWhiteSpace($env:PROCESSOR_ARCHITEW6432)) {
        $arch = $env:PROCESSOR_ARCHITEW6432
    }
    switch ($arch.ToUpperInvariant()) {
        'AMD64' { $arch = 'amd64' }
        'ARM64' { $arch = 'arm64' }
        default { throw "unsupported architecture: $arch; releases cover amd64 and arm64" }
    }

    $ownerRepo = $env:SILPHIUM_REPO
    if ([string]::IsNullOrWhiteSpace($ownerRepo)) {
        $ownerRepo = 'eomecon/silphium'
    }

    $base = $env:SILPHIUM_BASE_URL
    if (-not [string]::IsNullOrWhiteSpace($base)) {
        $base = $base.TrimEnd('/')
    }

    # Auto-select source by geographic location, like install.sh. A mirror
    # base URL needs no source, so the probe is skipped there.
    $source = $env:SILPHIUM_SOURCE
    if ([string]::IsNullOrWhiteSpace($source)) {
        $source = 'github'
        if ([string]::IsNullOrWhiteSpace($base)) {
            Write-Host 'Detecting location...'
            try {
                $country = (Get-Text 'https://ipinfo.io/country').Trim()
                if ($country -eq 'CN') {
                    $source = 'gitee'
                    Write-Host 'Location: China, using Gitee mirror'
                } else {
                    if ([string]::IsNullOrWhiteSpace($country)) { $country = 'unknown' }
                    Write-Host "Location: $country, using GitHub"
                }
            } catch {
                Write-Host 'Location: unknown, using GitHub'
            }
        }
    }

    $version = $env:SILPHIUM_VERSION
    if ([string]::IsNullOrWhiteSpace($version)) {
        if (-not [string]::IsNullOrWhiteSpace($base)) {
            throw 'SILPHIUM_BASE_URL needs SILPHIUM_VERSION'
        }
        switch ($source) {
            'github' {
                $version = Get-RedirectedTag "https://github.com/$ownerRepo/releases/latest"
            }
            'gitee' {
                $release = Invoke-RestMethod -Uri "https://gitee.com/api/v5/repos/$ownerRepo/releases/latest"
                $version = $release.tag_name
            }
            'gitcode' {
                $release = Invoke-RestMethod -Uri "https://gitcode.com/api/v5/repos/$ownerRepo/releases/latest"
                $version = $release.tag_name
            }
            default {
                throw "unknown source: $source (expected: github, gitee, or gitcode)"
            }
        }
        if ([string]::IsNullOrWhiteSpace($version)) {
            throw "no release found for $ownerRepo; pass SILPHIUM_VERSION, e.g. `$env:SILPHIUM_VERSION='v0.1.0'"
        }
    }

    $version = $version.Trim().TrimStart('v')
    if ($version -notmatch '^[0-9]') {
        throw "invalid version: $version"
    }

    if ([string]::IsNullOrWhiteSpace($base)) {
        switch ($source) {
            'github' { $base = "https://github.com/$ownerRepo/releases/download/v$version" }
            'gitee' { $base = "https://gitee.com/$ownerRepo/releases/download/v$version" }
            'gitcode' { $base = "https://gitcode.com/$ownerRepo/releases/download/v$version" }
            default { throw "unknown source: $source (expected: github, gitee, or gitcode)" }
        }
    }

    $asset = "silphium_${version}_windows_${arch}.zip"
    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ('silphium-install-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp -Force | Out-Null

    try {
        Write-Host "Downloading $asset"
        Save-File "$base/$asset" (Join-Path $tmp $asset)
        Save-File "$base/checksums.txt" (Join-Path $tmp 'checksums.txt')

        $line = Select-String -Path (Join-Path $tmp 'checksums.txt') `
            -Pattern (' ' + [regex]::Escape($asset) + '$') | Select-Object -First 1
        if ($null -eq $line) {
            throw "checksums.txt has no entry for $asset"
        }
        $want = ($line.Line -split '\s+')[0].ToLowerInvariant()
        $got = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $asset)).Hash.ToLowerInvariant()
        if ($got -ne $want) {
            throw "checksum mismatch for $asset"
        }

        Expand-Archive -LiteralPath (Join-Path $tmp $asset) -DestinationPath $tmp -Force
        $binary = Join-Path $tmp "silphium_${version}_windows_${arch}\silphium.exe"
        if (-not (Test-Path -LiteralPath $binary)) {
            throw "$asset does not contain silphium.exe"
        }

        $installDir = $env:SILPHIUM_INSTALL_DIR
        if ([string]::IsNullOrWhiteSpace($installDir)) {
            $installDir = Join-Path $HOME '.local\bin'
        }
        if (-not (Test-Path -LiteralPath $installDir)) {
            New-Item -ItemType Directory -Path $installDir -Force | Out-Null
        }
        $target = Join-Path $installDir 'silphium.exe'
        try {
            Copy-Item -LiteralPath $binary -Destination $target -Force
        } catch {
            throw "cannot write $target (is silphium.exe running? close it and retry): $_"
        }

        $normalized = $installDir.TrimEnd('\')
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        if ($null -eq $userPath) { $userPath = '' }
        $userParts = @($userPath -split ';' | Where-Object { $_ -ne '' })
        $inUserPath = $false
        foreach ($p in $userParts) {
            if ($p.TrimEnd('\') -ieq $normalized) { $inUserPath = $true; break }
        }
        if (-not $inUserPath) {
            $newPath = $userParts + $installDir
            [Environment]::SetEnvironmentVariable('Path', ($newPath -join ';'), 'User')
            Write-Host "Added $installDir to user PATH (new terminals will pick it up)."
        }
        $inProcessPath = $false
        foreach ($p in ($env:Path -split ';')) {
            if ($p.TrimEnd('\') -ieq $normalized) { $inProcessPath = $true; break }
        }
        if (-not $inProcessPath) {
            $env:Path = "$env:Path;$installDir"
        }

        Write-Host "Installed silphium $version to $target"
        Write-Host 'Run "silphium setup" to initialize the database and gateway.'
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}
