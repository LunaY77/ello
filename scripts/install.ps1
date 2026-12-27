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
$ProgressPreference = "SilentlyContinue"

# Ensure TLS 1.2 is enabled on Windows PowerShell 5.1.
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

if ([string]::IsNullOrWhiteSpace($Repo)) {
    $Repo = if ($env:ELLO_GITHUB_REPO) { $env:ELLO_GITHUB_REPO } else { "LunaY77/ello" }
}
$Repo = $Repo.Trim()
if ($Repo -notmatch '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$' -or $Repo.Contains('..')) {
    throw "Invalid -Repo '$Repo' (expected owner/name without '..')."
}
if (-not [string]::IsNullOrWhiteSpace($Version)) {
    $Version = $Version.Trim()
    if ($Version -notmatch '^[A-Za-z0-9._+-]+$' -or $Version.Contains('..')) {
        throw "Invalid -Version '$Version' (allowed characters: A-Za-z0-9._+-)."
    }
}

if ([string]::IsNullOrWhiteSpace($Dir)) {
    $Dir = if ($env:ELLO_INSTALL_DIR) {
        $env:ELLO_INSTALL_DIR
    } else {
        Join-Path $env:LOCALAPPDATA "Ello\bin"
    }
}
$ApiBase = if ($env:ELLO_INSTALL_API_BASE) {
    $env:ELLO_INSTALL_API_BASE.Trim().TrimEnd('/')
} else {
    "https://api.github.com"
}

function Write-ElloInfo([string]$Message) {
    Write-Host "[ello-install] $Message"
}

function Test-LoopbackHost([string]$HostName) {
    if ([string]::IsNullOrWhiteSpace($HostName)) {
        return $false
    }
    $lower = $HostName.Trim().ToLowerInvariant()
    return ($lower -eq "localhost" -or $lower -eq "127.0.0.1" -or $lower -eq "::1" -or $lower -eq "[::1]")
}

function Assert-SafeReleaseUrl([string]$Url, [bool]$AllowLoopbackHttp) {
    if ([string]::IsNullOrWhiteSpace($Url)) {
        throw "Release URL is empty."
    }
    $uri = $null
    if (-not [System.Uri]::TryCreate($Url, [System.UriKind]::Absolute, [ref]$uri)) {
        throw "Invalid release URL '$Url'."
    }
    if (-not [string]::IsNullOrEmpty($uri.UserInfo)) {
        throw "Refusing release URL with embedded credentials: '$Url'."
    }
    if ($uri.Scheme -eq "https") {
        return
    }
    if ($AllowLoopbackHttp -and $uri.Scheme -eq "http" -and (Test-LoopbackHost -HostName $uri.Host)) {
        return
    }
    throw "Refusing non-HTTPS URL '$Url' (HTTP is only permitted for loopback testing)."
}

Assert-SafeReleaseUrl -Url $ApiBase -AllowLoopbackHttp $true
$AllowLoopbackDownloads = ([System.Uri]$ApiBase).Scheme -eq "http"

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

function Get-ReleaseAssets($ReleaseObj) {
    if ($null -eq $ReleaseObj) {
        return @()
    }
    $prop = $ReleaseObj.PSObject.Properties['assets']
    if ($null -eq $prop -or $null -eq $prop.Value) {
        return @()
    }
    return @($prop.Value | Where-Object { $null -ne $_ })
}

function Test-IsDraftRelease($ReleaseObj) {
    if ($null -eq $ReleaseObj) {
        return $true
    }
    $prop = $ReleaseObj.PSObject.Properties['draft']
    return ($null -ne $prop -and [bool]$prop.Value)
}

function Get-ReleaseTagName($ReleaseObj) {
    if ($null -eq $ReleaseObj) {
        return "<unknown>"
    }
    $prop = $ReleaseObj.PSObject.Properties['tag_name']
    if ($null -eq $prop -or [string]::IsNullOrWhiteSpace([string]$prop.Value)) {
        return "<unknown>"
    }
    return [string]$prop.Value
}

function ConvertTo-SemverTuple([string]$RawVersion) {
    $clean = $RawVersion.Trim().TrimStart('v', 'V')
    $plusIdx = $clean.IndexOf('+')
    if ($plusIdx -ge 0) { $clean = $clean.Substring(0, $plusIdx) }
    $dashIdx = $clean.IndexOf('-')
    $core = if ($dashIdx -ge 0) { $clean.Substring(0, $dashIdx) } else { $clean }
    $pre = if ($dashIdx -ge 0) { $clean.Substring($dashIdx + 1) } else { "" }
    $parts = $core -split '\.'
    if ($parts.Count -ne 3) { return $null }
    $maj = 0; $min = 0; $pat = 0
    if (-not [int]::TryParse($parts[0], [ref]$maj) -or -not [int]::TryParse($parts[1], [ref]$min) -or -not [int]::TryParse($parts[2], [ref]$pat)) {
        return $null
    }
    return [pscustomobject]@{ Major = $maj; Minor = $min; Patch = $pat; Pre = $pre }
}

