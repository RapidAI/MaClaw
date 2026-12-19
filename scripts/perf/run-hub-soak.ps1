[CmdletBinding()]
param(
    [string]$Scenario = '',
    [string]$BaseUrl = '',
    [string]$WsUrl = '',
    [string]$WsMessage = '',
    [string]$WsMessageFile = '',
    [int]$Concurrency = 16,
    [int]$WsConcurrency = 4,
    [string]$Duration = '2h',
    [string]$Warmup = '30s',
    [int]$SampleIntervalSec = 60,
    [string]$OutDir = 'soak-results',
    [double]$MaxErrorRate = 0.01,
    [double]$MaxP99Ms = 0,
    [double]$MinRps = 0,
    [int]$HubProcessId = 0,
    [int]$HubCenterProcessId = 0,
    [string]$HubDbPath = '',
    [string]$HubCenterDbPath = '',
    [switch]$WsExpectResponse,
    [switch]$SkipLoadgen,
    [switch]$SkipWsload
)

$ErrorActionPreference = 'Stop'
$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
function Resolve-RepoPath([string]$PathValue) {
    if ([string]::IsNullOrWhiteSpace($PathValue)) { return '' }
    if ([System.IO.Path]::IsPathRooted($PathValue)) { return $PathValue }
    return (Join-Path $repoRoot $PathValue)
}
function Get-ProcessSample([int]$ProcId) {
    if ($ProcId -le 0) { return $null }
    $p = Get-Process -Id $ProcId -ErrorAction SilentlyContinue
    if ($null -eq $p) { return $null }
    try {
        return [ordered]@{
            rss_bytes = [int64]$p.WorkingSet64
            private_bytes = [int64]$p.PrivateMemorySize64
            threads = $p.Threads.Count
        }
    } catch { return $null }
}
function Get-SqliteSizes([string]$DbPath) {
    if ([string]::IsNullOrWhiteSpace($DbPath)) { return $null }
    $db = Get-Item -LiteralPath $DbPath -ErrorAction SilentlyContinue
    $wal = Get-Item -LiteralPath ($DbPath + '-wal') -ErrorAction SilentlyContinue
    $result = [ordered]@{ db_bytes = 0; wal_bytes = 0 }
    if ($null -ne $db) { $result.db_bytes = [int64]$db.Length }
    if ($null -ne $wal) { $result.wal_bytes = [int64]$wal.Length }
    return $result
}
function Get-MetricSummary($Samples, [string]$Name) {
    $vals = @()
    foreach ($s in $Samples) {
        $prop = $s.PSObject.Properties[$Name]
        if ($null -ne $prop -and $null -ne $prop.Value) { $vals += [double]$prop.Value }
    }
    if ($vals.Count -eq 0) { return $null }
    return [ordered]@{
        first = $vals[0]
        last = $vals[-1]
        min = ($vals | Measure-Object -Minimum).Minimum
        max = ($vals | Measure-Object -Maximum).Maximum
    }
}
function Test-AnyJobRunning($JobTable) {
    foreach ($name in $JobTable.Keys) {
        if ($JobTable[$name].State -eq 'Running') { return $true }
    }
    return $false
}

if (-not $SkipLoadgen -and [string]::IsNullOrWhiteSpace($Scenario)) { throw '-Scenario is required unless -SkipLoadgen is set' }
if (-not $SkipWsload -and [string]::IsNullOrWhiteSpace($WsUrl)) { throw '-WsUrl is required unless -SkipWsload is set' }
if (-not $SkipWsload -and [string]::IsNullOrWhiteSpace($WsMessage) -and [string]::IsNullOrWhiteSpace($WsMessageFile)) { throw 'either -WsMessage or -WsMessageFile is required unless -SkipWsload is set' }
if ($SampleIntervalSec -lt 1) { throw '-SampleIntervalSec must be >= 1' }
if ($Concurrency -lt 1 -or $WsConcurrency -lt 1) { throw 'concurrency must be >= 1' }

$outPath = Resolve-RepoPath $OutDir
if (-not (Test-Path -LiteralPath $outPath)) { New-Item -ItemType Directory -Path $outPath -Force | Out-Null }
$scenarioPath = if ($SkipLoadgen) { '' } else { Resolve-RepoPath $Scenario }
$hubDbFull = Resolve-RepoPath $HubDbPath
$hcDbFull = Resolve-RepoPath $HubCenterDbPath
$exe = Join-Path $outPath 'hubperf-soak.exe'
Push-Location -LiteralPath $repoRoot
try {
    & go build -o $exe ./tools/hubperf
    if ($LASTEXITCODE -ne 0) { throw "go build tools/hubperf failed (exit $LASTEXITCODE)" }
} finally {
    Pop-Location
}

$inv = [System.Globalization.CultureInfo]::InvariantCulture
$jobs = [ordered]@{}
$loadReport = Join-Path $outPath 'loadgen-report.json'
$wsReport = Join-Path $outPath 'wsload-report.json'
$samplesPath = Join-Path $outPath 'soak-samples.jsonl'
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText($samplesPath, '', $utf8NoBom)

