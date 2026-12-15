# Offline signing policy checks. No installed identities, SDK tools or internet required.
Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"
. (Join-Path $PSScriptRoot "windows/authenticode.ps1")

function Assert-Rejected {
    param([scriptblock]$Action, [string]$Expected)
    try {
        & $Action
    } catch {
        $message = $_.Exception.Message
        if ($message -match "PRIVATE_FIXTURE" -or $message -notmatch $Expected) {
            throw "Unexpected or unredacted error for rejection case $Expected"
        }
        return
    }
    throw "Expected rejection: $Expected"
}

if ($null -ne (Get-MyCodeSigningCertificate)) { throw "Unexpected QA certificate" }
Assert-Rejected { Get-MyCodeSigningCertificate -Required } "WINDOWS_CERTIFICATE_PFX"
Assert-Rejected { Get-MyCodeSigningCertificate -Password "PRIVATE_FIXTURE" } "WINDOWS_CERTIFICATE_PFX"
Assert-Rejected { Get-MyCodeSigningCertificate -Pfx "!PRIVATE_FIXTURE!" } "Cannot load"
Invoke-MyCodeSigning -TargetPath "fixture.exe"
Assert-Rejected { Invoke-MyCodeSigning -TargetPath "fixture.exe" -Required } "requires a Windows signing certificate"

# Verify that a native tool failure never includes its argument list.
function Invoke-OfflineFailure { $global:LASTEXITCODE = 19 }
Assert-Rejected { Invoke-Checked -FilePath "Invoke-OfflineFailure" -Arguments @("PRIVATE_FIXTURE") } "exit code 19"
$global:LASTEXITCODE = 0

# The real signing cmdlets and SignTool are never invoked by these checks.
$script:calls = [Collections.Generic.List[string]]::new()
function Set-AuthenticodeSignature {
    [CmdletBinding()]
    param($LiteralPath, $Certificate, $HashAlgorithm)
    if ($HashAlgorithm -ne "SHA256") { throw "Unexpected hash algorithm" }
    $script:calls.Add("sign")
}
function Invoke-Checked {
    param([string]$FilePath, [string[]]$Arguments)
    if ($Arguments -contains "/p" -or $Arguments -contains "/f") { throw "Signing credentials on command line" }
    $script:calls.Add($Arguments[0])
}
function Get-AuthenticodeSignature {
    [CmdletBinding()]
    param($LiteralPath)
    return $script:signature
}

$cert = [PSCustomObject]@{ Thumbprint = "AA" }
$sign = @{ TargetPath = "fixture.exe"; Certificate = $cert; SignTool = "mock"; Required = $true }
$script:signature = [PSCustomObject]@{
    Status = "Valid"
    TimeStamperCertificate = "timestamp"
    SignerCertificate = $cert
}
Invoke-MyCodeSigning @sign
if (($script:calls -join ",") -ne "sign,timestamp,verify") { throw "Incomplete signing sequence" }
$script:signature.Status = "HashMismatch"
Assert-Rejected { Invoke-MyCodeSigning @sign } "Invalid Windows signature"
$script:signature.Status = "Valid"
$script:signature.TimeStamperCertificate = $null
Assert-Rejected { Invoke-MyCodeSigning @sign } "Invalid Windows signature"
$script:signature.TimeStamperCertificate = "timestamp"
$script:signature.SignerCertificate = [PSCustomObject]@{ Thumbprint = "BB" }
Assert-Rejected { Invoke-MyCodeSigning @sign } "Invalid Windows signature"

$errors = $null
$tokens = $null
$package = Join-Path $PSScriptRoot "package-windows.ps1"
$ast = [Management.Automation.Language.Parser]::ParseFile($package, [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw $errors[0] }
# Tag pushes must refuse a missing certificate even if the workflow flag is lost.
$saved = @{}
try {
    foreach ($key in "MYCODE_REQUIRE_DISTRIBUTION", "GITHUB_ACTIONS", "GITHUB_EVENT_NAME", "GITHUB_REF", "WINDOWS_CERTIFICATE_PFX") {
        $saved[$key] = [Environment]::GetEnvironmentVariable($key)
    }
    $env:MYCODE_REQUIRE_DISTRIBUTION = "0"
    $env:GITHUB_ACTIONS = "true"
    $env:GITHUB_EVENT_NAME = "push"
    $env:GITHUB_REF = "refs/tags/v1.2.3"
    $env:WINDOWS_CERTIFICATE_PFX = $null
    Assert-Rejected { & $package -Version v1.2.3 -IncludeServe } "WINDOWS_CERTIFICATE_PFX is required"
} finally {
    foreach ($key in $saved.Keys) {
        [Environment]::SetEnvironmentVariable($key, $saved[$key])
    }
}
$targets = $ast.FindAll({
    param($node)
    $node -is [Management.Automation.Language.CommandAst] -and $node.GetCommandName() -eq "Invoke-MyCodeSigning"
}, $true)
foreach ($target in '$ExePath', '$serveExe', '$SetupPath', '$MsiPath') {
    if ($targets.Extent.Text -notcontains "Invoke-MyCodeSigning @signOptions -TargetPath $target") {
        throw "Missing signing step for $target"
    }
}
Write-Host "Windows distribution checks passed."