function Compare-SemverStrings([string]$A, [string]$B) {
    $pa = ConvertTo-SemverTuple $A
    $pb = ConvertTo-SemverTuple $B
    if ($null -eq $pa -and $null -eq $pb) { return 0 }
    if ($null -eq $pa) { return -1 }
    if ($null -eq $pb) { return 1 }
    if ($pa.Major -ne $pb.Major) { if ($pa.Major -lt $pb.Major) { return -1 } else { return 1 } }
    if ($pa.Minor -ne $pb.Minor) { if ($pa.Minor -lt $pb.Minor) { return -1 } else { return 1 } }
    if ($pa.Patch -ne $pb.Patch) { if ($pa.Patch -lt $pb.Patch) { return -1 } else { return 1 } }
    if ($pa.Pre -eq $pb.Pre) { return 0 }
    if ([string]::IsNullOrEmpty($pa.Pre)) { return 1 }
    if ([string]::IsNullOrEmpty($pb.Pre)) { return -1 }
    $aIds = $pa.Pre -split '\.'
    $bIds = $pb.Pre -split '\.'
    $len = [Math]::Min($aIds.Count, $bIds.Count)
    for ($i = 0; $i -lt $len; $i++) {
        if ($aIds[$i] -eq $bIds[$i]) { continue }
        $aNum = 0; $bNum = 0
        $aIsNum = [int]::TryParse($aIds[$i], [ref]$aNum)
        $bIsNum = [int]::TryParse($bIds[$i], [ref]$bNum)
        if ($aIsNum -and $bIsNum) { if ($aNum -lt $bNum) { return -1 } else { return 1 } }
        if ($aIsNum -and -not $bIsNum) { return -1 }
        if (-not $aIsNum -and $bIsNum) { return 1 }
        return [string]::CompareOrdinal($aIds[$i], $bIds[$i])
    }
    if ($aIds.Count -eq $bIds.Count) { return 0 }
    if ($aIds.Count -lt $bIds.Count) { return -1 } else { return 1 }
}