if (-not $SkipLoadgen) {
    $loadArgs = @(
        'loadgen', '-scenario', $scenarioPath,
        '-concurrency', "$Concurrency", '-duration', $Duration, '-warmup', $Warmup, '-timeout', '30s',
        '-max-error-rate', $MaxErrorRate.ToString($inv),
        '-max-p99-ms', $MaxP99Ms.ToString($inv),
        '-min-rps', $MinRps.ToString($inv),
        '-report', $loadReport
    )
    if (-not [string]::IsNullOrWhiteSpace($BaseUrl)) { $loadArgs += @('-base-url', $BaseUrl) }
    $argJson = ConvertTo-Json -InputObject $loadArgs -Compress
    $jobs['loadgen'] = Start-Job -ScriptBlock {
        param($exePath, $argsJson, $workDir)
        $ErrorActionPreference = 'Continue'
        Set-Location -LiteralPath $workDir
        $argList = @(ConvertFrom-Json -InputObject $argsJson)
        $out = & $exePath @argList 2>&1
        $code = $LASTEXITCODE
        foreach ($line in $out) { Write-Output ([string]$line) }
        Write-Output ("__HUBPERF_EXIT__=" + $code)
    } -ArgumentList $exe, $argJson, $repoRoot
}
if (-not $SkipWsload) {
    $wsArgs = @(
        'wsload', '-url', $WsUrl,
        '-concurrency', "$WsConcurrency", '-duration', $Duration, '-warmup', $Warmup, '-timeout', '10s',
        '-max-error-rate', $MaxErrorRate.ToString($inv),
        '-max-p99-ms', $MaxP99Ms.ToString($inv),
        '-min-rps', $MinRps.ToString($inv),
        '-report', $wsReport
    )
    if (-not [string]::IsNullOrWhiteSpace($WsMessage)) { $wsArgs += @('-message', $WsMessage) }
    if (-not [string]::IsNullOrWhiteSpace($WsMessageFile)) { $wsArgs += @('-message-file', (Resolve-RepoPath $WsMessageFile)) }
    if ($WsExpectResponse) { $wsArgs += '-expect-response' }
    $argJson = ConvertTo-Json -InputObject $wsArgs -Compress
    $jobs['wsload'] = Start-Job -ScriptBlock {
        param($exePath, $argsJson, $workDir)
        $ErrorActionPreference = 'Continue'
        Set-Location -LiteralPath $workDir
        $argList = @(ConvertFrom-Json -InputObject $argsJson)
        $out = & $exePath @argList 2>&1
        $code = $LASTEXITCODE
        foreach ($line in $out) { Write-Output ([string]$line) }
        Write-Output ("__HUBPERF_EXIT__=" + $code)
    } -ArgumentList $exe, $argJson, $repoRoot
}

$startedAt = Get-Date
while ($true) {
    $loadRunning = $jobs.Contains('loadgen') -and $jobs['loadgen'].State -eq 'Running'
    $wsRunning = $jobs.Contains('wsload') -and $jobs['wsload'].State -eq 'Running'
    $sample = [ordered]@{
        timestamp = (Get-Date).ToString('o')
        elapsed_sec = [math]::Round(((Get-Date) - $startedAt).TotalSeconds, 2)
        loadgen_running = [bool]$loadRunning
        wsload_running = [bool]$wsRunning
    }
    $hubProc = Get-ProcessSample $HubProcessId
    if ($null -ne $hubProc) {
        $sample.hub_rss_bytes = $hubProc.rss_bytes
        $sample.hub_private_bytes = $hubProc.private_bytes
        $sample.hub_threads = $hubProc.threads
    }
    $hcProc = Get-ProcessSample $HubCenterProcessId
    if ($null -ne $hcProc) {
        $sample.hubcenter_rss_bytes = $hcProc.rss_bytes
        $sample.hubcenter_private_bytes = $hcProc.private_bytes
        $sample.hubcenter_threads = $hcProc.threads
    }
    $hubDb = Get-SqliteSizes $hubDbFull
    if ($null -ne $hubDb) {
        $sample.hub_db_bytes = $hubDb.db_bytes
        $sample.hub_wal_bytes = $hubDb.wal_bytes
    }
    $hcDb = Get-SqliteSizes $hcDbFull
    if ($null -ne $hcDb) {
        $sample.hubcenter_db_bytes = $hcDb.db_bytes
        $sample.hubcenter_wal_bytes = $hcDb.wal_bytes
    }
    $line = ConvertTo-Json -InputObject $sample -Compress
    [System.IO.File]::AppendAllLines($samplesPath, [string[]]@($line), $utf8NoBom)
    if (-not $loadRunning -and -not $wsRunning) { break }
    for ($i = 0; $i -lt $SampleIntervalSec; $i++) {
        if (-not (Test-AnyJobRunning $jobs)) { break }
        Start-Sleep -Seconds 1
    }
}

