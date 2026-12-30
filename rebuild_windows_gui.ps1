$ErrorActionPreference = 'Stop'
$root = 'D:\workprj\aicoder'
$gcc = Get-Command gcc -ErrorAction SilentlyContinue
if ($null -eq $gcc) {
  throw 'Windows GUI rebuild requires gcc (for CGO). Install a MinGW-w64 toolchain and add its bin directory to PATH.'
}
$goversioninfo = 'C:\Users\ma139\go\bin\goversioninfo.exe'
if (-not (Test-Path $goversioninfo)) {
  throw "Windows GUI rebuild requires goversioninfo at $goversioninfo. Install it with: go install github.com/josephspurrier/goversioninfo/cmd/goversioninfo@latest"
}
$cfg = Get-Content (Join-Path $root 'wails.json') -Raw | ConvertFrom-Json
$productVersion = [string]$cfg.info.productVersion
$buildNumber = (Get-Content (Join-Path $root 'build_number') -Raw).Trim()
if ([string]::IsNullOrWhiteSpace($productVersion) -or [string]::IsNullOrWhiteSpace($buildNumber)) {
  throw 'wails.json productVersion and build_number must both be set.'
}
$versionParts = $productVersion.Split('.')
# Keep the pipeline out of the -or operand: PowerShell binds the filter to the
# whole expression, which made every valid x.y.z version read as invalid.
$badVersionParts = @($versionParts[0..2] | Where-Object { $_ -notmatch '^\d+$' })
if ($versionParts.Count -lt 3 -or $badVersionParts.Count -gt 0) {
  throw "wails.json productVersion must start with major.minor.patch, got: $productVersion"
}
if ($buildNumber -notmatch '^\d+$') {
  throw "build_number must be numeric, got: $buildNumber"
}
# Keep the linked runtime version and Windows file metadata aligned with the
# installer/release convention (major.minor.patch.build).  Previously this
# script read build_number but silently discarded it, producing local binaries
# reported as 7.1.0 while the installed build was 7.1.0.11864.
$version = "$($versionParts[0]).$($versionParts[1]).$($versionParts[2]).$buildNumber"
$parts = $version.Split('.')

# The browser extension folder is embedded in the binary; refresh the committed
# copy from extensions/companion-paper so the installed app can always unpack it.
& (Join-Path $root 'scripts\sync-companion-extension-asset.ps1')
if (-not $?) {
  throw 'companion extension asset sync failed'
}

# Build the frontend BEFORE the go build: -tags production embeds
# guiapp\frontend\dist verbatim, so a stale dist ships stale UI (this bit the
# pinned-message banner — the exe embedded a dist built before the component
# existed). Mirrors build_win.bat Step 4: wipe dist first so no old asset is
# reused, install deps when missing, fail hard on any frontend error.
$frontendDir = Join-Path $root 'guiapp\frontend'
$npmCmd = 'C:\Program Files\nodejs\npm.cmd'
if (-not (Test-Path $npmCmd)) {
  $npmOnPath = Get-Command npm.cmd -ErrorAction SilentlyContinue
  if ($null -eq $npmOnPath) {
    throw 'frontend rebuild requires npm.cmd; install Node.js or add it to PATH.'
  }
  $npmCmd = $npmOnPath.Source
}
Push-Location $frontendDir
try {
  if (-not (Test-Path (Join-Path $frontendDir 'node_modules'))) {
    Write-Host '[frontend] node_modules missing — npm install...'
    & $npmCmd install --cache ./.npm_cache
    if ($LASTEXITCODE -ne 0) { throw 'npm install failed.' }
  }
  if (Test-Path (Join-Path $frontendDir 'dist')) {
    Remove-Item (Join-Path $frontendDir 'dist') -Recurse -Force
  }
  Write-Host '[frontend] npm run build...'
  & $npmCmd run build
  if ($LASTEXITCODE -ne 0) { throw 'frontend build failed.' }
} finally {
  Pop-Location
}

Remove-Item (Join-Path $root 'guiapp\resource_windows_amd64.syso') -ErrorAction SilentlyContinue
Remove-Item (Join-Path $root 'guiapp\resource_windows_arm64.syso') -ErrorAction SilentlyContinue
Remove-Item (Join-Path $root 'build\windows\wails.exe.manifest.tmp') -ErrorAction SilentlyContinue
Remove-Item (Join-Path $root 'build\windows\versioninfo.json.tmp') -ErrorAction SilentlyContinue

$manifest = Get-Content (Join-Path $root 'build\windows\wails.exe.manifest') -Raw
$manifest = $manifest.Replace('{{.Name}}', $cfg.name).Replace('{{.Info.ProductVersion}}', $version)
[System.IO.File]::WriteAllText((Join-Path $root 'build\windows\wails.exe.manifest.tmp'), $manifest, [System.Text.UTF8Encoding]::new($false))

