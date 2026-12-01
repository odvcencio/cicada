<#
.SYNOPSIS
Install the Cicada CLI on Windows with SHA-256 verification.

.DESCRIPTION
Downloads SHA256SUMS.txt and the Windows release archive for Cicada,
verifies the SHA-256 digest with Get-FileHash before extracting,
installs cicada.exe, and prints user PATH instructions if needed.

.EXAMPLE
powershell -ExecutionPolicy Bypass -File scripts/install.ps1 -Version v0.1.0
#>
[CmdletBinding()]
param(
    [string]$Version = $(if ($env:CICADA_VERSION) { $env:CICADA_VERSION } else { "latest" }),
    [string]$Dir = $(if ($env:CICADA_INSTALL_DIR) { $env:CICADA_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "Programs\Cicada\bin" }),
    [string]$BaseUrl = $(if ($env:CICADA_BASE_URL) { $env:CICADA_BASE_URL } else { "" }),
    [switch]$DryRun,
    [switch]$Help
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

if ($Help) {
    Write-Output "Usage: install.ps1 [-Version <ver>] [-Dir <path>] [-BaseUrl <url>] [-DryRun]"
    exit 0
}

$arch = "amd64"
if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") {
    $arch = "amd64"
}

$tagVersion = "latest"
if ($Version -ne "latest") {
    $bare = $Version.TrimStart("v")
    $tagVersion = "v$bare"
}

if ([string]::IsNullOrWhiteSpace($BaseUrl)) {
    if ($tagVersion -eq "latest") {
        $BaseUrl = "https://github.com/odvcencio/cicada/releases/latest/download"
    } else {
        $BaseUrl = "https://github.com/odvcencio/cicada/releases/download/$tagVersion"
    }
}
$BaseUrl = $BaseUrl.TrimEnd("/")

$plannedArchive = if ($tagVersion -eq "latest") {
    "cicada-<latest>-windows-$arch.zip"
} else {
    "cicada-$tagVersion-windows-$arch.zip"
}

if ($DryRun) {
    Write-Output "Dry run:"
    Write-Output "  platform:     windows/$arch"
    Write-Output "  version:      $tagVersion"
    Write-Output "  base-url:     $BaseUrl"
    Write-Output "  checksums:    $BaseUrl/SHA256SUMS.txt"
    Write-Output "  archive:      $BaseUrl/$plannedArchive"
    Write-Output "  destination:  $(Join-Path $Dir 'cicada.exe')"
    exit 0
}

function Get-ReleaseFile {
    param(
        [Parameter(Mandatory = $true)][string]$Uri,
        [Parameter(Mandatory = $true)][string]$OutFile
    )
    if ($Uri.StartsWith("file://")) {
        $localPath = ([System.Uri]$Uri).LocalPath
        if (-not (Test-Path -LiteralPath $localPath -PathType Leaf)) {
            throw "Local file not found: $localPath"
        }
        Copy-Item -LiteralPath $localPath -Destination $OutFile -Force
        return
    }
    Invoke-WebRequest -Uri $Uri -OutFile $OutFile -UseBasicParsing
}

$tempRoot = Join-Path ([System.IO.Path]::GetTempPath()) ("cicada-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $tempRoot -Force | Out-Null

try {
    $sumsPath = Join-Path $tempRoot "SHA256SUMS.txt"
    Write-Output "Fetching checksums from $BaseUrl/SHA256SUMS.txt..."
    Get-ReleaseFile -Uri "$BaseUrl/SHA256SUMS.txt" -OutFile $sumsPath

    $sumLines = Get-Content -LiteralPath $sumsPath -Encoding UTF8
    $expectedSha = $null
    $archiveName = $null

    if ($tagVersion -eq "latest") {
        $pattern = "^([0-9a-fA-F]{64})\s+\*?(cicada-.+-windows-$arch\.zip)$"
        $matchesList = @()
        foreach ($line in $sumLines) {
            if ($line.Trim() -match $pattern) {
                $matchesList += [PSCustomObject]@{ Sha = $Matches[1].ToLowerInvariant(); Name = $Matches[2] }
            }
        }
        if ($matchesList.Count -ne 1) {
            throw "Expected 1 checksum entry for windows-$arch in SHA256SUMS.txt, found $($matchesList.Count)."
        }
        $expectedSha = $matchesList[0].Sha
        $archiveName = $matchesList[0].Name
    } else {
        $archiveName = "cicada-$tagVersion-windows-$arch.zip"
        $escapedName = [regex]::Escape($archiveName)
        $pattern = "^([0-9a-fA-F]{64})\s+\*?($escapedName)$"
        $matchesList = @()
        foreach ($line in $sumLines) {
            if ($line.Trim() -match $pattern) {
                $matchesList += $Matches[1].ToLowerInvariant()
            }
        }
        if ($matchesList.Count -ne 1) {
            throw "Checksum entry for $archiveName not found (or duplicated) in SHA256SUMS.txt."
        }
        $expectedSha = $matchesList[0]
    }

    $archivePath = Join-Path $tempRoot $archiveName
    Write-Output "Downloading $BaseUrl/$archiveName..."
    Get-ReleaseFile -Uri "$BaseUrl/$archiveName" -OutFile $archivePath

    $actualSha = (Get-FileHash -LiteralPath $archivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($actualSha -ne $expectedSha) {
        throw "SHA-256 checksum mismatch for $archiveName (expected $expectedSha, got $actualSha)."
    }
    Write-Output "Verified SHA-256 checksum for $archiveName."

    $extractDir = Join-Path $tempRoot "extract"
    Expand-Archive -LiteralPath $archivePath -DestinationPath $extractDir -Force

    $exe = Get-ChildItem -Path $extractDir -Filter "cicada.exe" -File -Recurse | Select-Object -First 1
    if ($null -eq $exe) {
        throw "cicada.exe not found inside $archiveName."
    }

    New-Item -ItemType Directory -Path $Dir -Force | Out-Null
    $destExe = Join-Path $Dir "cicada.exe"
    Copy-Item -LiteralPath $exe.FullName -Destination $destExe -Force

    Write-Output "Installed cicada.exe to $destExe"
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $pathParts = if ($userPath) { $userPath.Split(";") | ForEach-Object { $_.Trim().TrimEnd("\") } } else { @() }
    $normalizedDir = $Dir.TrimEnd("\")
    if ($pathParts -notcontains $normalizedDir) {
        Write-Output ""
        Write-Output "Add Cicada to your user PATH in PowerShell:"
        Write-Output "  `$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')"
        Write-Output "  [Environment]::SetEnvironmentVariable('Path', `"`$userPath;$Dir`", 'User')"
        Write-Output "Then restart your terminal and run: cicada --help"
    }
} finally {
    if (Test-Path -LiteralPath $tempRoot) {
        Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}
