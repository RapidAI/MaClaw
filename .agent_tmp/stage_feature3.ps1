$ErrorActionPreference = 'Stop'
Set-Location 'D:\workprj\aicoder'

function Parse-Hunk($hunk) {
  $head = $hunk[0]
  if ($head -notmatch '^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@') { throw "bad hunk header: $head" }
  $oldStart = [int]$matches[1]
  $oldCount = if ($matches[2]) { [int]$matches[2] } else { 1 }
  $newStart = [int]$matches[3]
  $newCount = if ($matches[4]) { [int]$matches[4] } else { 1 }
  return @{ OldStart = $oldStart; OldCount = $oldCount; NewStart = $newStart; NewCount = $newCount; Tail = $hunk[0].Substring($hunk[0].IndexOf('@@', 3)) }
}

function Stage-Hunks($path, [scriptblock]$keep) {
  $raw = git diff -U0 -- $path
  if ($LASTEXITCODE -ne 0 -or -not $raw) { throw "no diff for $path" }
  $header = @()
  $hunks = @()
  $current = $null
  foreach ($line in $raw) {
    if ($line -match '^@@') {
      if ($null -ne $current) { $hunks += ,$current }
      $current = @($line)
      continue
    }
    if ($null -eq $current) { $header += $line } else { $current += $line }
  }
  if ($null -ne $current) { $hunks += ,$current }

  $parsed = @()
  foreach ($h in $hunks) {
    $info = Parse-Hunk $h
    $info.Lines = $h[1..($h.Count - 1)]
    $info.Keep = [bool](& $keep ($h -join "`n"))
    $parsed += $info
  }
  $dropped = 0
  $out = @()
  foreach ($info in $parsed) {
    if (-not $info.Keep) {
      $dropped += ($info.NewCount - $info.OldCount)
      continue
    }
    $newStart = $info.NewStart - $dropped
    $headerText = '@@ -{0},{1} +{2},{3} @@{4}' -f $info.OldStart, $info.OldCount, $newStart, $info.NewCount, ($info.Tail -replace '^@@','')
    $out += $headerText
    $out += $info.Lines
  }
  if ($out.Count -eq 0) { Write-Host ("SKIP " + $path); return }
  $tmp = Join-Path $env:TEMP ('stage_' + [System.IO.Path]::GetRandomFileName() + '.patch')
  [System.IO.File]::WriteAllText($tmp, (($header + $out) -join "`n") + "`n", (New-Object System.Text.UTF8Encoding($false)))
  git apply --cached --unidiff-zero --whitespace=nowarn $tmp
  if ($LASTEXITCODE -ne 0) { throw ("apply failed for " + $path) }
  Write-Host ("STAGED " + $path + "  kept=" + ($parsed | Where-Object { $_.Keep }).Count + "/" + $parsed.Count)
}

Stage-Hunks 'hub/internal/httpapi/router.go' { param($h) -not ($h -match 'Mobile') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.tsx' { param($h) -not ($h -match '(?i)unread|is-busy|__sr|rowPhase') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.test.tsx' { param($h) -not ($h -match '(?i)avatar|__chip|__fact') }
Stage-Hunks 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css' { param($h) $h -match 'bot-net' }
Stage-Hunks 'AGENTS.md' { param($h) $h -match 'per-bot' }

Write-Host '--- staged stat ---'
git diff --cached --stat