$versionInfo = @{
  FixedFileInfo = @{
    FileVersion = @{ Major = [int]$parts[0]; Minor = [int]$parts[1]; Patch = [int]$parts[2]; Build = [int]$parts[3] }
    ProductVersion = @{ Major = [int]$parts[0]; Minor = [int]$parts[1]; Patch = [int]$parts[2]; Build = [int]$parts[3] }
  }
  StringFileInfo = @{
    Comments = $cfg.info.comments
    CompanyName = $cfg.info.companyName
    FileDescription = $cfg.info.productName
    FileVersion = $version
    InternalName = $cfg.info.productName
    LegalCopyright = $cfg.info.copyright
    OriginalFilename = 'MaClaw.exe'
    ProductName = $cfg.info.productName
    ProductVersion = $version
  }
  VarFileInfo = @{
    Translation = @{ LangID = '0409'; CharsetID = '04B0' }
  }
} | ConvertTo-Json -Depth 6
[System.IO.File]::WriteAllText((Join-Path $root 'build\windows\versioninfo.json.tmp'), $versionInfo, [System.Text.UTF8Encoding]::new($false))

& $goversioninfo -64 -icon (Join-Path $root 'build\windows\icon.ico') -manifest (Join-Path $root 'build\windows\wails.exe.manifest.tmp') -o (Join-Path $root 'guiapp\resource_windows_amd64.syso') (Join-Path $root 'build\windows\versioninfo.json.tmp')
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Push-Location $root
$env:GOOS = 'windows'
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '1'
$env:CC = 'gcc'
& go build -tags desktop,production -ldflags "-s -w -H windowsgui -X main.version=$version" -o (Join-Path $root 'dist\MaClaw_amd64.exe') ./cmd/maclaw-gui/
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }

& $goversioninfo -64 -arm -icon (Join-Path $root 'build\windows\icon.ico') -manifest (Join-Path $root 'build\windows\wails.exe.manifest.tmp') -o (Join-Path $root 'guiapp\resource_windows_arm64.syso') (Join-Path $root 'build\windows\versioninfo.json.tmp')
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }

$env:GOARCH = 'arm64'
$env:CGO_ENABLED = '0'
Remove-Item Env:CC -ErrorAction SilentlyContinue
& go build -tags desktop,production -ldflags "-s -w -H windowsgui -X main.version=$version" -o (Join-Path $root 'dist\MaClaw_arm64.exe') ./cmd/maclaw-gui/
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }

Copy-Item (Join-Path $root 'dist\MaClaw_amd64.exe') (Join-Path $root 'dist\MaClaw.exe') -Force

# Keep the legacy launch locations in sync as well.  Several local shortcuts
# still point at guiapp\gui.exe (or the older frontend copy); leaving those
# binaries stale makes a fresh build appear to have no UI changes.
foreach ($legacyGuiPath in @('guiapp\gui.exe', 'guiapp\frontend\gui.exe', 'build\bin\MaClaw.exe')) {
  $legacyGui = Join-Path $root $legacyGuiPath
  if (Test-Path (Split-Path -Parent $legacyGui)) {
    Copy-Item (Join-Path $root 'dist\MaClaw.exe') $legacyGui -Force
  }
}
if (Test-Path (Join-Path $root 'build\bin')) {
  Copy-Item (Join-Path $root 'dist\MaClaw_arm64.exe') (Join-Path $root 'build\bin\MaClaw_arm64.exe') -Force
}

# plugintest ships beside MaClaw. It is a plain Go binary, not the CGO GUI.
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
Remove-Item Env:CC -ErrorAction SilentlyContinue
& go build -ldflags "-s -w" -o (Join-Path $root 'dist\plugintest.exe') ./corelib/plugin/sandbox/cmd/plugintest/
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }
foreach ($legacyDir in @('guiapp', 'guiapp\frontend', 'build\bin')) {
  $dir = Join-Path $root $legacyDir
  if (Test-Path $dir) {
    Copy-Item (Join-Path $root 'dist\plugintest.exe') (Join-Path $dir 'plugintest.exe') -Force
  }
}

# ACP bridge ships next to MaClaw for VS Code integration (production closed loop).
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
Remove-Item Env:CC -ErrorAction SilentlyContinue
& go build -ldflags "-s -w -X main.version=$version" -o (Join-Path $root 'dist\maclaw-acp-bridge_amd64.exe') ./cmd/maclaw-acp-bridge/
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }
Copy-Item (Join-Path $root 'dist\maclaw-acp-bridge_amd64.exe') (Join-Path $root 'dist\maclaw-acp-bridge.exe') -Force
# bridge.exe already sits beside MaClaw.exe in dist\ — nothing further to copy.

# Gemini for Windows desktop ACP/MCP bridge ships beside MaClaw too (brand-neutral name).
$env:GOARCH = 'amd64'
$env:CGO_ENABLED = '0'
Remove-Item Env:CC -ErrorAction SilentlyContinue
& go build -ldflags "-s -w -X main.version=$version" -o (Join-Path $root 'dist\gemini-desktop-acp_amd64.exe') ./cmd/gemini-desktop-acp/
if ($LASTEXITCODE -ne 0) { Pop-Location; exit $LASTEXITCODE }
Copy-Item (Join-Path $root 'dist\gemini-desktop-acp_amd64.exe') (Join-Path $root 'dist\gemini-desktop-acp.exe') -Force

Pop-Location
Write-Output 'REBUILT_OK'