function Get-ReleaseVersionString($ReleaseObj) {
    $relAssets = Get-ReleaseAssets $ReleaseObj
    $winAsset = $relAssets | Where-Object { $_.name -match '^ello-binaries_(.+)_windows_amd64\.zip$' } | Select-Object -First 1
    if ($null -ne $winAsset) {
        return [regex]::Match($winAsset.name, '^ello-binaries_(.+)_windows_amd64\.zip$').Groups[1].Value
    }
    return (Get-ReleaseTagName $ReleaseObj)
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
        $published = @($list | Where-Object { -not (Test-IsDraftRelease $_) })
        $hasNightly = $false
        foreach ($rel in $published) {
            if ([string]::Equals((Get-ReleaseTagName $rel), "nightly", [System.StringComparison]::OrdinalIgnoreCase)) {
                $hasNightly = $true
                break
            }
        }
        if (-not $hasNightly) {
            try {
                $nightlyRel = Invoke-RestMethod -Uri "$ApiBase/repos/$Repo/releases/tags/nightly" -Headers $Headers -Method Get
                if (-not (Test-IsDraftRelease $nightlyRel)) {
                    $published = @($published) + @($nightlyRel)
                }
            } catch {
                # Ignore missing nightly tag when other releases exist.
            }
        }
        if ($published.Count -eq 0) {
            throw "No published releases found in $Repo."
        }
        $bestRel = $null
        $bestVer = ""
        $bestHasWin = $false
        foreach ($rel in $published) {
            $relAssets = Get-ReleaseAssets $rel
            $hasWin = $null -ne ($relAssets | Where-Object { $_.name -match '^ello-binaries_(.+)_windows_amd64\.zip$' } | Select-Object -First 1)
            $ver = Get-ReleaseVersionString $rel
            if ($null -eq $bestRel) {
                $bestRel = $rel
                $bestVer = $ver
                $bestHasWin = $hasWin
                continue
            }
            $cmp = Compare-SemverStrings -A $bestVer -B $ver
            if ($cmp -lt 0 -or ($cmp -eq 0 -and -not $bestHasWin -and $hasWin)) {
                $bestRel = $rel
                $bestVer = $ver
                $bestHasWin = $hasWin
            }
        }
        return $bestRel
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
    $ReleaseTag = Get-ReleaseTagName $Release
    $Assets = Get-ReleaseAssets $Release

    $BinAsset = $Assets | Where-Object { $_.name -match '^ello-binaries_(.+)_windows_amd64\.zip$' } | Select-Object -First 1
    if ($null -eq $BinAsset) {
        throw "Release '$ReleaseTag' does not contain a windows/amd64 binary archive."
    }
    $ResolvedVersion = [regex]::Match($BinAsset.name, '^ello-binaries_(.+)_windows_amd64\.zip$').Groups[1].Value

    $SumsAsset = $Assets | Where-Object { $_.name -eq "SHA256SUMS.txt" } | Select-Object -First 1
    if ($null -eq $SumsAsset) {
        throw "Release '$ReleaseTag' is missing SHA256SUMS.txt; refusing unverified installation."
    }

    Assert-SafeReleaseUrl -Url $SumsAsset.browser_download_url -AllowLoopbackHttp $AllowLoopbackDownloads
    Assert-SafeReleaseUrl -Url $BinAsset.browser_download_url -AllowLoopbackHttp $AllowLoopbackDownloads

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
            $tmpExe = Join-Path $Dir (".$exeName.tmp." + [Guid]::NewGuid().ToString("N"))
            $oldExe = $null
            $movedOld = $false

            try {
                Copy-Item -LiteralPath $srcExe -Destination $tmpExe -Force
                if (Test-Path -LiteralPath $dstExe) {
                    $primaryOld = "$dstExe.old"
                    if (Test-Path -LiteralPath $primaryOld -PathType Leaf) {
                        Remove-Item -LiteralPath $primaryOld -Force -ErrorAction SilentlyContinue
                    }
                    if (-not (Test-Path -LiteralPath $primaryOld)) {
                        $oldExe = $primaryOld
                    } else {
                        $oldExe = "$dstExe.$PID.$([DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()).old"
                    }
                    Move-Item -LiteralPath $dstExe -Destination $oldExe -Force
                    $movedOld = $true
                }

                Move-Item -LiteralPath $tmpExe -Destination $dstExe -Force
                if ($movedOld -and $null -ne $oldExe -and (Test-Path -LiteralPath $oldExe -PathType Leaf)) {
                    Remove-Item -LiteralPath $oldExe -Force -ErrorAction SilentlyContinue
                }
            } catch {
                if (Test-Path -LiteralPath $tmpExe) {
                    Remove-Item -LiteralPath $tmpExe -Force -ErrorAction SilentlyContinue
                }
                if ($movedOld -and $null -ne $oldExe -and (Test-Path -LiteralPath $oldExe) -and (-not (Test-Path -LiteralPath $dstExe))) {
                    Move-Item -LiteralPath $oldExe -Destination $dstExe -Force -ErrorAction SilentlyContinue
                }
                throw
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
            throw "Release '$ReleaseTag' does not contain a Windows desktop artifact."
        }

        Assert-SafeReleaseUrl -Url $DesktopAsset.browser_download_url -AllowLoopbackHttp $AllowLoopbackDownloads

        $DesktopDownloadPath = Join-Path $TempRoot $DesktopAsset.name
        Write-ElloInfo "Downloading Windows desktop package $($DesktopAsset.name)..."
        Invoke-WebRequest -Uri $DesktopAsset.browser_download_url -OutFile $DesktopDownloadPath -UseBasicParsing
        Assert-FileSha256 -FilePath $DesktopDownloadPath -AssetName $DesktopAsset.name -SumsContent $SumsContent

        if ($DesktopAsset.name.EndsWith(".zip")) {
            $PortableParent = Join-Path $env:LOCALAPPDATA "Ello"
            $PortableDir = Join-Path $PortableParent "app"
            New-Item -ItemType Directory -Path $PortableParent -Force | Out-Null

            $StageId = [Guid]::NewGuid().ToString("N")
            $StageDir = Join-Path $PortableParent (".app.stage." + $StageId)
            $BackupDir = Join-Path $PortableParent (".app.bak." + $StageId)
            $MovedBackup = $false

            try {
                New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
                Expand-Archive -Path $DesktopDownloadPath -DestinationPath $StageDir -Force

                $FoundExe = Get-ChildItem -LiteralPath $StageDir -Recurse -Filter "*.exe" -File | Select-Object -First 1
                if ($null -eq $FoundExe) {
                    throw "Portable desktop archive '$($DesktopAsset.name)' did not contain an executable."
                }

                if (Test-Path -LiteralPath $PortableDir) {
                    Move-Item -LiteralPath $PortableDir -Destination $BackupDir -Force
                    $MovedBackup = $true
                }

                Move-Item -LiteralPath $StageDir -Destination $PortableDir -Force
                if ($MovedBackup -and (Test-Path -LiteralPath $BackupDir)) {
                    Remove-Item -LiteralPath $BackupDir -Recurse -Force -ErrorAction SilentlyContinue
                }
            } catch {
                if (Test-Path -LiteralPath $StageDir) {
                    Remove-Item -LiteralPath $StageDir -Recurse -Force -ErrorAction SilentlyContinue
                }
                if ($MovedBackup -and (Test-Path -LiteralPath $BackupDir) -and (-not (Test-Path -LiteralPath $PortableDir))) {
                    Move-Item -LiteralPath $BackupDir -Destination $PortableDir -Force -ErrorAction SilentlyContinue
                }
                throw
            }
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
