[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)][string]$Url,
    [int]$Concurrency = 4,
    [string]$Duration = '30s',
    [string]$Warmup = '0s',
    [string]$Message = '',
    [string]$MessageFile = '',
    [string]$Interval = '0s',
    [switch]$ExpectResponse,
    [string]$Timeout = '10s',
    [double]$MaxErrorRate = 0,
    [double]$MaxP99Ms = 0,
    [double]$MinRps = 0,
    [string]$Report = ''
)

if ([string]::IsNullOrWhiteSpace($Message) -and [string]::IsNullOrWhiteSpace($MessageFile)) {
    throw 'either -Message or -MessageFile is required'
}

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
function Resolve-RepoPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    if ([System.IO.Path]::IsPathRooted($PathValue)) { return $PathValue }
    return (Join-Path $repoRoot $PathValue)
}
$inv = [System.Globalization.CultureInfo]::InvariantCulture
$goArgs = @('run', './tools/hubperf', 'wsload', '-url', $Url, '-concurrency', "$Concurrency", '-duration', $Duration, '-warmup', $Warmup, '-interval', $Interval, '-timeout', $Timeout, '-max-error-rate', $MaxErrorRate.ToString($inv), '-max-p99-ms', $MaxP99Ms.ToString($inv), '-min-rps', $MinRps.ToString($inv))
if (-not [string]::IsNullOrWhiteSpace($Message)) { $goArgs += @('-message', $Message) }
if (-not [string]::IsNullOrWhiteSpace($MessageFile)) { $goArgs += @('-message-file', (Resolve-RepoPath $MessageFile)) }
if ($ExpectResponse) { $goArgs += '-expect-response' }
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
