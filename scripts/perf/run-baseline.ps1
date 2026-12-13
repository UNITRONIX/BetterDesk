# BetterDesk performance baseline runner (Windows).
#
# Runs the Go benchmarks against the current working tree and writes a JSON
# record next to the other results, tagged with the commit SHA. Two runs can then
# be compared field by field instead of by memory.
#
#   .\scripts\perf\run-baseline.ps1 -Label before-a3
#   .\scripts\perf\run-baseline.ps1 -Label after-a3 -GoOnly

[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Label,

    # Benchmark run length. Keep it short: these run on a developer machine.
    [string]$BenchTime = '200x',

    # Skip the load script (k6 is optional and needs a running server).
    [switch]$GoOnly,

    # Directory holding the Go module to benchmark. Defaults to the working
    # tree. Point it at a clean worktree to record a "before" baseline without
    # stashing uncommitted work.
    [string]$ServerDir = ''
)

$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$serverDir = if ($ServerDir) { $ServerDir } else { Join-Path $repoRoot 'betterdesk-server' }
$resultsDir = Join-Path $PSScriptRoot 'results'

if (-not (Test-Path $resultsDir)) {
    New-Item -ItemType Directory -Path $resultsDir | Out-Null
}

Push-Location $serverDir
try {
    $sha = (git rev-parse HEAD).Trim()
    $branch = (git rev-parse --abbrev-ref HEAD).Trim()
    $goVersion = (& go version).Trim()

    Write-Host "Running Go benchmarks ($BenchTime) for label '$Label'..."

    $benchPattern = '^Benchmark(ListPeers|ListPeersCompressed|PeersListClientGroup|PanelCatalog|PanelSession|Metrics|AuthorizationRegistry|CopyWithPool|CopyPlain|WriteRawBytesMax|ReadRawBytesMax)'
    $packages = @('./bench/', './relay/', './codec/')
    $raw = & go test @packages -run '^$' -bench $benchPattern -benchtime $BenchTime -count 3 -benchmem 2>&1

    if ($LASTEXITCODE -ne 0) {
        throw "go test failed:`n$($raw -join "`n")"
    }
}
finally {
    Pop-Location
}

# Parse benchmark result lines. Token scanning rather than one regex, because
# `-benchmem` output inserts MB/s between ns/op and B/op when the benchmark
# calls SetBytes, and a fixed pattern silently dropped those samples.
# Sub-benchmarks (BenchmarkX/64KB-32) are kept as one entry named
# BenchmarkX/64KB so their numbers stay comparable across runs.
$samples = @{}
foreach ($line in $raw) {
    if ($line -notmatch '^(Benchmark[\w/]+?)(?:-\d+)?\s+(\d+)\s+') { continue }
    $name = $Matches[1]
    $tokens = $line -split '\s+'

    $ns = $null; $bytes = $null; $allocs = $null
    for ($i = 0; $i -lt $tokens.Count - 1; $i++) {
        switch ($tokens[$i + 1]) {
            'ns/op'     { $ns = [double]$tokens[$i] }
            'B/op'      { $bytes = [double]$tokens[$i] }
            'allocs/op' { $allocs = [double]$tokens[$i] }
        }
    }
    if ($null -eq $ns) { continue }

    if (-not $samples.ContainsKey($name)) {
        $samples[$name] = @{ ns = @(); bytes = @(); allocs = @() }
    }
    $samples[$name].ns += $ns
    if ($null -ne $bytes) { $samples[$name].bytes += $bytes }
    if ($null -ne $allocs) { $samples[$name].allocs += $allocs }
}

function Get-Median($values) {
    if (-not $values -or $values.Count -eq 0) { return $null }
    $sorted = $values | Sort-Object
    $mid = [int][math]::Floor($sorted.Count / 2)
    if ($sorted.Count % 2 -eq 1) { return $sorted[$mid] }
    return ($sorted[$mid - 1] + $sorted[$mid]) / 2
}

$benchmarks = @{}
foreach ($name in ($samples.Keys | Sort-Object)) {
    $entry = $samples[$name]
    $benchmarks[$name] = [ordered]@{
        'ns_per_op'   = [math]::Round((Get-Median $entry.ns), 1)
        'bytes_per_op' = if ($entry.bytes.Count) { [math]::Round((Get-Median $entry.bytes), 1) } else { $null }
        'allocs_per_op' = if ($entry.allocs.Count) { [math]::Round((Get-Median $entry.allocs), 1) } else { $null }
        'samples'     = $entry.ns.Count
    }
}

$record = [ordered]@{
    label            = $Label
    recorded_at      = (Get-Date).ToString('o')
    commit           = $sha
    branch           = $branch
    go_version       = $goVersion
    bench_time       = $BenchTime
    host             = "$env:COMPUTERNAME"
    cpu_count        = [Environment]::ProcessorCount
    platforms        = 'go-bench'
    benchmarks       = $benchmarks
}

$outFile = Join-Path $resultsDir "$Label.json"
$record | ConvertTo-Json -Depth 6 | Set-Content -Path $outFile -Encoding UTF8

Write-Host ""
Write-Host "Wrote $outFile"
foreach ($name in ($benchmarks.Keys | Sort-Object)) {
    $b = $benchmarks[$name]
    $allocs = if ($null -ne $b.allocs_per_op) { "$($b.allocs_per_op) allocs/op" } else { 'n/a' }
    $bytes = if ($null -ne $b.bytes_per_op) { "$($b.bytes_per_op) B/op" } else { 'n/a' }
    Write-Host ("  {0,-42} {1,12} ns/op  {2,-18} {3}" -f $name, $b.ns_per_op, $bytes, $allocs)
}

if (-not $GoOnly) {
    Write-Host ""
    Write-Host "Load scenarios need a running server. Run them manually:"
    Write-Host "  k6 run -e BASE_URL=http://127.0.0.1:21114 -e API_KEY=<key> scripts/perf/api-load.js"
    Write-Host "  k6 run -e BASE_URL=http://127.0.0.1:5000 scripts/perf/static-load.js"
}

# Compare against baseline.json when it exists and is a different label.
$baselineFile = Join-Path $PSScriptRoot 'baseline.json'
if ((Test-Path $baselineFile) -and $Label -ne 'baseline') {
    $baseline = Get-Content $baselineFile -Raw | ConvertFrom-Json
    Write-Host ""
    Write-Host "Delta vs baseline ($($baseline.label), commit $($baseline.commit)):"
    foreach ($name in ($benchmarks.Keys | Sort-Object)) {
        if (-not $baseline.benchmarks.PSObject.Properties.Name.Contains($name)) { continue }
        $now = $benchmarks[$name].ns_per_op
        $before = $baseline.benchmarks.$name.ns_per_op
        if (-not $before) { continue }
        $pct = [math]::Round((($now - $before) / $before) * 100, 1)
        $sign = if ($pct -ge 0) { '+' } else { '' }
        Write-Host ("  {0,-42} {1,10} -> {2,10} ns/op  {3}{4}%" -f $name, $before, $now, $sign, $pct)
    }
}