$codes = [ordered]@{}
foreach ($name in $jobs.Keys) {
    $job = $jobs[$name]
    Wait-Job -Job $job -Timeout 60 | Out-Null
    if ($job.State -eq 'Running') { Stop-Job -Job $job -ErrorAction SilentlyContinue }
    $received = @(Receive-Job -Job $job -ErrorAction SilentlyContinue)
    $code = 0
    $logLines = @()
    foreach ($item in $received) {
        $text = [string]$item
        if ($text -match '^__HUBPERF_EXIT__=(\d+)$') { $code = [int]$Matches[1] } else { $logLines += $text }
    }
    $codes[$name] = $code
    [System.IO.File]::WriteAllLines((Join-Path $outPath ("$name.out.log")), [string[]]$logLines, $utf8NoBom)
}

$samples = @()
foreach ($l in [System.IO.File]::ReadAllLines($samplesPath, $utf8NoBom)) {
    if (-not [string]::IsNullOrWhiteSpace($l)) { $samples += (ConvertFrom-Json -InputObject $l) }
}
$metricNames = @('hub_rss_bytes', 'hubcenter_rss_bytes', 'hub_private_bytes', 'hubcenter_private_bytes', 'hub_threads', 'hubcenter_threads', 'hub_db_bytes', 'hub_wal_bytes', 'hubcenter_db_bytes', 'hubcenter_wal_bytes')
$metrics = [ordered]@{}
foreach ($metricName in $metricNames) {
    $metricSummary = Get-MetricSummary $samples $metricName
    if ($null -ne $metricSummary) { $metrics[$metricName] = $metricSummary }
}
$reports = [ordered]@{}
foreach ($entry in @(@('loadgen', $loadReport), @('wsload', $wsReport))) {
    $reportName = $entry[0]
    $reportPath = $entry[1]
    if (-not (Test-Path -LiteralPath $reportPath)) { continue }
    try {
        $reports[$reportName] = Get-Content -Raw -LiteralPath $reportPath -Encoding UTF8 | ConvertFrom-Json
    } catch {
        $reports[$reportName] = [pscustomobject]@{ error = "unreadable report: $($_.Exception.Message)" }
    }
}
$endedAt = Get-Date
$summary = [ordered]@{
    started_at = $startedAt.ToString('o')
    ended_at = $endedAt.ToString('o')
    duration_seconds = [math]::Round(($endedAt - $startedAt).TotalSeconds, 2)
    exit_codes = $codes
    sample_count = $samples.Count
    samples_file = $samplesPath
    metrics = $metrics
    reports = $reports
}
$summaryPath = Join-Path $outPath 'soak-summary.json'
[System.IO.File]::WriteAllText($summaryPath, (ConvertTo-Json -InputObject $summary -Depth 10) + [Environment]::NewLine, $utf8NoBom)

$md = New-Object System.Collections.Generic.List[string]
$md.Add('# Hub / HubCenter soak summary')
$md.Add('')
$md.Add("- Started at: $($summary.started_at)")
$md.Add("- Ended at: $($summary.ended_at)")
$md.Add("- Duration: $($summary.duration_seconds)s")
$md.Add("- Samples: $($summary.sample_count)")
$md.Add("- Samples file: $($summary.samples_file)")
$md.Add('')
$md.Add('## Exit codes')
$md.Add('')
foreach ($name in $codes.Keys) { $md.Add("- $($name): $($codes[$name])") }
$md.Add('')
$md.Add('## Metrics (first / last / min / max)')
$md.Add('')
if ($metrics.Count -eq 0) {
    $md.Add('_No process or SQLite paths supplied._')
} else {
    $md.Add('| Metric | First | Last | Min | Max |')
    $md.Add('|---|---:|---:|---:|---:|')
    foreach ($key in $metrics.Keys) {
        $m = $metrics[$key]
        $md.Add("| $key | $($m.first) | $($m.last) | $($m.min) | $($m.max) |")
    }
}
$md.Add('')
$md.Add('## Load reports')
$md.Add('')
if ($reports.Count -eq 0) {
    $md.Add('_No reports produced._')
} else {
    foreach ($name in $reports.Keys) {
        $r = $reports[$name]
        if ($null -ne $r.PSObject.Properties['error']) {
            $md.Add("- $($name): $($r.error)")
            continue
        }
        $md.Add("- $($name): total=$($r.total) errors=$($r.errors) passed=$($r.passed) p99_ms=$($r.latency.p99_ms) rps=$($r.rps)")
    }
}
$mdPath = Join-Path $outPath 'soak-summary.md'
[System.IO.File]::WriteAllLines($mdPath, [string[]]$md.ToArray(), $utf8NoBom)

Write-Host "Wrote $summaryPath and $mdPath"
$exitCode = 0
foreach ($code in $codes.Values) { if ($code -ne 0) { $exitCode = 1 } }
exit $exitCode
