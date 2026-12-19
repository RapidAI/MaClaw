[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Scenario,
    [string]$BaseUrl = '',
    [int]$Concurrency = 16,
    [string]$Duration = '30s',
    [string]$Warmup = '0s',
    [string]$Timeout = '30s',
    [long]$Requests = 0,
    [double]$MaxErrorRate = 0,
    [double]$MaxP99Ms = 0,
    [double]$MinRps = 0,
    [string]$Report = ''
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
function Resolve-RepoPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    if ([System.IO.Path]::IsPathRooted($PathValue)) { return $PathValue }
    return (Join-Path $repoRoot $PathValue)
}
$inv = [System.Globalization.CultureInfo]::InvariantCulture
$goArgs = @('run', './tools/hubperf', 'loadgen', '-scenario', (Resolve-RepoPath $Scenario), '-concurrency', "$Concurrency", '-duration', $Duration, '-warmup', $Warmup, '-timeout', $Timeout, '-requests', "$Requests", '-max-error-rate', $MaxErrorRate.ToString($inv), '-max-p99-ms', $MaxP99Ms.ToString($inv), '-min-rps', $MinRps.ToString($inv))
if (-not [string]::IsNullOrWhiteSpace($BaseUrl)) {
    $goArgs += @('-base-url', $BaseUrl)
}
if (-not [string]::IsNullOrWhiteSpace($Report)) {
    $goArgs += @('-report', (Resolve-RepoPath $Report))
}
Push-Location -LiteralPath $repoRoot
try {
    & go @goArgs
    $code = $LASTEXITCODE
} finally {
    Pop-Location
}
exit $code
