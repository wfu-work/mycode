# Signing helpers shared by the package script and offline release tests.
function Invoke-Checked {
    param(
        [Parameter(Mandatory = $true)][string]$FilePath,
        [string[]]$Arguments = @()
    )
    & $FilePath @Arguments
    if ($LASTEXITCODE -ne 0) {
        # Never echo arguments, which can include sensitive build settings.
        throw "Command failed with exit code ${LASTEXITCODE}: $(Split-Path -Leaf $FilePath)"
    }
}

function Get-MyCodeSigningCertificate {
    param([string]$Pfx, [string]$Password, [switch]$Required)

    if ([string]::IsNullOrWhiteSpace($Pfx)) {
        if ($Required -or $Password) {
            throw "WINDOWS_CERTIFICATE_PFX is required for distribution or when a password is supplied."
        }
        return $null
    }

    # Keep PFX bytes and password out of files, process arguments and error text.
    # No PersistKeySet: the temporary key container is released on disposal.
    $bytes = $null
    try {
        if ($Pfx.Length -le 260 -and (Test-Path -LiteralPath $Pfx -PathType Leaf -ErrorAction SilentlyContinue)) {
            $bytes = [IO.File]::ReadAllBytes((Resolve-Path -LiteralPath $Pfx).Path)
        } else {
            $bytes = [Convert]::FromBase64String($Pfx)
        }
        $flags = [Security.Cryptography.X509Certificates.X509KeyStorageFlags]::UserKeySet
        $cert = [Security.Cryptography.X509Certificates.X509Certificate2]::new($bytes, $Password, $flags)
    } catch {
        throw "Cannot load Windows signing certificate. Check PFX and password."
    } finally {
        if ($bytes) { [Array]::Clear($bytes, 0, $bytes.Length) }
    }
    if (-not $cert.HasPrivateKey -or $cert.NotBefore -gt (Get-Date) -or $cert.NotAfter -le (Get-Date)) {
        $cert.Dispose()
        throw "Windows signing requires an unexpired certificate with a private key."
    }
    return $cert
}

function Invoke-MyCodeSigning {
    param(
        [Parameter(Mandatory = $true)][string]$TargetPath,
        $Certificate,
        [string]$SignTool,
        [switch]$Required
    )
    if (-not $Certificate) {
        if ($Required) { throw "Distribution requires a Windows signing certificate." }
        return
    }
    if (-not $SignTool) { throw "Windows signing requires signtool.exe." }
    $timestamp = if ($env:WINDOWS_TIMESTAMP_URL) { $env:WINDOWS_TIMESTAMP_URL } else { "http://timestamp.digicert.com" }
    Write-Host "==> Signing and verifying $(Split-Path -Leaf $TargetPath)"
    $null = Set-AuthenticodeSignature -LiteralPath $TargetPath -Certificate $Certificate -HashAlgorithm SHA256 -ErrorAction Stop
    Invoke-Checked -FilePath $SignTool -Arguments @("timestamp", "/tr", $timestamp, "/td", "SHA256", $TargetPath)
    Invoke-Checked -FilePath $SignTool -Arguments @("verify", "/pa", "/tw", $TargetPath)
    $signature = Get-AuthenticodeSignature -LiteralPath $TargetPath -ErrorAction Stop
    if ($signature.Status -ne 'Valid' -or -not $signature.TimeStamperCertificate -or
        -not $signature.SignerCertificate -or $signature.SignerCertificate.Thumbprint -ne $Certificate.Thumbprint) {
        throw "Invalid Windows signature, timestamp or signer for $(Split-Path -Leaf $TargetPath)."
    }
}
