# BetterDesk Helpdesk client configuration helper (Windows).
#
# Relocates the signed connection config (base64 of [64-byte signature][canonical
# JSON]) from a plaintext file into the current user's DPAPI-protected registry
# store and deletes the plaintext copy:
#
#   HKCU\Software\BetterDesk\Client\config  value: config_enc  (REG_BINARY)
#
# The BetterDesk Client verifies the Ed25519 signature against the key pinned in
# the binary whenever it reads the config back; this helper only protects the
# blob at rest. Run once per installation:
#
#   powershell -ExecutionPolicy Bypass -File setup.ps1 -ConfigPath <config.b64>
param(
    [Parameter(Mandatory = $true)][string]$ConfigPath
)

$ErrorActionPreference = 'Stop'

if (-not (Test-Path -LiteralPath $ConfigPath)) {
    Write-Error "config file not found: $ConfigPath"
    exit 1
}

$payload = [System.IO.File]::ReadAllText($ConfigPath).Trim()
if ([string]::IsNullOrWhiteSpace($payload)) {
    Write-Error 'config file is empty'
    exit 1
}

try {
    Add-Type -AssemblyName System.Security -ErrorAction Stop
} catch {
    # PowerShell 7 on Windows ships DPAPI without the legacy assembly; continue.
}

$bytes = [System.Text.Encoding]::UTF8.GetBytes($payload)
$protected = [System.Security.Cryptography.ProtectedData]::Protect(
    $bytes, $null, [System.Security.Cryptography.DataProtectionScope]::CurrentUser)
if ($null -eq $protected) {
    Write-Error 'DPAPI protection failed'
    exit 1
}

$storeKey = 'HKCU:\Software\BetterDesk\Client\config'
if (-not (Test-Path $storeKey)) {
    New-Item -Path $storeKey -Force | Out-Null
}
New-ItemProperty -Path $storeKey -Name 'config_enc' -PropertyType Binary -Value $protected -Force | Out-Null

Remove-Item -LiteralPath $ConfigPath -Force
Write-Output 'BetterDesk client configuration stored (DPAPI, current user).'