#Requires -Version 5.1
<#
.SYNOPSIS
    User-level installer for Ello dual binaries (ello.exe + ello-server.exe)
    and optional Ello Desktop installer/portable bundle on Windows (PowerShell 5.1 / 7+).

.EXAMPLE
    irm https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.ps1 | iex
    .\scripts\install.ps1 -Pre -WithDesktop
#>
[CmdletBinding()]
param(
    [switch]$Pre,
    [string]$Version = "",
    [string]$Dir = "",
    [string]$Components = "cli,server",
    [switch]$WithDesktop,
    [switch]$PortableDesktop,
    [string]$Repo = ""
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

# Ensure TLS 1.2 is enabled on Windows PowerShell 5.1.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

if ([string]::IsNullOrWhiteSpace($Repo)) {
    $Repo = if ($env:ELLO_GITHUB_REPO) { $env:ELLO_GITHUB_REPO } else { "LunaY77/ello" }
}
if ([string]::IsNullOrWhiteSpace($Dir)) {
    $Dir = if ($env:ELLO_INSTALL_DIR) {
        $env:ELLO_INSTALL_DIR
    } else {
        Join-Path $env:LOCALAPPDATA "Ello\bin"
    }
}
$ApiBase = if ($env:ELLO_INSTALL_API_BASE) {
    $env:ELLO_INSTALL_API_BASE.TrimEnd('/')
} else {
    "https://api.github.com"
}

function Write-ElloInfo([string]$Message) {
    Write-Host "[ello-install] $Message"
}

$InstallCli = $false
$InstallServer = $false
foreach ($rawComp in ($Components -split ',')) {
    $comp = $rawComp.Trim().ToLowerInvariant()
    switch ($comp) {
        "" { }
        "cli" { $InstallCli = $true }
        "ello" { $InstallCli = $true }
        "server" { $InstallServer = $true }
        "ello-server" { $InstallServer = $true }
        default {
            throw "Unsupported component '$rawComp' (valid values: cli, server)"
        }
    }
}

if (-not $InstallCli -and -not $InstallServer -and -not $WithDesktop) {
    throw "No components selected to install."
}

$Headers = @{
    "Accept"               = "application/vnd.github+json"
    "User-Agent"           = "ello-install-ps1"
    "X-GitHub-Api-Version" = "2022-11-28"
}
if (-not [string]::IsNullOrWhiteSpace($env:GITHUB_TOKEN)) {
    $Headers["Authorization"] = "Bearer $($env:GITHUB_TOKEN.Trim())"
}

function Resolve-ElloRelease {
    if (-not [string]::IsNullOrWhiteSpace($Version)) {
        $trimmed = $Version.Trim()
        $candidates = if ($trimmed -eq "nightly" -or $trimmed.StartsWith("v")) {
            @($trimmed, $trimmed.TrimStart('v'))
        } else {
            @("v$trimmed", $trimmed)
        }
        foreach ($tag in ($candidates | Select-Object -Unique)) {
            try {
                return Invoke-RestMethod -Uri "$ApiBase/repos/$Repo/releases/tags/$tag" -Headers $Headers -Method Get
            } catch {
                continue
            }
        }
        throw "Could not find release '$Version' in $Repo."
    }

    if ($Pre) {
        $list = @(Invoke-RestMethod -Uri "$ApiBase/repos/$Repo/releases?per_page=20" -Headers $Headers -Method Get)
        $published = @($list | Where-Object { -not $_.draft })
        if ($published.Count -eq 0) {
            throw "No published releases found in $Repo."
        }
        return $published[0]
    }

    return Invoke-RestMethod -Uri "$ApiBase/repos/$Repo/releases/latest" -Headers $Headers -Method Get
}

function Get-ExpectedSha256([string]$SumsContent, [string]$AssetName) {
    foreach ($rawLine in ($SumsContent -split "`r?`n")) {
        $line = $rawLine.Trim()
        if ([string]::IsNullOrWhiteSpace($line) -or $line.StartsWith("#")) {
            continue
        }
        $parts = $line -split '\s+', 2
        if ($parts.Count -lt 2) {
            continue
        }
        $digest = $parts[0].Trim().ToLowerInvariant()
        if ($digest -notmatch '^[0-9a-f]{64}$') {
            continue
        }
        $entryName = $parts[1].Trim().TrimStart('*').Trim()
        if ($entryName.StartsWith("./")) {
            $entryName = $entryName.Substring(2)
        }
        $leaf = [System.IO.Path]::GetFileName(($entryName -replace '\\', '/'))
        if ($entryName -eq $AssetName -or $leaf -eq $AssetName) {
            return $digest
        }
    }
    throw "SHA256SUMS.txt does not contain an entry for '$AssetName'."
}

function Assert-FileSha256([string]$FilePath, [string]$AssetName, [string]$SumsContent) {
    $expected = Get-ExpectedSha256 -SumsContent $SumsContent -AssetName $AssetName
    $actual = (Get-FileHash -Path $FilePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actual -ne $expected) {
        throw "SHA-256 verification failed for '$AssetName': expected $expected, got $actual."
    }
    Write-ElloInfo "Verified SHA-256 ($AssetName): $actual"
}

function Add-UserPathDirectory([string]$TargetDir) {
    $fullTarget = [System.IO.Path]::GetFullPath($TargetDir).TrimEnd('\')
    $currentUserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $segments = @()
    if (-not [string]::IsNullOrWhiteSpace($currentUserPath)) {
        $segments = @($currentUserPath -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    }

    $alreadyPresent = $false
    foreach ($seg in $segments) {
        $norm = $seg.Trim().Trim('"').TrimEnd('\')
        if ([string]::Equals($norm, $fullTarget, [System.StringComparison]::OrdinalIgnoreCase)) {
            $alreadyPresent = $true
            break
        }
    }

    if (-not $alreadyPresent) {
        $nextUserPath = (@($segments) + @($fullTarget)) -join ';'
        [Environment]::SetEnvironmentVariable("Path", $nextUserPath, "User")
        Write-ElloInfo "Added '$fullTarget' to User PATH."
    }

    $sessionHasDir = $false
    foreach ($seg in ($env:Path -split ';')) {
        if ([string]::IsNullOrWhiteSpace($seg)) { continue }
        $norm = $seg.Trim().Trim('"').TrimEnd('\')
        if ([string]::Equals($norm, $fullTarget, [System.StringComparison]::OrdinalIgnoreCase)) {
            $sessionHasDir = $true
            break
        }
    }
    if (-not $sessionHasDir) {
        $env:Path = "$fullTarget;$env:Path"
    }
}

$TempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("ello-install-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $TempRoot -Force | Out-Null

try {
    Write-ElloInfo "Resolving release metadata from $Repo..."
    $Release = Resolve-ElloRelease
    $Assets = @($Release.assets)

    $BinAsset = $Assets | Where-Object { $_.name -match '^ello-binaries_(.+)_windows_amd64\.zip$' } | Select-Object -First 1
    if ($null -eq $BinAsset) {
        throw "Release '$($Release.tag_name)' does not contain a windows/amd64 binary archive."
    }
    $ResolvedVersion = [regex]::Match($BinAsset.name, '^ello-binaries_(.+)_windows_amd64\.zip$').Groups[1].Value

    $SumsAsset = $Assets | Where-Object { $_.name -eq "SHA256SUMS.txt" } | Select-Object -First 1
    if ($null -eq $SumsAsset) {
        throw "Release '$($Release.tag_name)' is missing SHA256SUMS.txt; refusing unverified installation."
    }

    $SumsPath = Join-Path $TempRoot "SHA256SUMS.txt"
    Invoke-WebRequest -Uri $SumsAsset.browser_download_url -OutFile $SumsPath -UseBasicParsing
    $SumsContent = Get-Content -Path $SumsPath -Raw -Encoding UTF8

    if ($InstallCli -or $InstallServer) {
        $ArchivePath = Join-Path $TempRoot $BinAsset.name
        Write-ElloInfo "Downloading $($BinAsset.name)..."
        Invoke-WebRequest -Uri $BinAsset.browser_download_url -OutFile $ArchivePath -UseBasicParsing
        Assert-FileSha256 -FilePath $ArchivePath -AssetName $BinAsset.name -SumsContent $SumsContent

        $ExtractDir = Join-Path $TempRoot "extracted"
        Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force
        New-Item -ItemType Directory -Path $Dir -Force | Out-Null

        $TargetsToInstall = @()
        if ($InstallCli) { $TargetsToInstall += "ello.exe" }
        if ($InstallServer) { $TargetsToInstall += "ello-server.exe" }

        foreach ($exeName in $TargetsToInstall) {
            $srcExe = Join-Path $ExtractDir $exeName
            if (-not (Test-Path -LiteralPath $srcExe -PathType Leaf)) {
                throw "Archive '$($BinAsset.name)' did not contain '$exeName'."
            }
            $dstExe = Join-Path $Dir $exeName
            $oldExe = "$dstExe.old"
            if (Test-Path -LiteralPath $oldExe) {
                Remove-Item -LiteralPath $oldExe -Force -ErrorAction SilentlyContinue
            }
            if (Test-Path -LiteralPath $dstExe) {
                try {
                    Copy-Item -LiteralPath $srcExe -Destination $dstExe -Force
                } catch {
                    Move-Item -LiteralPath $dstExe -Destination $oldExe -Force
                    Copy-Item -LiteralPath $srcExe -Destination $dstExe -Force
                }
            } else {
                Copy-Item -LiteralPath $srcExe -Destination $dstExe -Force
            }
            Write-ElloInfo "Installed $dstExe"
        }

        Add-UserPathDirectory -TargetDir $Dir
    }

    if ($WithDesktop) {
        $DesktopCandidates = if ($PortableDesktop) {
            @("Ello-$ResolvedVersion-x64-portable.zip", "Ello-Setup-$ResolvedVersion-x64.exe")
        } else {
            @("Ello-Setup-$ResolvedVersion-x64.exe", "Ello-$ResolvedVersion-x64-portable.zip")
        }

        $DesktopAsset = $null
        foreach ($cand in $DesktopCandidates) {
            $DesktopAsset = $Assets | Where-Object { $_.name -eq $cand } | Select-Object -First 1
            if ($null -ne $DesktopAsset) { break }
        }
        if ($null -eq $DesktopAsset) {
            throw "Release '$($Release.tag_name)' does not contain a Windows desktop artifact."
        }

        $DesktopDownloadPath = Join-Path $TempRoot $DesktopAsset.name
        Write-ElloInfo "Downloading Windows desktop package $($DesktopAsset.name)..."
        Invoke-WebRequest -Uri $DesktopAsset.browser_download_url -OutFile $DesktopDownloadPath -UseBasicParsing
        Assert-FileSha256 -FilePath $DesktopDownloadPath -AssetName $DesktopAsset.name -SumsContent $SumsContent

        if ($DesktopAsset.name.EndsWith(".zip")) {
            $PortableDir = Join-Path $env:LOCALAPPDATA "Ello\app"
            if (Test-Path -LiteralPath $PortableDir) {
                Remove-Item -LiteralPath $PortableDir -Recurse -Force
            }
            New-Item -ItemType Directory -Path $PortableDir -Force | Out-Null
            Expand-Archive -Path $DesktopDownloadPath -DestinationPath $PortableDir -Force
            Write-ElloInfo "Extracted portable Ello Desktop to $PortableDir"
        } else {
            Write-ElloInfo "Launching Ello Desktop installer ($($DesktopAsset.name))..."
            Start-Process -FilePath $DesktopDownloadPath -Wait
        }
    }

    Write-ElloInfo "Ello $ResolvedVersion installation complete."
} finally {
    if (Test-Path -LiteralPath $TempRoot) {
        Remove-Item -LiteralPath $TempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}
