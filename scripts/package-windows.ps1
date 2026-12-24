<#
.SYNOPSIS
  Packages MyCode for Windows as a portable .zip archive, an Inno Setup .exe
  installer, and a WiX v5 .msi installer.

.DESCRIPTION
  Builds MyCode.exe with CGO_ENABLED=0, -H=windowsgui, and a bundled terminal DLL.
  It generates a multi-size MyCode.ico, embeds executable metadata when go-winres
  is installed, optionally Authenticode-signs outputs
  when WINDOWS_CERTIFICATE_PFX is set, and emits:
    - MyCode-<version>-windows-<arch>.zip         (portable & in-app updater target)
    - MyCode-<version>-windows-<arch>-setup.exe   (Inno Setup installer)
    - MyCode-<version>-windows-<arch>.msi         (WiX v5 MSI installer)
    - mycode-serve-<version>-windows-<arch>.zip   (with -IncludeServe)

  Set MYCODE_REQUIRE_DISTRIBUTION=1 for mandatory signed and timestamped outputs.
  WINDOWS_CERTIFICATE_PFX can be a path or a Base64 payload. An optional password
  is read from WINDOWS_CERTIFICATE_PASSWORD.

.EXAMPLE
  .\scripts\package-windows.ps1 -Version v0.1.0 -Arch amd64 -OutDir dist
