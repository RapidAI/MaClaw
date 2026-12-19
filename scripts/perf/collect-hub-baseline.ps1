[CmdletBinding()]
param(
    [string]$OutDir = 'baseline-capture',
    [string]$HubPprof = 'http://127.0.0.1:6060',
    [string]$HubCenterPprof = 'http://127.0.0.1:6061',
    [int]$ProfileSeconds = 30,
    [string]$HubDbPath = '',
    [string]$HubCenterDbPath = '',
    [string]$HubCenterLogPath = '',
    [int]$HubPid = 0,
    [int]$HubCenterPid = 0,
    [switch]$SkipProfiles,
    [switch]$SkipHub,
    [switch]$SkipHubCenter,
    [switch]$Strict
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
function Resolve-RepoPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    if ([System.IO.Path]::IsPathRooted($PathValue)) { return $PathValue }
    return (Join-Path $repoRoot $PathValue)
}
$goArgs = @(
    'run', './tools/hubperf', 'baseline',
    '-out', (Resolve-RepoPath $OutDir),
    '-hub-pprof', $HubPprof,
    '-hubcenter-pprof', $HubCenterPprof,
    '-profile-seconds', "$ProfileSeconds"
)
if (-not [string]::IsNullOrWhiteSpace($HubDbPath)) { $goArgs += @('-hub-db', (Resolve-RepoPath $HubDbPath)) }
if (-not [string]::IsNullOrWhiteSpace($HubCenterDbPath)) { $goArgs += @('-hubcenter-db', (Resolve-RepoPath $HubCenterDbPath)) }
if (-not [string]::IsNullOrWhiteSpace($HubCenterLogPath)) { $goArgs += @('-hubcenter-log', (Resolve-RepoPath $HubCenterLogPath)) }
if ($HubPid -gt 0) { $goArgs += @('-hub-pid', "$HubPid") }
if ($HubCenterPid -gt 0) { $goArgs += @('-hubcenter-pid', "$HubCenterPid") }
if ($SkipProfiles) { $goArgs += '-skip-profiles' }
if ($SkipHub) { $goArgs += '-skip-hub' }
if ($SkipHubCenter) { $goArgs += '-skip-hubcenter' }
if ($Strict) { $goArgs += '-strict' }
Push-Location -LiteralPath $repoRoot
try {
    & go @goArgs
    $code = $LASTEXITCODE
} finally {
    Pop-Location
}
exit $code
