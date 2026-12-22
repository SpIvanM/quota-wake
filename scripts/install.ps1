$ErrorActionPreference = 'Stop'

$Repo = if ($env:QUOTA_WAKE_REPO) { $env:QUOTA_WAKE_REPO } else { 'SpIvanM/quota-wake' }
$Version = $env:QUOTA_WAKE_VERSION
$InstallDir = if ($env:QUOTA_WAKE_INSTALL_DIR) { $env:QUOTA_WAKE_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\quota-wake' }
$NoSetup = $env:QUOTA_WAKE_NO_SETUP

function Get-Arch {
    $raw = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    switch ($raw) {
        'x64' { return 'amd64' }
        'amd64' { return 'amd64' }
        'arm64' { return 'arm64' }
        default { throw "Unsupported architecture: $raw" }
    }
}

$Arch = Get-Arch
$Asset = "quota-wake_windows_${Arch}.zip"

if ($Version) {
    $BaseUrl = "https://github.com/${Repo}/releases/download/${Version}"
} else {
    $BaseUrl = "https://github.com/${Repo}/releases/latest/download"
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("quota-wake-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $TmpDir | Out-Null

try {
    $ArchivePath = Join-Path $TmpDir $Asset
    $ChecksumsPath = Join-Path $TmpDir 'checksums.txt'

    Write-Host "Downloading $Asset from $Repo..."
    Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile $ArchivePath -UseBasicParsing
    Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing

    $Expected = $null
    foreach ($line in Get-Content $ChecksumsPath) {
        $trimmed = $line.Trim()
        if (-not $trimmed -or $trimmed.StartsWith('#')) { continue }
        $parts = $trimmed -split '\s+'
        if ($parts.Length -ge 2) {
            $file = $parts[1].TrimStart('*')
            if ($file -eq $Asset) {
                $Expected = $parts[0].ToLowerInvariant()
                break
            }
        }
    }
    if (-not $Expected) {
        throw "Checksum entry not found for $Asset"
    }

    $Actual = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Actual -ne $Expected) {
        throw "Checksum mismatch for $Asset (got $Actual, want $Expected)"
    }

    $ExtractDir = Join-Path $TmpDir 'extract'
    Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force

    $ExtractedBin = Join-Path $ExtractDir 'quota-wake.exe'
    if (-not (Test-Path $ExtractedBin)) {
        throw "Archive did not contain quota-wake.exe"
    }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $TargetBin = Join-Path $InstallDir 'quota-wake.exe'
    $OldBin = "$TargetBin.old"

    if (Test-Path $OldBin) {
        Remove-Item $OldBin -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path $TargetBin) {
        Move-Item -Path $TargetBin -Destination $OldBin -Force
    }
    Move-Item -Path $ExtractedBin -Destination $TargetBin -Force

    Write-Host "Installed quota-wake to $TargetBin"

    $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $UserPath) { $UserPath = '' }
    $Parts = $UserPath -split ';' | Where-Object { $_ -ne '' }
    if ($Parts -notcontains $InstallDir) {
        $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
        [Environment]::SetEnvironmentVariable('Path', $NewPath, 'User')
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to user PATH."
    }

    if ($NoSetup -ne '1') {
        & $TargetBin setup
    }
} finally {
    if (Test-Path $TmpDir) {
        Remove-Item -Path $TmpDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