#>
[CmdletBinding()]
param(
    [string]$Version = "dev",
    [string]$Arch = "amd64",
    [string]$OutDir = "",
    [switch]$IncludeServe
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

. (Join-Path $PSScriptRoot "windows/authenticode.ps1")

$distribution = $env:MYCODE_REQUIRE_DISTRIBUTION -eq "1" -or (
    $env:GITHUB_ACTIONS -eq "true" -and $env:GITHUB_EVENT_NAME -eq "push" -and
    $env:GITHUB_REF -like "refs/tags/*"
)
if ($distribution -and [string]::IsNullOrWhiteSpace($env:WINDOWS_CERTIFICATE_PFX)) {
    throw "WINDOWS_CERTIFICATE_PFX is required for Windows distribution."
}

function Find-Executable {
    param(
        [Parameter(Mandatory = $true)][string]$Name,
        [Parameter(Mandatory = $false)][string[]]$FallbackPaths = @()
    )
    $cmd = Get-Command $Name -ErrorAction SilentlyContinue
    if ($cmd) {
        return $cmd.Source
    }
    foreach ($candidate in $FallbackPaths) {
        if ($candidate -and (Test-Path -LiteralPath $candidate)) {
            return (Resolve-Path -LiteralPath $candidate).Path
        }
    }
    return $null
}

function New-TerminalOverlay {
    param([string]$RootDir, [string]$WorkDir, [string]$GoArch)

    Invoke-Checked -FilePath "go" -Arguments @("mod", "download", "github.com/egoist/mygo")
    $moduleDir = (Invoke-Checked -FilePath "go" -Arguments @("list", "-m", "-f", "{{.Dir}}", "github.com/egoist/mygo")).Trim()
    $manifestPath = Join-Path $moduleDir "plugins/terminal/mygo-plugin.json"
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    $terminal = $manifest.libraries | Where-Object { $_.name -eq "libghostty-vt" }
    $native = $terminal.files."windows-$GoArch"
    if ($native.name -ne "ghostty-vt.dll" -or $native.sha256 -notmatch '^[a-f0-9]{64}$') {
        throw "Unexpected Windows terminal library manifest entry for $GoArch"
    }
    $dll = Join-Path $WorkDir $native.name
    Write-Host "==> Downloading libghostty-vt for windows/$GoArch"
    Invoke-WebRequest -UseBasicParsing -TimeoutSec 120 -Uri $native.url -OutFile $dll
    if ((Get-FileHash -LiteralPath $dll -Algorithm SHA256).Hash -ne $native.sha256) {
        throw "libghostty-vt SHA-256 mismatch"
    }
    $files = @{}
    $files[(Join-Path $RootDir "assets/ghostty-vt.dll")] = $dll
    $path = Join-Path $WorkDir "terminal-overlay.json"
    $json = @{ Replace = $files } | ConvertTo-Json -Depth 3
    [System.IO.File]::WriteAllText($path, $json, (New-Object System.Text.UTF8Encoding($false)))
    return $path
}

$RootDir = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
if ([string]::IsNullOrWhiteSpace($OutDir)) {
    $OutDir = Join-Path $RootDir "dist"
} elseif (-not [System.IO.Path]::IsPathRooted($OutDir)) {
    $OutDir = Join-Path $RootDir $OutDir
}

switch ($Arch.ToLowerInvariant()) {
    { $_ -in @("amd64", "x64", "x86_64") } {
        $GoArch = "amd64"
        $WixArch = "x64"
    }
    { $_ -in @("arm64", "aarch64") } {
        $GoArch = "arm64"
        $WixArch = "arm64"
    }
    default {
        throw "Unsupported Windows arch: $Arch"
    }
}

# Normalize versions:
#   - DisplayVersion: user-facing label (strips leading "v")
#   - MsiVersion: strict numeric X.Y.Z required by Windows Installer (fallback 0.0.1 for dev)
#   - WinVersion: 4-part X.Y.Z.0 for PE VERSIONINFO and Inno Setup VersionInfoVersion
$DisplayVersion = $Version.TrimStart("v")
$NumericCore = ($DisplayVersion -split "-", 2)[0]
if ($NumericCore -notmatch '^\d+\.\d+\.\d+$' -or $NumericCore -eq "0.0.0") {
    $MsiVersion = "0.0.1"
} else {
    $MsiVersion = $NumericCore
}
$WinVersion = "$MsiVersion.0"

$IsccPath = Find-Executable -Name "iscc" -FallbackPaths @(
    (Join-Path ${env:ProgramFiles(x86)} "Inno Setup 6\ISCC.exe"),
    (Join-Path $env:ProgramFiles "Inno Setup 6\ISCC.exe")
)
if (-not $IsccPath) {
    throw "Inno Setup compiler (iscc.exe) not found. Install Inno Setup 6 and ensure iscc is on PATH."
}

$WixPath = Find-Executable -Name "wix" -FallbackPaths @(
    (Join-Path $env:USERPROFILE ".dotnet\tools\wix.exe")
)
if (-not $WixPath) {
    throw "WiX CLI (wix.exe) not found. Install WiX v5 via: dotnet tool install --global wix --version 5.0.2"
}

$WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("mycode-win-pkg-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $WorkDir -Force | Out-Null
New-Item -ItemType Directory -Path $OutDir -Force | Out-Null

$SysoPath = Join-Path $RootDir ("rsrc_windows_{0}.syso" -f $GoArch)
$signingCert = $null
$SignToolPath = $null

$pfxSource = $env:WINDOWS_CERTIFICATE_PFX
$pfxPassword = $env:WINDOWS_CERTIFICATE_PASSWORD
try {
    # Child tools (including Go dependencies) must never inherit signing material.
    $env:WINDOWS_CERTIFICATE_PFX = $null
    $env:WINDOWS_CERTIFICATE_PASSWORD = $null
    $signingCert = Get-MyCodeSigningCertificate -Pfx $pfxSource -Password $pfxPassword -Required:$distribution
    if ($signingCert) {
        $SignToolPath = Find-Executable -Name "signtool"
        if (-not $SignToolPath) {
            $kitSignTools = @(Get-ChildItem -Path (Join-Path ${env:ProgramFiles(x86)} "Windows Kits\10\bin") -Filter "signtool.exe" -Recurse -ErrorAction SilentlyContinue |
                Where-Object { $_.FullName -like "*\x64\signtool.exe" } |
                Sort-Object FullName -Descending)
            if ($kitSignTools.Count -gt 0) {
                $SignToolPath = $kitSignTools[0].FullName
            }
        }
        if (-not $SignToolPath) {
            throw "WINDOWS_CERTIFICATE_PFX is set, but signtool.exe could not be found."
        }
    }
    $signOptions = @{ Certificate = $signingCert; SignTool = $SignToolPath; Required = $distribution }

    # 1. Generate multi-resolution MyCode.ico from assets/icon.png.
    $IconPng = Join-Path $RootDir "assets\icon.png"
    if (-not (Test-Path -LiteralPath $IconPng)) {
        throw "Missing icon source: $IconPng"
    }
    $IconPath = Join-Path $WorkDir "MyCode.ico"
    Write-Host "==> Generating MyCode.ico from assets/icon.png"
    Push-Location $RootDir
    try {
        Invoke-Checked -FilePath "go" -Arguments @("run", "scripts/windows/makeico.go", $IconPng, $IconPath)
    } finally {
        Pop-Location
    }

    # 2. Optionally embed PE icon and version metadata via go-winres.
    $GoPathBin = ""
    try {
        $gp = (& go env GOPATH 2>$null)
        if ($gp) { $GoPathBin = Join-Path $gp.Trim() "bin\go-winres.exe" }
    } catch {}
    $WinresPath = Find-Executable -Name "go-winres" -FallbackPaths @(
        $GoPathBin,
        (Join-Path $env:USERPROFILE "go\bin\go-winres.exe")
    )
    if ($WinresPath) {
        Write-Host "==> Embedding Windows icon & version resources via go-winres ($GoArch)"
        $WinresConfig = [ordered]@{
            RT_GROUP_ICON = [ordered]@{
                # MyGo loads the executable icon by resource ID 1 for Windows notifications.
                "#1" = [ordered]@{
                    "0000" = "MyCode.ico"
                }
            }
            RT_VERSION = [ordered]@{
                "#1" = [ordered]@{
                    "0000" = [ordered]@{
                        fixed = [ordered]@{
                            file_version    = $WinVersion
                            product_version = $WinVersion
                        }
                        info = [ordered]@{
                            "0409" = [ordered]@{
                                CompanyName      = "MyCode"
                                FileDescription  = "MyCode - Parallel AI coding agents in isolated Git worktrees"
                                FileVersion      = $DisplayVersion
                                InternalName     = "MyCode"
                                OriginalFilename = "MyCode.exe"
                                ProductName      = "MyCode"
                                ProductVersion   = $DisplayVersion
                            }
                        }
                    }
                }
            }
        }
        $WinresJsonPath = Join-Path $WorkDir "winres.json"
        # Write UTF-8 without BOM so Go's JSON parser reads it on both Windows PowerShell 5.1 and pwsh 7+.
        $WinresJson = $WinresConfig | ConvertTo-Json -Depth 8
        [System.IO.File]::WriteAllText($WinresJsonPath, $WinresJson, [System.Text.UTF8Encoding]::new($false))
        if (Test-Path -LiteralPath $SysoPath) {
            Remove-Item -LiteralPath $SysoPath -Force
        }
        Invoke-Checked -FilePath $WinresPath -Arguments @(
            "make",
            "--in", $WinresJsonPath,
            "--out", (Join-Path $RootDir "rsrc"),
            "--arch", $GoArch
        )
    } else {
        Write-Warning "go-winres not found; MyCode.exe will be built without embedded PE icon/version resources."
    }

    # 3. Compile pure-Go MyCode.exe.
    $StageDir = Join-Path $WorkDir "stage"
    New-Item -ItemType Directory -Path $StageDir -Force | Out-Null
    $ExePath = Join-Path $StageDir "MyCode.exe"

    Write-Host "==> Building MyCode $Version (windows/$GoArch)"
    $prevCgo = $env:CGO_ENABLED
    $prevGoos = $env:GOOS
    $prevGoarch = $env:GOARCH
    Push-Location $RootDir
    try {
        $env:CGO_ENABLED = "0"
        $env:GOOS = "windows"
        $env:GOARCH = $GoArch
        $terminalOverlay = New-TerminalOverlay -RootDir $RootDir -WorkDir $WorkDir -GoArch $GoArch
        $ldflags = "-s -w -H=windowsgui -X main.version=$Version"
        Invoke-Checked -FilePath "go" -Arguments @("build", "-trimpath", "-tags", "mycode_release", "-overlay", $terminalOverlay, "-ldflags", $ldflags, "-o", $ExePath, ".")
        if ($IncludeServe) {
            $serveExe = Join-Path $StageDir "mycode-serve.exe"
            Invoke-Checked -FilePath "go" -Arguments @(
                "build", "-trimpath", "-ldflags", "-s -w -X main.version=$Version",
                "-o", $serveExe, "./cmd/mycode-serve"
            )
        }
    } finally {
        $env:CGO_ENABLED = $prevCgo
        $env:GOOS = $prevGoos
        $env:GOARCH = $prevGoarch
        Pop-Location
    }

    Invoke-MyCodeSigning @signOptions -TargetPath $ExePath

    # Ship the same independently verified sidecar as macOS and Linux.
    $CatalogDir = Join-Path $StageDir "catalog"
    Push-Location $RootDir
    try {
        $env:CGO_ENABLED = "0"
        $pluginArgs = @("run", "./tools/pluginpack", "-only", "agent-universal", "-out", $CatalogDir, "-goos", "windows", "-goarch", $GoArch, "-verify")
        if ($env:MYCODE_PLUGIN_SIGNING_KEY_HEX) {
            $pluginArgs += "-sign-key-env"
        }
        Invoke-Checked -FilePath "go" -Arguments $pluginArgs
        $UniversalPath = (Get-ChildItem -LiteralPath $CatalogDir -Filter "mycode-agent-universal-*.mcpkg" | Select-Object -First 1).FullName
        if (!$UniversalPath) { throw "Universal API package missing" }
    } finally {
        $env:CGO_ENABLED = $prevCgo
        Pop-Location
    }

    # 4. Package portable .zip (in-app updater target).
    $LicensePath = Join-Path $StageDir "LICENSE"
    $licenses = @(
        (Get-Content -LiteralPath (Join-Path $RootDir "LICENSE") -Raw).TrimEnd()
        "libghostty-vt"
        (Get-Content -LiteralPath (Join-Path $RootDir "assets/licenses/ghostty.txt") -Raw).TrimEnd()
    )
    $lineBreak = [System.Environment]::NewLine
    [System.IO.File]::WriteAllText($LicensePath, ($licenses -join ($lineBreak + $lineBreak)) + $lineBreak, (New-Object System.Text.UTF8Encoding($false)))
    $ZipPath = Join-Path $OutDir ("MyCode-{0}-windows-{1}.zip" -f $Version, $GoArch)
    if (Test-Path -LiteralPath $ZipPath) {
        Remove-Item -LiteralPath $ZipPath -Force
    }
    Write-Host "==> Creating $ZipPath"
    Compress-Archive -LiteralPath $ExePath, $LicensePath, $CatalogDir -DestinationPath $ZipPath -CompressionLevel Optimal

    if ($IncludeServe) {
        Invoke-MyCodeSigning @signOptions -TargetPath $serveExe
        $serveZip = Join-Path $OutDir ("mycode-serve-{0}-windows-{1}.zip" -f $Version, $GoArch)
        $serveLicense = Join-Path $RootDir "LICENSE"
        Compress-Archive -LiteralPath $serveExe, $serveLicense, $CatalogDir -DestinationPath $serveZip -CompressionLevel Optimal -Force
    }

    # 5. Package Inno Setup installer (.exe).
    $SetupBaseName = "MyCode-{0}-windows-{1}-setup" -f $Version, $GoArch
    $SetupPath = Join-Path $OutDir ($SetupBaseName + ".exe")
    if (Test-Path -LiteralPath $SetupPath) {
        Remove-Item -LiteralPath $SetupPath -Force
    }
    if ($GoArch -eq "amd64") {
        # Inno Setup 6.3+ introduced x64compatible (allows x64 emulation on Windows ARM64);
        # fall back to x64 on older 6.0-6.2 installations.
        $isccInfo = (Get-Item -LiteralPath $IsccPath).VersionInfo
        if ($isccInfo.FileMajorPart -gt 6 -or ($isccInfo.FileMajorPart -eq 6 -and $isccInfo.FileMinorPart -ge 3)) {
            $InnoArch = "x64compatible"
        } else {
            $InnoArch = "x64"
        }
    } else {
        $InnoArch = "arm64"
    }

    $IssPath = Join-Path $RootDir "scripts\windows\mycode.iss"
    Write-Host "==> Creating $SetupPath (Inno Setup, arch=$InnoArch)"
    Invoke-Checked -FilePath $IsccPath -Arguments @(
        "/Qp",
        "/DAppVersion=$DisplayVersion",
        "/DNumericVersion=$WinVersion",
        "/DArchAllowed=$InnoArch",
        "/DArchInstall64Bit=$InnoArch",
        "/DExePath=$ExePath",
        "/DLicensePath=$LicensePath",
        "/DUniversalPath=$UniversalPath",
        "/DIconPath=$IconPath",
        "/DOutputDir=$OutDir",
        "/DOutputBaseFilename=$SetupBaseName",
        $IssPath
    )
    Invoke-MyCodeSigning @signOptions -TargetPath $SetupPath

    # 6. Package WiX v5 MSI installer (.msi).
    $MsiPath = Join-Path $OutDir ("MyCode-{0}-windows-{1}.msi" -f $Version, $GoArch)
    if (Test-Path -LiteralPath $MsiPath) {
        Remove-Item -LiteralPath $MsiPath -Force
    }
    $WxsPath = Join-Path $RootDir "scripts\windows\mycode.wxs"
    Write-Host "==> Creating $MsiPath (WiX v5, arch=$WixArch)"
    Invoke-Checked -FilePath $WixPath -Arguments @(
        "build",
        $WxsPath,
        "-arch", $WixArch,
        "-d", "MsiVersion=$MsiVersion",
        "-d", "ExePath=$ExePath",
        "-d", "LicensePath=$LicensePath",
        "-d", "UniversalPath=$UniversalPath",
        "-d", "IconPath=$IconPath",
        "-o", $MsiPath
    )
    Invoke-MyCodeSigning @signOptions -TargetPath $MsiPath

    Write-Host "==> Packaged:"
    $outputs = @($ZipPath, $SetupPath, $MsiPath)
    if ($IncludeServe) { $outputs += $serveZip }
    Get-Item -LiteralPath $outputs | Format-Table -Property @("Name", "Length") -AutoSize
} finally {
    $env:WINDOWS_CERTIFICATE_PFX = $pfxSource
    $env:WINDOWS_CERTIFICATE_PASSWORD = $pfxPassword
    if ($signingCert) { $signingCert.Dispose() }
    if (Test-Path -LiteralPath $SysoPath) {
        Remove-Item -LiteralPath $SysoPath -Force -ErrorAction SilentlyContinue
    }
    if (Test-Path -LiteralPath $WorkDir) {
        Remove-Item -LiteralPath $WorkDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}
