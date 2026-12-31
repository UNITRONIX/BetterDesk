$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$tokens = $null
$errors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile((Join-Path $root 'betterdesk.ps1'), [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors.Message -join '; ') }
$definitions = $ast.FindAll({ param($node) $node -is [System.Management.Automation.Language.FunctionDefinitionAst] }, $true)
foreach ($definition in $definitions) { Invoke-Expression $definition.Extent.Text }

function Assert-True {
    param($Condition, [string]$Message)
    if (-not $Condition) { throw $Message }
}

function Print-Step { param($Message) }
function Print-Success { param($Message) }
function Print-Warning { param($Message) }
function Print-Error { param($Message) }
function Start-Sleep { param($Seconds) }

$directory = Join-Path $env:TEMP "betterdesk-installer-safety-$([Guid]::NewGuid().ToString('N'))"
New-Item -ItemType Directory -Path $directory | Out-Null
try {
    $script:ScriptDir = $root
    $script:CONSOLE_PATH = Join-Path $directory 'console'
    $script:RUSTDESK_PATH = Join-Path $directory 'server'
    $script:SERVER_SERVICE = 'BetterDeskInstallerTestServer'
    $script:CONSOLE_SERVICE = 'BetterDeskInstallerTestConsole'
    New-Item -ItemType Directory -Path $script:CONSOLE_PATH, $script:RUSTDESK_PATH | Out-Null
    $script:MANAGED_CONFIG_CHANGES = @()
    $script:AUTO_MODE = $true

    $failed = Test-ManagementCapabilities
    Assert-True ($failed -is [bool] -and -not $failed) 'A failed capability report was treated as successful output'

    $envFile = Join-Path $script:CONSOLE_PATH '.env'
    [IO.File]::WriteAllText((Join-Path $script:CONSOLE_PATH '.env.example'), "LOG_LEVEL=info`n")
    [IO.File]::WriteAllText($envFile, "LOG_LEVEL=warn`n")
    $script:MANAGED_CONFIG_CHANGES = @('LOG_LEVEL=invalid')
    Assert-True (-not (Set-ManagedConfiguration)) 'Invalid configuration was accepted'
    Assert-True (([IO.File]::ReadAllText($envFile)) -eq "LOG_LEVEL=warn`n") 'Invalid configuration changed the file'

    $script:MANAGED_CONFIG_CHANGES = @('PORT=5443')
    Assert-True (-not (Set-ManagedConfiguration)) 'A structural setting bypassed the dedicated setup'

    $script:RestartCalls = 0
    function Restart-Service { param($Name, $ErrorAction) $script:RestartCalls++ }
    $script:VerificationCalls = 0
    function Start-ServicesWithVerification { $script:VerificationCalls++; return ($script:VerificationCalls -gt 1) }
    $script:MANAGED_CONFIG_CHANGES = @('LOG_LEVEL=info')
    Assert-True (-not (Set-ManagedConfiguration)) 'Failed health verification reported success'
    Assert-True (([IO.File]::ReadAllText($envFile)) -eq "LOG_LEVEL=warn`n") 'Failed configuration was not rolled back'
    Assert-True ($script:RestartCalls -eq 4) 'Rollback did not restart both services'

    $script:VerificationCalls = 1
    $script:MANAGED_CONFIG_CHANGES = @('LOG_LEVEL=debug')
    Assert-True (Set-ManagedConfiguration) 'Valid configuration did not pass verification'
    Assert-True (([IO.File]::ReadAllText($envFile)) -match 'LOG_LEVEL=debug') 'Valid configuration did not reach the file'

    $source = Join-Path $directory 'source.sqlite3'
    $target = Join-Path $directory 'snapshot.sqlite3'
    'import sqlite3,sys; c=sqlite3.connect(sys.argv[1]); c.execute("CREATE TABLE test(value INTEGER)"); c.execute("INSERT INTO test VALUES(42)"); c.commit(); c.close()' | & python - $source
    if ($LASTEXITCODE -ne 0) { throw 'SQLite fixture failed' }
    Copy-SqliteSnapshot $source $target
    'import sqlite3,sys; assert sqlite3.connect(sys.argv[1]).execute("SELECT value FROM test").fetchone()[0]==42' | & python - $target
    if ($LASTEXITCODE -ne 0) { throw 'SQLite snapshot lost data' }

    $mainDefinition = ($definitions | Where-Object Name -eq 'Main').Extent.Text
    $mainDefinition = $mainDefinition.Replace('$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())', '$principal = [pscustomobject]@{}; $principal | Add-Member ScriptMethod IsInRole { return $true }')
    foreach ($success in @($false, $true)) {
        $boolean = if ($success) { '$true' } else { '$false' }
        $code = @"
$mainDefinition
function Auto-DetectPaths {}
function Install-BetterDeskConfigCommand {}
function Start-Sleep { param(`$Seconds) }
function Print-Info { param(`$Message) }
function Do-Install { `$script:InstallerOperationSucceeded=$boolean }
`$script:AUTO_MODE=`$true
`$script:UNINSTALL_MODE=`$false
`$script:MINIMAL_MODE=`$false
`$script:STATUS_MODE=`$false
`$script:DIAG_BUNDLE=`$false
`$script:MANAGED_CONFIG_CHANGES=@()
Main
"@
        $encoded = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($code))
        & powershell -NoProfile -NonInteractive -EncodedCommand $encoded
        $expected = if ($success) { 0 } else { 1 }
        Assert-True ($LASTEXITCODE -eq $expected) 'Automatic installation returned the wrong exit code'
    }
    # P9: hostd managed-instance allow-list helper renders narrow defaults and
    # honours the explicit path overrides without touching real host paths.
    $managed = Get-HostdManagedInstanceConfig
    Assert-True ($managed.EnvPath -eq (Join-Path $script:CONSOLE_PATH '.env')) 'hostd managed env path default is wrong'
    Assert-True ($managed.TLSCertPath -eq (Join-Path $script:RUSTDESK_PATH 'ssl\betterdesk.crt')) 'hostd managed TLS cert default is wrong'
    Assert-True ($managed.TLSKeyPath -eq (Join-Path $script:RUSTDESK_PATH 'ssl\betterdesk.key')) 'hostd managed TLS key default is wrong'
    Assert-True ($managed.TLSDir -eq (Join-Path $script:RUSTDESK_PATH 'ssl')) 'hostd managed TLS dir default is wrong'
    $env:HOSTD_MANAGED_ENV_PATH = (Join-Path $directory 'custom.env')
    $env:HOSTD_MANAGED_TLS_CERT_PATH = (Join-Path $directory 'custom-ssl\cert.pem')
    $env:HOSTD_MANAGED_TLS_KEY_PATH = (Join-Path $directory 'custom-ssl\key.pem')
    try {
        $managedOverride = Get-HostdManagedInstanceConfig
        Assert-True ($managedOverride.EnvPath -eq (Join-Path $directory 'custom.env')) 'hostd managed env override ignored'
        Assert-True ($managedOverride.TLSCertPath -eq (Join-Path $directory 'custom-ssl\cert.pem')) 'hostd managed cert override ignored'
        Assert-True ($managedOverride.TLSKeyPath -eq (Join-Path $directory 'custom-ssl\key.pem')) 'hostd managed key override ignored'
        Assert-True ($managedOverride.TLSDir -eq (Join-Path $directory 'custom-ssl')) 'hostd managed TLS dir override ignored'
    } finally {
        Remove-Item Env:HOSTD_MANAGED_ENV_PATH -ErrorAction SilentlyContinue
        Remove-Item Env:HOSTD_MANAGED_TLS_CERT_PATH -ErrorAction SilentlyContinue
        Remove-Item Env:HOSTD_MANAGED_TLS_KEY_PATH -ErrorAction SilentlyContinue
    }

    Write-Host 'PASS: PowerShell installer safety tests'
} finally {
    Remove-Item -LiteralPath $directory -Recurse -Force
}
