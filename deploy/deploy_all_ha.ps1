param(
    [ValidateSet('full', 'hubcenter-only', 'hub-only')]
    [string]$Scope = 'full',

    [ValidateSet('rapidai', 'tigerclaw')]
    [string]$Brand = 'rapidai',

    [string]$SkipTargets = '',

    [switch]$CleanHubCenterDB,

    [switch]$NoCheck,

    # Full-scope runs also deploy MaClawSrv + desktopd on the hosts that run
    # them (hc-1/hc-2 today; hc-3 has neither installed). Both switches skip
    # one component for this run, e.g. --skip-desktopd when only the Go
    # binaries changed and the Docker image build is not wanted.
    [switch]$SkipMaclawSrv,

    [switch]$SkipDesktoPD
)

$ErrorActionPreference = 'Stop'

# Lightweight per-stage timing so the deploy log shows where the wall-clock time
# actually goes. Output only -- it never affects deployment behaviour.
$script:DeployStageWatch = [System.Diagnostics.Stopwatch]::StartNew()
$script:DeployTotalWatch = [System.Diagnostics.Stopwatch]::StartNew()

function Write-DeployStage {
    param([string]$Message)

    $seconds = 0.0
    if ($null -ne $script:DeployStageWatch) {
        $seconds = $script:DeployStageWatch.Elapsed.TotalSeconds
    }
    $script:DeployStageWatch = [System.Diagnostics.Stopwatch]::StartNew()
    Write-Host ("    [timing] previous stage took {0:N1}s" -f $seconds) -ForegroundColor DarkGray
    Write-Host $Message -ForegroundColor Cyan
}

function ConvertFrom-Psd1Ast {
    param([System.Management.Automation.Language.Ast]$Ast)
    if ($null -eq $Ast) { return $null }
    if ($Ast -is [System.Management.Automation.Language.ScriptBlockAst]) {
        return ConvertFrom-Psd1Ast $Ast.EndBlock
    }
    if ($Ast -is [System.Management.Automation.Language.NamedBlockAst]) {
        $statements = @($Ast.Statements)
        if ($statements.Count -eq 0) { return $null }
        if ($statements.Count -ne 1) { throw "Inventory data file must contain a single hashtable" }
        return ConvertFrom-Psd1Ast $statements[0]
    }
    if ($Ast -is [System.Management.Automation.Language.PipelineAst]) {
        return ConvertFrom-Psd1Ast ($Ast.PipelineElements | Select-Object -Last 1)
    }
    if ($Ast -is [System.Management.Automation.Language.CommandExpressionAst]) {
        return ConvertFrom-Psd1Ast $Ast.Expression
    }
    if ($Ast -is [System.Management.Automation.Language.HashtableAst]) {
        $result = [ordered]@{}
        foreach ($pair in $Ast.KeyValuePairs) {
            $key = $pair.Item1.Extent.Text.Trim('"', "'")
            $result[$key] = ConvertFrom-Psd1Ast $pair.Item2
        }
        return $result
    }
    if ($Ast -is [System.Management.Automation.Language.ArrayExpressionAst]) {
        $sub = $Ast.SubExpression
        if ($sub -is [System.Management.Automation.Language.StatementBlockAst] -and $sub.Statements.Count -eq 0) {
            return @()
        }
        if ($sub -is [System.Management.Automation.Language.StatementBlockAst] -and $sub.Statements.Count -gt 0) {
            return ConvertFrom-Psd1Ast $sub.Statements[0]
        }
        return @()
    }
    if ($Ast -is [System.Management.Automation.Language.ArrayLiteralAst]) {
        return @($Ast.Elements | ForEach-Object { ConvertFrom-Psd1Ast $_ })
    }
    if ($Ast -is [System.Management.Automation.Language.VariableExpressionAst]) {
        switch ($Ast.VariablePath.UserPath) {
            'true'  { return $true }
            'false' { return $false }
            'null'  { return $null }
            default { throw "Unsupported variable '$($Ast.VariablePath.UserPath)' in inventory data file" }
        }
    }
    if ($Ast -is [System.Management.Automation.Language.ConstantExpressionAst]) {
        return $Ast.SafeGetValue()
    }
    throw "Unsupported expression in inventory data file at line $($Ast.Extent.StartLineNumber): '$($Ast.Extent.Text)'"
}

function Import-InventoryDataFile {
    param([string]$Path)

    $importDataFile = Get-Command Import-PowerShellDataFile -ErrorAction SilentlyContinue
    if ($null -ne $importDataFile) {
        return Import-PowerShellDataFile -LiteralPath $Path
    }

    # Windows PowerShell 5.1 lacks Import-PowerShellDataFile; deployment
    # inventories are local generated PSD1 hashtables. Parse the file and
    # convert only literal hashtable/array/scalar nodes — never Invoke-Expression,
    # so a tampered inventory file cannot execute arbitrary code.
    $resolvedPath = (Resolve-Path -LiteralPath $Path -ErrorAction Stop).Path
    $tokens = $null
    $parseErrors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseFile($resolvedPath, [ref]$tokens, [ref]$parseErrors)
    if ($parseErrors -and $parseErrors.Count -gt 0) {
        throw "Failed to parse inventory data file '$Path': $($parseErrors[0].Message)"
    }
    $value = ConvertFrom-Psd1Ast $ast
    if ($null -eq $value) {
        throw "Inventory data file '$Path' is empty"
    }
    return $value
}

function Get-EnvOrDefault {
    param(
        [string]$Name,
        [string]$DefaultValue = ''
    )

    $value = [Environment]::GetEnvironmentVariable($Name)
    if ([string]::IsNullOrWhiteSpace($value)) {
        return $DefaultValue
    }
    return $value
}

function Get-TargetSetting {
    param(
        [string]$BaseName,
        [string]$NodeName,
        [string]$DefaultValue = ''
    )

    $suffix = ($NodeName -replace '[^A-Za-z0-9]', '_').ToUpperInvariant()
    $scoped = Get-EnvOrDefault ("{0}_{1}" -f $BaseName, $suffix) ''
    if (-not [string]::IsNullOrWhiteSpace($scoped)) {
        return $scoped
    }
    return Get-EnvOrDefault $BaseName $DefaultValue
}

function Require-Tool {
    param([string]$Name)

    $cmd = Get-Command $Name -ErrorAction SilentlyContinue
    if ($null -ne $cmd) {
        return $cmd.Source
    }

    # PuTTY's installer does not always add its directory to PATH.  The
    # deployment entry point should still work with the standard installation.
    $knownToolPaths = @()
    if ($Name -in @('plink.exe', 'pscp.exe')) {
        $knownToolPaths = @(
            (Join-Path $env:ProgramFiles ("PuTTY\\{0}" -f $Name)),
            (Join-Path ${env:ProgramFiles(x86)} ("PuTTY\\{0}" -f $Name))
        )
    }
    foreach ($path in $knownToolPaths) {
        if (-not [string]::IsNullOrWhiteSpace($path) -and (Test-Path -LiteralPath $path -PathType Leaf)) {
            return $path
        }
    }
    throw "Required tool not found: $Name"
}

function Escape-Psd1String {
    param([string]$Value)
    return ($Value -replace "'", "''")
}

function Quote-ShellEnvValue {
    param([string]$Value)

    if ($null -eq $Value) {
        return "''"
    }
    return "'" + ($Value -replace "'", "'\''") + "'"
}

function Get-ExistingClusterSecret {
    param([string]$Path)

    if (-not (Test-Path -LiteralPath $Path)) {
        return ''
    }

    try {
        $data = Import-InventoryDataFile -Path $Path
        $secret = [string]$data.ClusterSecret
        if ([string]::IsNullOrWhiteSpace($secret)) {
            return ''
        }
        return $secret.Trim()
    }
    catch {
        Write-Warning ("Failed to read existing cluster secret from {0}: {1}" -f $Path, $_.Exception.Message)
        return ''
    }
}
function New-ClusterSecret {
    $bytes = New-Object byte[] 48
    $rng = New-Object System.Security.Cryptography.RNGCryptoServiceProvider
    try {
        $rng.GetBytes($bytes)
    } finally {
        $rng.Dispose()
    }
    return [Convert]::ToBase64String($bytes).TrimEnd('=')
}

function Prompt-PasswordIfNeeded {
    param(
        [string]$PromptScript,
        [string]$PowerShellExe,
        [string]$HostLabel,
        [string]$PasswordFile
    )

    $existing = [Environment]::GetEnvironmentVariable('REMOTE_PASS')
    if (-not [string]::IsNullOrWhiteSpace($existing)) {
        return $existing
    }

    if (-not (Test-Path $PromptScript)) {
        throw "Missing password prompt helper: $PromptScript"
    }

    Write-Host "Please enter SSH password for $HostLabel." -ForegroundColor Yellow
    if (Test-Path $PasswordFile) {
        Remove-Item -LiteralPath $PasswordFile -Force -ErrorAction SilentlyContinue
    }

    & $PowerShellExe -NoProfile -ExecutionPolicy Bypass -File $PromptScript -Prompt 'Password' -OutputPath $PasswordFile
    if (-not (Test-Path $PasswordFile)) {
        throw 'Password input was cancelled.'
    }

    $password = (Get-Content -LiteralPath $PasswordFile -Raw).Trim()
    Remove-Item -LiteralPath $PasswordFile -Force -ErrorAction SilentlyContinue
    if ([string]::IsNullOrWhiteSpace($password)) {
        throw 'Password input was empty.'
    }
    return $password
}

function New-CleanDirectory {
    param([string]$Path)

    if (Test-Path $Path) {
        Remove-Item -LiteralPath $Path -Recurse -Force
    }
    New-Item -ItemType Directory -Path $Path -Force | Out-Null
}

function Assert-DeployFileExists {
    param(
        [string]$Path,
        [string]$Label
    )

    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw ("Missing deploy payload: {0} ({1})" -f $Label, $Path)
    }
}

function Assert-DeployDirectoryHasFiles {
    param(
        [string]$Path,
        [string]$Label
    )

    if ([string]::IsNullOrWhiteSpace($Path) -or -not (Test-Path -LiteralPath $Path -PathType Container)) {
        throw ("Missing deploy directory: {0} ({1})" -f $Label, $Path)
    }
    $file = Get-ChildItem -LiteralPath $Path -File -Recurse -Force | Select-Object -First 1
    if ($null -eq $file) {
        throw ("Deploy directory is empty: {0} ({1})" -f $Label, $Path)
    }
}

function Test-StageExcludedPath {
    param(
        [string]$RelativePath,
        [string[]]$ExcludePaths
    )

    if ([string]::IsNullOrWhiteSpace($RelativePath)) {
        return $false
    }

    $normalized = ($RelativePath -replace '/', '\').Trim('\')
    foreach ($exclude in $ExcludePaths) {
        if ([string]::IsNullOrWhiteSpace($exclude)) {
            continue
        }
        $excludeNormalized = ($exclude -replace '/', '\').Trim('\')
        if ($normalized.Equals($excludeNormalized, [StringComparison]::OrdinalIgnoreCase) -or
            $normalized.StartsWith($excludeNormalized + '\', [StringComparison]::OrdinalIgnoreCase)) {
            return $true
        }
    }
    return $false
}

function Copy-StageDirectory {
    param(
        [string]$SourceRoot,
        [string]$DestinationRoot,
        [string[]]$ExcludePaths = @(),
        [string[]]$ExcludeFilePatterns = @()
    )

    if (-not (Test-Path -LiteralPath $SourceRoot)) {
        return
    }

    New-Item -ItemType Directory -Path $DestinationRoot -Force | Out-Null
    $sourceFullPath = (Resolve-Path -LiteralPath $SourceRoot).Path.TrimEnd('\')

    function Copy-StageDirectoryChildren {
        param([string]$CurrentSource)

        Get-ChildItem -LiteralPath $CurrentSource -Force | ForEach-Object {
            $relative = $_.FullName.Substring($sourceFullPath.Length).TrimStart('\')
            if (Test-StageExcludedPath -RelativePath $relative -ExcludePaths $ExcludePaths) {
                return
            }

            $destination = Join-Path $DestinationRoot $relative
            if ($_.PSIsContainer) {
                New-Item -ItemType Directory -Path $destination -Force | Out-Null
                Copy-StageDirectoryChildren -CurrentSource $_.FullName
                return
            }

            foreach ($pattern in $ExcludeFilePatterns) {
                if ($_.Name -like $pattern) {
                    return
                }
            }

            $destinationParent = Split-Path -Parent $destination
            if (-not [string]::IsNullOrWhiteSpace($destinationParent)) {
                New-Item -ItemType Directory -Path $destinationParent -Force | Out-Null
            }
            Copy-Item -LiteralPath $_.FullName -Destination $destination -Force
        }
    }

    Copy-StageDirectoryChildren -CurrentSource $SourceRoot
}

function Stage-SourceTree {
    param(
        [string]$SourceRoot,
        [string]$StageRoot
    )

    $includeRapidSpeech = (Get-EnvOrDefault 'DEPLOY_INCLUDE_RAPIDSPEECH' '0') -eq '1'

    $copyDirs = @(
        [pscustomobject]@{
            Path = 'corelib'
            ExcludePaths = @('tts', 'yolo\weights', '.gocache', '.gomodcache', 'bin', 'package', 'data')
        },
        [pscustomobject]@{
            Path = 'hub'
            ExcludePaths = @('bin', 'package', 'data', '.gocache', '.gomodcache')
        },
        [pscustomobject]@{
            Path = 'hubcenter'
            ExcludePaths = @('bin', 'package', 'data', '.gocache', '.gomodcache')
        },
        [pscustomobject]@{
            Path = 'datasrv'
            ExcludePaths = @(
                '.gocache',
                '.gomodcache',
                '.tmp-go-cache-datasrv-bool-cmd',
                '.tmp-go-cache-datasrv-cmd-syncstate',
                '.tmp-go-tmp-datasrv-bool-cmd',
                '.tmp-go-tmp-datasrv-cmd-syncstate',
                'structureddata\.tmp-go-cache-datasrv-bool-review',
                'structureddata\.tmp-go-cache-datasrv-export-review',
                'structureddata\.tmp-go-cache-datasrv-review-syncstate',
                'structureddata\.tmp-go-tmp-datasrv-bool-review',
                'structureddata\.tmp-go-tmp-datasrv-export-review',
                'structureddata\.tmp-go-tmp-datasrv-review-syncstate',
                'bin',
                'package',
                'data'
            )
        },
        [pscustomobject]@{
            Path = 'guiapp\internal\systray'
            ExcludePaths = @()
        }
    )

    if ($includeRapidSpeech) {
        $copyDirs += [pscustomobject]@{
            Path = 'RapidSpeech.cpp'
            ExcludePaths = @('build', 'models', '.git', 'ggml\.git', 'test', 'server', 'examples', 'assets')
        }
    }
    $copyFiles = @('go.mod', 'go.sum')

    foreach ($file in $copyFiles) {
        $src = Join-Path $SourceRoot $file
        if (Test-Path $src) {
            Copy-Item -LiteralPath $src -Destination $StageRoot -Force
        }
    }

    foreach ($dir in $copyDirs) {
        $src = Join-Path $SourceRoot $dir.Path
        if (Test-Path $src) {
            $dst = Join-Path $StageRoot $dir.Path
            $dstParent = Split-Path -Parent $dst
            if (-not [string]::IsNullOrWhiteSpace($dstParent)) {
                New-Item -ItemType Directory -Path $dstParent -Force | Out-Null
            }
            Copy-StageDirectory -SourceRoot $src -DestinationRoot $dst -ExcludePaths $dir.ExcludePaths -ExcludeFilePatterns @('*.exe', '*.exe~')
        }
    }

    if (-not $includeRapidSpeech) {
        Write-Host '  - RapidSpeech source skipped for fast deploy (set DEPLOY_INCLUDE_RAPIDSPEECH=1 to include it).'
    }
}

function Stage-DeployAssets {
    param(
        [string]$SourceRoot,
        [string]$StageRoot
    )

    $assetDirs = @(
        [pscustomobject]@{ Path = 'hubcenter'; ExcludePaths = @('bin', 'package', 'data', '.gocache', '.gomodcache', 'cmd', 'internal') },
        [pscustomobject]@{ Path = 'hub'; ExcludePaths = @('bin', 'package', 'data', '.gocache', '.gomodcache', 'cmd', 'internal') }
    )

    foreach ($dir in $assetDirs) {
        $src = Join-Path $SourceRoot $dir.Path
        if (Test-Path $src) {
            $dst = Join-Path $StageRoot $dir.Path
            $dstParent = Split-Path -Parent $dst
            if (-not [string]::IsNullOrWhiteSpace($dstParent)) {
                New-Item -ItemType Directory -Path $dstParent -Force | Out-Null
            }
            Copy-StageDirectory -SourceRoot $src -DestinationRoot $dst -ExcludePaths $dir.ExcludePaths -ExcludeFilePatterns @('*.exe', '*.exe~')
        }
    }

    Assert-DeployDirectoryHasFiles -Path (Join-Path $StageRoot 'hubcenter\web\admin') -Label 'hubcenter admin web assets'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hubcenter\web\home\index.html') -Label 'hubcenter home landing page'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hubcenter\web\admin\assets\js\admin-core.js') -Label 'hubcenter admin core script'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hubcenter\web\admin\assets\js\petstore-admin.js') -Label 'hubcenter pet store admin script'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hubcenter\web\admin\assets\css\admin-shell.css') -Label 'hubcenter admin shell stylesheet'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hubcenter\web\admin\assets\js\problem-reports-tab.js') -Label 'hubcenter problem reports admin script'
    $hubCenterAdminIndex = Get-Content -LiteralPath (Join-Path $StageRoot 'hubcenter\web\admin\index.html') -Raw
    if ($hubCenterAdminIndex -notmatch '/admin/assets/js/problem-reports-tab\.js') {
        throw 'HubCenter admin page does not reference the problem reports script.'
    }
    if ($hubCenterAdminIndex -notmatch '/admin/assets/js/petstore-admin\.js\?v=[^"'']+' -or $hubCenterAdminIndex -notmatch '/admin/assets/css/admin-shell\.css\?v=[^"'']+') {
        throw 'HubCenter admin page does not reference versioned Pet Store preview assets.'
    }
    $hubCenterPetStoreScript = Get-Content -LiteralPath (Join-Path $StageRoot 'hubcenter\web\admin\assets\js\petstore-admin.js') -Raw
    $hubCenterAdminShellCSS = Get-Content -LiteralPath (Join-Path $StageRoot 'hubcenter\web\admin\assets\css\admin-shell.css') -Raw
    if ($hubCenterPetStoreScript -notmatch 'setPetStorePreviewVisibility' -or $hubCenterPetStoreScript -notmatch "target\.style\.display = visible \? '' : 'none'" -or $hubCenterAdminShellCSS -notmatch '\.pet-admin-preview\[hidden\]\{display:none\}') {
        throw 'HubCenter Pet Store preview toggle fix is missing from staged assets.'
    }
    $hubCenterProblemReportsScript = Get-Content -LiteralPath (Join-Path $StageRoot 'hubcenter\web\admin\assets\js\problem-reports-tab.js') -Raw
    if ($hubCenterProblemReportsScript -notmatch 'URL\.createObjectURL' -or $hubCenterProblemReportsScript -notmatch "Authorization: 'Bearer '") {
        throw 'HubCenter problem reports script is missing authenticated local attachment download support.'
    }
    Assert-DeployDirectoryHasFiles -Path (Join-Path $StageRoot 'hub\web\admin') -Label 'hub admin web assets'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hub\web\admin\cloud-workspace-tab.js') -Label 'hub cloud workspace admin script'
    $hubAdminIndex = Get-Content -LiteralPath (Join-Path $StageRoot 'hub\web\admin\index.html') -Raw
    if ($hubAdminIndex -notmatch 'id="tenantCloudWorkspaceSettingsCard"' -or $hubAdminIndex -notmatch 'cloud-workspace-tab\.js') {
        throw 'Hub admin page does not include the cloud workspace settings card.'
    }
    $hubCloudWorkspaceScript = Get-Content -LiteralPath (Join-Path $StageRoot 'hub\web\admin\cloud-workspace-tab.js') -Raw
    if ($hubCloudWorkspaceScript -notmatch 'loadTenantCloudWorkspaceSettings' -or $hubCloudWorkspaceScript -notmatch '/api/admin/cloud-workspaces/settings') {
        throw 'Hub cloud workspace admin script is missing settings load/save.'
    }
    Assert-DeployDirectoryHasFiles -Path (Join-Path $StageRoot 'hub\web\card_store') -Label 'hub card store web assets'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hub\web\card_store\index.html') -Label 'hub card store index'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hub\web\card_store\professional.css') -Label 'hub card store stylesheet'
    Assert-DeployDirectoryHasFiles -Path (Join-Path $StageRoot 'hub\web\home') -Label 'hub home web assets'
    Assert-DeployFileExists -Path (Join-Path $StageRoot 'hub\web\home\index.html') -Label 'hub home landing page'
    # The guide is a Hub-only public page. Read UTF-8 explicitly so Windows
    # PowerShell does not fall back to its ANSI code page for Chinese markers.
    $hubPetPackHelpPath = Join-Path $StageRoot 'hub\web\pet-pack-help\index.html'
    Assert-DeployFileExists -Path $hubPetPackHelpPath -Label 'hub pet pack 2.0 guide'
    # HubCenter's static tree may not include this public guide in older
    # worktrees. Stage the verified Hub copy so both public hosts stay aligned.
    $hubCenterPetPackHelpPath = Join-Path $StageRoot 'hubcenter\web\pet-pack-help\index.html'
    $hubCenterPetPackHelpParent = Split-Path -Parent $hubCenterPetPackHelpPath
    New-Item -ItemType Directory -Path $hubCenterPetPackHelpParent -Force | Out-Null
    Copy-Item -LiteralPath $hubPetPackHelpPath -Destination $hubCenterPetPackHelpPath -Force
    $hubPetPackHelp = Get-Content -LiteralPath $hubPetPackHelpPath -Raw -Encoding UTF8
    # The public guide now documents the Pet 3.0 performance-pack contract.
    # Keep the staging guard aligned with the page rather than pinning it to
    # superseded 2.0 copy.
    # Keep these markers ASCII. Windows PowerShell 5.1 parses this script as the
    # system ANSI code page unless a UTF-8 BOM is present, so a Chinese literal
    # here would not match the UTF-8 guide even when the page is correct.
    foreach ($requiredMarker in @('MaClaw Pet Performance Pack Specification 3.0', 'native-skeleton', 'native-character', 'pet-performance-v3')) {
        if ($hubPetPackHelp -notmatch [regex]::Escape($requiredMarker)) {
            throw ("Hub pet pack guide is missing required 3.0 marker: {0}" -f $requiredMarker)
        }
    }

    # Keep a content manifest in the archive.  The remote script validates the
    # deployed web trees against it after copying them, so a partial/stale copy
    # can never be reported as a successful rollout.
    $manifestRoot = Join-Path $StageRoot 'deploy-manifest'
    New-Item -ItemType Directory -Path $manifestRoot -Force | Out-Null
    foreach ($webTree in @(
            [pscustomobject]@{ Name = 'hubcenter-web'; Root = (Join-Path $StageRoot 'hubcenter\web') },
            [pscustomobject]@{ Name = 'hub-web'; Root = (Join-Path $StageRoot 'hub\web') }
        )) {
        $manifestLines = @(
            Get-ChildItem -LiteralPath $webTree.Root -File -Recurse -Force |
                Sort-Object FullName |
                ForEach-Object {
                    $relative = $_.FullName.Substring($webTree.Root.Length).TrimStart('\\') -replace '\\', '/'
                    "{0}  {1}" -f (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant(), $relative
                }
        )
        if ($manifestLines.Count -eq 0) {
            throw ("Cannot create empty deploy manifest for {0}" -f $webTree.Name)
        }
        # Force LF: GNU sha256sum treats CRLF as part of each filename.
        [System.IO.File]::WriteAllText((Join-Path $manifestRoot ($webTree.Name + '.sha256')), ($manifestLines -join "`n") + "`n", [System.Text.Encoding]::ASCII)
    }
}

function Get-HubCenterProblemReportsScriptSrc {
    param([string]$AdminIndexPath)

    $html = Get-Content -LiteralPath $AdminIndexPath -Raw
    $match = [regex]::Match($html, '<script\s+src="(?<src>/admin/assets/js/problem-reports-tab\.js[^\"]*)"')
    if (-not $match.Success) {
        throw "HubCenter admin page does not provide a problem reports script URL: $AdminIndexPath"
    }
    return $match.Groups['src'].Value
}

function Get-HubCenterPetStoreAdminAssetSources {
    param([string]$AdminIndexPath)

    $html = Get-Content -LiteralPath $AdminIndexPath -Raw
    $cssMatch = [regex]::Match($html, '<link\s+rel="stylesheet"\s+href="(?<src>/admin/assets/css/admin-shell\.css[^\"]*)"')
    $scriptMatch = [regex]::Match($html, '<script\s+src="(?<src>/admin/assets/js/petstore-admin\.js[^\"]*)"')
    if (-not $cssMatch.Success -or -not $scriptMatch.Success) {
        throw "HubCenter admin page does not provide the Pet Store preview assets: $AdminIndexPath"
    }
    return [pscustomobject]@{ CSS = $cssMatch.Groups['src'].Value; Script = $scriptMatch.Groups['src'].Value }
}

function Build-LocalBinaries {
    param(
        [string]$SourceRoot,
        [string]$OutputRoot,
        [string]$HubBinaryName,
        [string]$HubCenterBinaryName,
        [string]$MeetingASRWorkerBinaryName,
        [string]$BrandBuildTag,
        [bool]$BuildHub,
        [bool]$BuildHubCenter,
        [bool]$BuildMaclawSrv = $false,
        [bool]$BuildDesktoPD = $false
    )

    $goExe = Require-Tool 'go.exe'
    $goos = Get-EnvOrDefault 'DEPLOY_GOOS' 'linux'
    $goarch = Get-EnvOrDefault 'DEPLOY_GOARCH' 'amd64'
    $cgo = Get-EnvOrDefault 'CGO_ENABLED' '0'
    $goproxyValue = Get-EnvOrDefault 'GOPROXY' 'https://goproxy.cn,direct'
    $goBuildParallelism = Get-EnvOrDefault 'DEPLOY_GO_BUILD_P' '1'
    $tags = $BrandBuildTag.Trim()
    $binDir = Join-Path $OutputRoot 'bin'
    $binDirForGo = (New-Item -ItemType Directory -Path $binDir -Force).FullName
    $goCacheRoot = Split-Path -Parent $OutputRoot
    # DEPLOY_GO_GOCACHE: optional persistent shared cache override (skips per-run cold compile).
    # Unset = legacy behavior (per-run .gocache under buildRoot, fully cold every run).
    if (-not [string]::IsNullOrWhiteSpace($env:DEPLOY_GO_GOCACHE)) {
        $goCacheDir = (New-Item -ItemType Directory -Path $env:DEPLOY_GO_GOCACHE -Force).FullName
    } else {
        $goCacheDir = (New-Item -ItemType Directory -Path (Join-Path $goCacheRoot '.gocache') -Force).FullName
    }

    function Quote-CmdArg {
        param([string]$Value)
        return '"' + ($Value -replace '"', '\"') + '"'
    }

    function Invoke-GoBuildCmd {
        param(
            [string]$OutputPath,
            [string]$PackagePath,
            [string]$Label,
            [string]$LdFlags = ''
        )

        $buildArgs = @('build', '-p', $goBuildParallelism)
        if (-not [string]::IsNullOrWhiteSpace($tags)) {
            $buildArgs += @('-tags', (Quote-CmdArg $tags))
        }
        if (-not [string]::IsNullOrWhiteSpace($LdFlags)) {
            $buildArgs += @('-ldflags', (Quote-CmdArg $LdFlags))
        }
        $buildArgs += @('-o', (Quote-CmdArg $OutputPath), $PackagePath)
        $commandParts = @(
            ('set "GOOS={0}"' -f $goos),
            ('set "GOARCH={0}"' -f $goarch),
            ('set "CGO_ENABLED={0}"' -f $cgo),
            ('set "GOPROXY={0}"' -f $goproxyValue),
            ('set "GOCACHE={0}"' -f $goCacheDir),
            ('cd /d {0}' -f (Quote-CmdArg $SourceRoot)),
            ((Quote-CmdArg $goExe) + ' ' + ($buildArgs -join ' '))
        )
        $cmdText = $commandParts -join ' && '
        $maxAttempts = [int](Get-EnvOrDefault 'DEPLOY_GO_BUILD_RETRIES' '3')
        for ($attempt = 1; $attempt -le $maxAttempts; $attempt++) {
            if ($attempt -gt 1) {
                Write-Host ("  - retrying {0} build ({1}/{2})..." -f $Label, $attempt, $maxAttempts) -ForegroundColor Yellow
                Start-Sleep -Seconds 3
            }
            & cmd.exe /d /c $cmdText
            if ($LASTEXITCODE -eq 0) {
                return
            }
        }
        throw ("Local {0} build failed." -f $Label)
    }

    Write-Host ("  - target: {0}/{1}, CGO_ENABLED={2}" -f $goos, $goarch, $cgo)
    if ($BuildHubCenter) {
        Write-Host '  - building hubcenter locally...'
        Invoke-GoBuildCmd -OutputPath (Join-Path $binDirForGo $HubCenterBinaryName) -PackagePath './hubcenter/cmd/hubcenter' -Label 'hubcenter'
    }

    if ($BuildHub -or $BuildMaclawSrv -or $BuildDesktoPD) {
        # One shared version triple for every service binary: build_number +
        # HEAD sha + build time, the protocol corelib/versioncheck compares.
        $svcVersion = 'dev'
        $buildNumberPath = Join-Path $SourceRoot 'build_number'
        if (Test-Path $buildNumberPath) {
            $svcVersion = (Get-Content $buildNumberPath -Raw).Trim() -replace '[^0-9]', ''
            if ([string]::IsNullOrWhiteSpace($svcVersion)) { $svcVersion = 'dev' }
        }
        $svcCommit = ''
        try { $svcCommit = (& git -C $SourceRoot rev-parse --short HEAD 2>$null) } catch {}
        $svcBuilt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
        $svcLdFlags = "-s -w -X main.serviceVersion=$svcVersion -X main.serviceCommit=$svcCommit -X main.serviceBuiltAt=$svcBuilt"
    }

    if ($BuildHub) {
        Write-Host '  - building hub locally...'
        Invoke-GoBuildCmd -OutputPath (Join-Path $binDirForGo $HubBinaryName) -PackagePath './hub/cmd/hub' -Label 'hub' -LdFlags $svcLdFlags
        Write-Host '  - building mobile meeting ASR worker locally...'
        Invoke-GoBuildCmd -OutputPath (Join-Path $binDirForGo $MeetingASRWorkerBinaryName) -PackagePath './hub/cmd/meeting_asr_worker' -Label 'mobile meeting ASR worker'
    }

    if ($BuildMaclawSrv) {
        Write-Host '  - building maclawsrv locally...'
        Invoke-GoBuildCmd -OutputPath (Join-Path $binDirForGo 'maclawsrv') -PackagePath './MaClawSrv' -Label 'maclawsrv' -LdFlags $svcLdFlags
    }

    if ($BuildDesktoPD) {
        Write-Host '  - building desktopd locally...'
        Invoke-GoBuildCmd -OutputPath (Join-Path $binDirForGo 'desktopd') -PackagePath './desktopd/cmd/desktopd' -Label 'desktopd' -LdFlags $svcLdFlags
    }
}
function Write-InventoryFile {
    param(
        [string]$Path,
        [string]$ClusterSecret
    )

    $secret = Escape-Psd1String $ClusterSecret
    $content = @"
@{
    ClusterSecret = '$secret'

    HubCenters = @(
        @{
            NodeID        = 'hc-1'
            NodeName      = 'hubcenter-1'
            PublicBaseURL = 'https://hubs.mypapers.top'
            AdvertiseURL  = 'http://hub.mypapers.top:9388'
            DatabaseDSN   = './data/codeclaw-hubcenter.db'
        },
        @{
            NodeID        = 'hc-2'
            NodeName      = 'hubcenter-2'
            PublicBaseURL = 'https://hubs.maclaw.top'
            AdvertiseURL  = 'http://107.172.86.131:9388'
            DatabaseDSN   = './data/codeclaw-hubcenter.db'
        },
        @{
            NodeID        = 'hc-3'
            NodeName      = 'hubcenter-3'
            PublicBaseURL = 'https://hubs2.maclaw.top'
            AdvertiseURL  = 'http://66.154.113.63:9388'
            DatabaseDSN   = './data/codeclaw-hubcenter.db'
        }
    )

    Hubs = @(
        @{
            FileName              = 'hub-mypapers.yaml'
            PublicBaseURL         = 'https://hub.mypapers.top'
            PrimaryCenterBaseURL  = 'https://hubs.mypapers.top'
            CenterBaseURLs        = @(
                'https://hubs.mypapers.top',
                'https://hubs.maclaw.top',
                'https://hubs2.maclaw.top'
            )
            DatabaseDSN           = './data/codeclaw-hub.db'
            Visibility            = 'shared'
            CorporateEmailDomain  = 'rapidai.tech'
            CorporateEmailDomains = @('rapidai.tech', 'qianxin.com')
            AcceptPublicSignup    = `$false
        },
        @{
            FileName              = 'hub-maclaw.yaml'
            PublicBaseURL         = 'https://hub.maclaw.top'
            PrimaryCenterBaseURL  = 'https://hubs.maclaw.top'
            CenterBaseURLs        = @(
                'https://hubs.mypapers.top',
                'https://hubs.maclaw.top',
                'https://hubs2.maclaw.top'
            )
            DatabaseDSN           = './data/codeclaw-hub.db'
            Visibility            = 'shared'
            CorporateEmailDomain  = ''
            CorporateEmailDomains = @()
            AcceptPublicSignup    = `$true
        },
        @{
            FileName              = 'hub2-maclaw.yaml'
            PublicBaseURL         = 'https://hub2.maclaw.top'
            PrimaryCenterBaseURL  = 'https://hubs2.maclaw.top'
            CenterBaseURLs        = @(
                'https://hubs.mypapers.top',
                'https://hubs.maclaw.top',
                'https://hubs2.maclaw.top'
            )
            DatabaseDSN           = './data/codeclaw-hub.db'
            Visibility            = 'shared'
            CorporateEmailDomain  = ''
            CorporateEmailDomains = @()
            AcceptPublicSignup    = `$true
        }
    )
}
"@
    Set-Content -LiteralPath $Path -Value $content -Encoding UTF8
}

function Get-DeployEdgeNodesValue {
    $value = [Environment]::GetEnvironmentVariable('HUB_EDGE_NODES')
    if ([string]::IsNullOrWhiteSpace($value)) {
        return 'on'
    }
    switch ($value.Trim().ToLowerInvariant()) {
        { $_ -in @('1', 'on', 'true', 'yes', '0', 'off', 'false', 'no') } { return $_ }
        default { return 'on' }
    }
}

function Write-RemoteScript {
    param([string]$Path)

    $lines = @(
        '#!/bin/sh',
        'set -eu',
        '',
        ': "${REMOTE_TMP_DIR:=/tmp/aicoder_deploy}"',
        ': "${REMOTE_HUB_DIR:=/data/soft/hub}"',
        ': "${REMOTE_HUBCENTER_DIR:=/data/soft/hubcenter}"',
        ': "${DEPLOY_HUBCENTER:=1}"',
        ': "${DEPLOY_HUB:=0}"',
        ': "${ENSURE_HUB_MODELS:=0}"',
        ': "${HUB_MODEL_BASE_URL:=https://github.com/RapidAI/MaClaw/releases/download/Model_Release}"',
        ': "${HUB_MODEL_FILES:=Qwen3-Embedding-0.6B-Q8_0.gguf head_mlp_qwen3go_r13f1.json tool_head_ovr_qwen3go_r5.json interrupt_relevance_qwen3go.json sensevoice-small-q8.gguf campplus-cn-common.cmpg omniparser-v2.yolow kokoro-v1_0.koro kokoro_82m_selected_voices_koro_v2.zip ocr-models.zip formulanet-encoder.onnx formulanet-decoder.onnx formulanet-decoder-past.onnx formulanet-tokenizer.json PP-DocLayoutV3.onnx PP-DocLayoutV3.onnx.data unet.onnx}"',
        ': "${HUB_CONFIG_BASENAME:=}"',
        ': "${HUBCENTER_CONFIG_BASENAME:=hubcenter-config.yaml}"',
        ': "${HUB_BINARY_NAME:=maclaw-hub}"',
        ': "${HUBCENTER_BINARY_NAME:=maclaw-hubcenter}"',
        ': "${MEETING_ASR_WORKER_BINARY_NAME:=meeting_asr_worker}"',
        ': "${DEPLOY_MACLAWSRV:=0}"',
        ': "${MACLAWSRV_DIR:=/data/soft/maclaw_srv}"',
        ': "${MACLAWSRV_BIND_ADDR:=:18080}"',
        ': "${MACLAWSRV_PORT:=18080}"',
        ': "${DEPLOY_DESKTOPD:=0}"',
        ': "${DESKTOPD_DEPLOY_DIR:=/data/soft/maclaw_desktopd}"',
        ': "${DESKTOPD_BIND_ADDR:=127.0.0.1:18081}"',
        ': "${DESKTOPD_PORT:=18081}"',
        ': "${DESKTOPD_ADVERTISE_HOST:=}"',
        ': "${DESKTOPD_IMAGE:=maclaw-gui:2}"',
        ': "${DESKTOPD_SKIP_IMAGE_BUILD:=0}"',
        ': "${DESKTOPD_IMAGE_FROM:=build}"',
        ': "${CLEAN_HUBCENTER_DB:=0}"',
        ': "${HUBCENTER_DB_PATH:=./data/codeclaw-hubcenter.db}"',
        '',
        'PATH="$PATH:/usr/local/go/bin:/root/go/bin"',
        'export PATH',
        '',
        'SRC_ROOT="$REMOTE_TMP_DIR/src"',
        'ARCHIVE_PATH="$REMOTE_TMP_DIR/maclaw-deploy.tar.gz"',
        'HUB_DATA_DIR="$REMOTE_HUB_DIR/data"',
        'HUB_MODELS_DIR="$HUB_DATA_DIR/models"',
        'HOME_MODELS_DIR="$HOME/.maclaw/models"',
        'MODEL_SENTINEL="$HUB_MODELS_DIR/.models-initialized"',
        'MODEL_LOCK="$HUB_MODELS_DIR/.models-downloading"',
        'MODEL_SCRIPT="$HUB_DATA_DIR/download-models.sh"',
        'MODEL_LOG="$HUB_DATA_DIR/logs/model-download.log"',
        '',
        'rm -rf "$SRC_ROOT"',
        'mkdir -p "$SRC_ROOT"',
        'tar -xzf "$ARCHIVE_PATH" -C "$SRC_ROOT"',
        'cd "$SRC_ROOT"',
        '',
        'echo "[remote] Using uploaded local binaries."',
        '',
        'backup_and_write_config() {',
        '  target_path="$1"',
        '  source_path="$2"',
        '  if [ ! -f "$source_path" ]; then',
        '    echo "[ERROR] Missing config payload: $source_path" >&2',
        '    exit 1',
        '  fi',
        '  mkdir -p "$(dirname "$target_path")"',
        '  if [ -f "$target_path" ]; then',
        '    cp -f "$target_path" "$target_path.bak"',
        '  fi',
        '  cp -f "$source_path" "$target_path"',
        '}',
        '',
        'verify_web_manifest() {',
        '  verify_target_dir="$1"',
        '  verify_manifest="$2"',
        '  verify_label="$3"',
        '  if ! command -v sha256sum >/dev/null 2>&1; then',
        '    echo "[ERROR] sha256sum is required to verify $verify_label assets" >&2',
        '    exit 1',
        '  fi',
        '  if [ ! -f "$verify_manifest" ]; then',
        '    echo "[ERROR] Missing $verify_label asset manifest: $verify_manifest" >&2',
        '    exit 1',
        '  fi',
        '  echo "[remote] Verifying $verify_label static assets..."',
        '  (cd "$verify_target_dir" && sha256sum -c "$verify_manifest")',
        '}',
        '',
        'replace_web_tree() {',
        '  source_dir="$1"',
        '  target_dir="$2"',
        '  manifest="$3"',
        '  label="$4"',
        '  parent_dir=$(dirname "$target_dir")',
        '  deploy_nonce=$(date +%s).$$',
        '  staging_dir="${target_dir}.deploying.${deploy_nonce}"',
        '  if [ ! -d "$source_dir" ]; then',
        '    echo "[ERROR] Missing $label source assets: $source_dir" >&2',
        '    exit 1',
        '  fi',
        '  # Stage beside the live directory: the final rename is atomic and',
        '  # a failed copy leaves the currently served files untouched.',
        '  mkdir -p "$parent_dir"',
        '  rm -rf "$staging_dir"',
        '  mkdir -p "$staging_dir"',
        '  cp -R "$source_dir"/. "$staging_dir"/',
        '  verify_web_manifest "$staging_dir" "$manifest" "$label"',
        '  rm -rf "$target_dir"',
        '  mv "$staging_dir" "$target_dir"',
        '}',
        '',
        'stop_hubcenter_process() {',
		'  if command -v systemctl >/dev/null 2>&1 && systemctl cat "$HUBCENTER_BINARY_NAME.service" >/dev/null 2>&1; then',
		'    echo "[remote] Stopping systemd service: $HUBCENTER_BINARY_NAME.service"',
		'    systemctl stop "$HUBCENTER_BINARY_NAME.service"',
		'  fi',
        '  pid_file="$REMOTE_HUBCENTER_DIR/data/$HUBCENTER_BINARY_NAME.pid"',
        '  legacy_pid_file="$REMOTE_HUBCENTER_DIR/data/maclaw-hubcenter.pid"',
        '  for file in "$pid_file" "$legacy_pid_file"; do',
        '    if [ -f "$file" ]; then',
        '      old_pid=$(cat "$file" 2>/dev/null || true)',
        '      if [ -n "${old_pid:-}" ] && kill -0 "$old_pid" 2>/dev/null; then',
        '        echo "[remote] Stopping hubcenter process before DB rebuild: $old_pid"',
        '        kill "$old_pid" 2>/dev/null || true',
        '        sleep 2',
        '        if kill -0 "$old_pid" 2>/dev/null; then',
        '          kill -9 "$old_pid" 2>/dev/null || true',
        '        fi',
        '      fi',
        '      rm -f "$file"',
        '    fi',
        '  done',
        '  ps -eo pid=,args= | awk -v cmd="$REMOTE_HUBCENTER_DIR/$HUBCENTER_BINARY_NAME" ''$2 == cmd { print $1 }'' | while read -r pid; do',
        '    if [ -n "${pid:-}" ]; then',
        '      echo "[remote] Stopping stale hubcenter process before DB rebuild: $pid"',
        '      kill "$pid" 2>/dev/null || true',
        '      sleep 1',
        '      if kill -0 "$pid" 2>/dev/null; then',
        '        kill -9 "$pid" 2>/dev/null || true',
        '      fi',
        '    fi',
        '  done',
        '  ps -eo pid=,args= | awk -v dir="$REMOTE_HUBCENTER_DIR/" ''index($0, dir) && ($0 ~ /maclaw-hubcenter/ || $0 ~ /tigerclaw-hubcenter/) { print $1 }'' | while read -r pid; do',
        '    if [ -n "${pid:-}" ] && [ "$pid" != "$$" ]; then',
        '      echo "[remote] Stopping hubcenter process from deploy dir before update: $pid"',
        '      kill "$pid" 2>/dev/null || true',
        '      sleep 1',
        '      if kill -0 "$pid" 2>/dev/null; then',
        '        kill -9 "$pid" 2>/dev/null || true',
        '      fi',
        '    fi',
        '  done',
        '  ps -eo pid=,args= | awk ''$0 ~ /(^|[\/ ])(maclaw-hubcenter|tigerclaw-hubcenter)( |$)/ { print $1 }'' | while read -r pid; do',
        '    if [ -n "${pid:-}" ] && [ "$pid" != "$$" ]; then',
        '      echo "[remote] Stopping hubcenter process by binary name before update: $pid"',
        '      kill "$pid" 2>/dev/null || true',
        '      sleep 1',
        '      if kill -0 "$pid" 2>/dev/null; then',
        '        kill -9 "$pid" 2>/dev/null || true',
        '      fi',
        '    fi',
        '  done',
        '}',
        '',
        'clean_hubcenter_db_if_requested() {',
        '  if [ "$CLEAN_HUBCENTER_DB" != "1" ]; then',
        '    return 0',
        '  fi',
        '  if ! command -v sqlite3 >/dev/null 2>&1; then',
        '    echo "[ERROR] sqlite3 is required for --clean-hubcenter-db" >&2',
        '    exit 1',
        '  fi',
        '  if [ -z "$HUBCENTER_DB_PATH" ]; then',
        '    echo "[ERROR] HUBCENTER_DB_PATH is empty" >&2',
        '    exit 1',
        '  fi',
        '  case "$HUBCENTER_DB_PATH" in',
        '    /*) db_path="$HUBCENTER_DB_PATH" ;;',
        '    *) db_path="$REMOTE_HUBCENTER_DIR/$HUBCENTER_DB_PATH" ;;',
        '  esac',
        '  if [ ! -f "$db_path" ]; then',
        '    echo "[remote] HubCenter DB not found, skip rebuild: $db_path"',
        '    return 0',
        '  fi',
        '  db_dir=$(dirname "$db_path")',
        '  ts=$(date +%Y%m%d_%H%M%S)',
        '  backup_path="$db_path.bak.$ts"',
        '  dump_path="$db_dir/hubcenter_clean.$ts.sql"',
        '  new_path="$db_path.clean.$ts"',
        '  echo "[remote] Rebuilding HubCenter DB without HA history: $db_path"',
        '  stop_hubcenter_process',
        '  cp -f "$db_path" "$backup_path"',
        '  sqlite3 "$db_path" ''.dump'' | grep -v -E ''ha_sync_ops|ha_applied_ops'' > "$dump_path"',
        '  sqlite3 "$new_path" < "$dump_path"',
        '  mv -f "$db_path" "$db_path.old.$ts"',
        '  mv -f "$new_path" "$db_path"',
        '  rm -f "$dump_path" "$db_path-shm" "$db_path-wal"',
        '  echo "[remote] HubCenter DB rebuilt. Backup: $backup_path"',
        '}',
        '',
        'is_allowed_model_file() {',
        '  case "$1" in',
        '    ""|*/*|*\\*|*..*) return 1 ;;',
        '    *.gguf|*.cmpg|*.onnx|*.onnx.data|*.yolow|*.koro|*.zip|*.json) return 0 ;;',
        '    *) return 1 ;;',
        '  esac',
        '}',
        '',
        'seed_home_models() {',
        '  mkdir -p "$HOME_MODELS_DIR"',
        '  for name in $HUB_MODEL_FILES; do',
        '    if ! is_allowed_model_file "$name"; then',
        '      echo "[remote] Skip unsafe model filename: $name" >&2',
        '      continue',
        '    fi',
        '    src="$HUB_MODELS_DIR/$name"',
        '    if [ -s "$src" ] && [ ! -s "$HOME_MODELS_DIR/$name" ]; then',
        '      cp -f "$src" "$HOME_MODELS_DIR/$name"',
        '    fi',
        '  done',
        '}',
        '',
        'write_model_download_script() {',
        '  mkdir -p "$HUB_MODELS_DIR" "$HUB_DATA_DIR/logs"',
        '  cat > "$MODEL_SCRIPT" <<''MODELEOF''',
        '#!/bin/sh',
        '# maclaw-model-download-v2',
        'set -eu',
        'BASE_URL="$1"',
        'TARGET_DIR="$2"',
        'HOME_DIR="$3"',
        'SENTINEL="$4"',
        'LOCK_FILE="$5"',
        'shift 5',
        'mkdir -p "$TARGET_DIR" "$HOME_DIR"',
        'cleanup() { rm -f "$LOCK_FILE"; }',
        'trap cleanup EXIT INT TERM',
        'is_allowed_model_file() {',
        '  case "$1" in',
        '    ""|*/*|*\\*|*..*) return 1 ;;',
        '    *.gguf|*.cmpg|*.onnx|*.onnx.data|*.yolow|*.koro|*.zip|*.json) return 0 ;;',
        '    *) return 1 ;;',
        '  esac',
        '}',
        'download_one() {',
        '  name="$1"',
        '  url="$BASE_URL/$name"',
        '  target="$TARGET_DIR/$name"',
        '  tmp="$target.part"',
        '  if [ -s "$target" ]; then',
        '    cp -f "$target" "$HOME_DIR/$name"',
        '    return 0',
        '  fi',
        '  rm -f "$tmp"',
        '  if command -v curl >/dev/null 2>&1; then',
        '    if ! curl -L --fail --retry 3 --retry-delay 2 --connect-timeout 15 -o "$tmp" "$url"; then',
        '      rm -f "$tmp"',
        '      return 1',
        '    fi',
        '  elif command -v wget >/dev/null 2>&1; then',
        '    if ! wget --tries=3 --timeout=30 -O "$tmp" "$url"; then',
        '      rm -f "$tmp"',
        '      return 1',
        '    fi',
        '  else',
        '    echo "[ERROR] Neither curl nor wget is available" >&2',
        '    exit 1',
        '  fi',
        '  mv -f "$tmp" "$target"',
        '  cp -f "$target" "$HOME_DIR/$name"',
        '}',
        'rc=0',
        'for file in "$@"; do',
        '  if ! is_allowed_model_file "$file"; then',
        '    echo "[WARN] Skip unsafe model filename: $file" >&2',
        '    continue',
        '  fi',
        '  download_one "$file" || rc=1',
        'done',
        'if [ "$rc" -ne 0 ]; then exit 1; fi',
        'touch "$SENTINEL"',
        'MODELEOF',
        '  chmod +x "$MODEL_SCRIPT"',
        '}',
        '',
        'hub_models_missing() {',
        '  valid_model_count=0',
        '  for name in $HUB_MODEL_FILES; do',
        '    if ! is_allowed_model_file "$name"; then',
        '      echo "[remote] Skip unsafe model filename: $name" >&2',
        '      continue',
        '    fi',
        '    valid_model_count=$((valid_model_count + 1))',
        '    if [ ! -s "$HUB_MODELS_DIR/$name" ]; then',
        '      return 0',
        '    fi',
        '  done',
        '  if [ "$valid_model_count" -eq 0 ]; then',
        '    return 0',
        '  fi',
        '  return 1',
        '}',
        '',
        'ensure_hub_models() {',
        '  mkdir -p "$HUB_MODELS_DIR" "$HUB_DATA_DIR/logs"',
        '  if ! hub_models_missing; then',
        '    touch "$MODEL_SENTINEL"',
        '    seed_home_models',
        '    return 0',
        '  fi',
        '  rm -f "$MODEL_SENTINEL"',
        '  filtered_model_files=""',
        '  for name in $HUB_MODEL_FILES; do',
        '    if is_allowed_model_file "$name"; then',
        '      filtered_model_files="$filtered_model_files $name"',
        '    else',
        '      echo "[remote] Skip unsafe model filename: $name" >&2',
        '    fi',
        '  done',
        '  filtered_model_files=$(printf "%s" "$filtered_model_files" | xargs)',
        '  if [ -z "$filtered_model_files" ]; then',
        '    echo "[remote] No valid hub model files configured." >&2',
        '    return 1',
        '  fi',
        '  if [ -f "$MODEL_LOCK" ]; then',
        '    echo "[remote] Hub model download already in progress."',
        '    return 0',
        '  fi',
        '  write_model_download_script',
        '  touch "$MODEL_LOCK"',
        '  nohup "$MODEL_SCRIPT" "$HUB_MODEL_BASE_URL" "$HUB_MODELS_DIR" "$HOME_MODELS_DIR" "$MODEL_SENTINEL" "$MODEL_LOCK" $filtered_model_files >> "$MODEL_LOG" 2>&1 &',
        '  echo "[remote] Hub model download started in background: $MODEL_LOG"',
        '}',
        '',
        'deploy_hubcenter() {',
        '  mkdir -p "$REMOTE_HUBCENTER_DIR" "$REMOTE_HUBCENTER_DIR/configs" "$REMOTE_HUBCENTER_DIR/data" "$REMOTE_HUBCENTER_DIR/data/logs"',
        '  if [ ! -f "$SRC_ROOT/bin/$HUBCENTER_BINARY_NAME" ]; then',
        '    echo "[ERROR] Missing hubcenter binary: $SRC_ROOT/bin/$HUBCENTER_BINARY_NAME" >&2',
        '    exit 1',
        '  fi',
        '  stop_hubcenter_process',
        '  cp -f "$SRC_ROOT/bin/$HUBCENTER_BINARY_NAME" "$REMOTE_HUBCENTER_DIR/$HUBCENTER_BINARY_NAME"',
        '  chmod +x "$REMOTE_HUBCENTER_DIR/$HUBCENTER_BINARY_NAME"',
        '  if [ -f "$SRC_ROOT/hubcenter/start.sh" ]; then',
        '    cp -f "$SRC_ROOT/hubcenter/start.sh" "$REMOTE_HUBCENTER_DIR/start.sh"',
        '    sed -i ''s/\r$//'' "$REMOTE_HUBCENTER_DIR/start.sh"',
        '    sed -i "s/maclaw-hubcenter/$HUBCENTER_BINARY_NAME/g" "$REMOTE_HUBCENTER_DIR/start.sh"',
        '    chmod +x "$REMOTE_HUBCENTER_DIR/start.sh"',
        '  fi',
        '  if [ -f "$SRC_ROOT/hubcenter/configs/config.example.yaml" ]; then',
        '    cp -f "$SRC_ROOT/hubcenter/configs/config.example.yaml" "$REMOTE_HUBCENTER_DIR/configs/config.example.yaml"',
        '  fi',
        '  replace_web_tree "$SRC_ROOT/hubcenter/web" "$REMOTE_HUBCENTER_DIR/web" "$SRC_ROOT/deploy-manifest/hubcenter-web.sha256" "hubcenter"',
        '  backup_and_write_config "$REMOTE_HUBCENTER_DIR/configs/config.yaml" "$REMOTE_TMP_DIR/$HUBCENTER_CONFIG_BASENAME"',
        '}',
        '',
        'deploy_hub() {',
        '  mkdir -p "$REMOTE_HUB_DIR" "$REMOTE_HUB_DIR/configs" "$REMOTE_HUB_DIR/data" "$REMOTE_HUB_DIR/data/logs"',
        '  if [ ! -f "$SRC_ROOT/bin/$HUB_BINARY_NAME" ]; then',
        '    echo "[ERROR] Missing hub binary: $SRC_ROOT/bin/$HUB_BINARY_NAME" >&2',
        '    exit 1',
        '  fi',
        '  cp -f "$SRC_ROOT/bin/$HUB_BINARY_NAME" "$REMOTE_HUB_DIR/$HUB_BINARY_NAME"',
        '  chmod +x "$REMOTE_HUB_DIR/$HUB_BINARY_NAME"',
        '  if [ ! -f "$SRC_ROOT/bin/$MEETING_ASR_WORKER_BINARY_NAME" ]; then',
        '    echo "[ERROR] Missing mobile meeting ASR worker: $SRC_ROOT/bin/$MEETING_ASR_WORKER_BINARY_NAME" >&2',
        '    exit 1',
        '  fi',
        '  cp -f "$SRC_ROOT/bin/$MEETING_ASR_WORKER_BINARY_NAME" "$REMOTE_HUB_DIR/meeting_asr_worker"',
        '  chmod +x "$REMOTE_HUB_DIR/meeting_asr_worker"',
        '  if [ -f "$SRC_ROOT/hub/start.sh" ]; then',
        '    cp -f "$SRC_ROOT/hub/start.sh" "$REMOTE_HUB_DIR/start.sh"',
        '    sed -i ''s/\r$//'' "$REMOTE_HUB_DIR/start.sh"',
        '    sed -i "s/maclaw-hub/$HUB_BINARY_NAME/g" "$REMOTE_HUB_DIR/start.sh"',
        '    chmod +x "$REMOTE_HUB_DIR/start.sh"',
        '  fi',
        '  if [ -f "$SRC_ROOT/hub/run-systemd.sh" ]; then',
        '    cp -f "$SRC_ROOT/hub/run-systemd.sh" "$REMOTE_HUB_DIR/run-systemd.sh"',
        '    sed -i ''s/\r$//'' "$REMOTE_HUB_DIR/run-systemd.sh"',
        '    sed -i "s/maclaw-hub/$HUB_BINARY_NAME/g" "$REMOTE_HUB_DIR/run-systemd.sh"',
        '    chmod +x "$REMOTE_HUB_DIR/run-systemd.sh"',
        '  fi',
        '  edge_file="$REMOTE_HUB_DIR/edge.env"',
        '  edge_tmp="$edge_file.tmp"',
        '  : > "$edge_tmp"',
        '  if [ -f "$edge_file" ]; then',
        '    while IFS= read -r edge_line || [ -n "$edge_line" ]; do',
        '      case "$edge_line" in',
        '        HUB_EDGE_NODES=*|export\ HUB_EDGE_NODES=*) ;;',
        '        *) printf "%s\n" "$edge_line" >> "$edge_tmp" ;;',
        '      esac',
        '    done < "$edge_file"',
        '  fi',
        ('  printf "%s\n" "HUB_EDGE_NODES={0}" >> "$edge_tmp"' -f (Get-DeployEdgeNodesValue)),
        '  mv -f "$edge_tmp" "$edge_file"',
        '  chmod 600 "$edge_file"',
        '  if [ -f "$SRC_ROOT/hub/configs/config.example.yaml" ]; then',
        '    cp -f "$SRC_ROOT/hub/configs/config.example.yaml" "$REMOTE_HUB_DIR/configs/config.example.yaml"',
        '  fi',
        '  replace_web_tree "$SRC_ROOT/hub/web" "$REMOTE_HUB_DIR/web" "$SRC_ROOT/deploy-manifest/hub-web.sha256" "hub"',
        '  backup_and_write_config "$REMOTE_HUB_DIR/configs/config.yaml" "$REMOTE_TMP_DIR/$HUB_CONFIG_BASENAME"',
        '}',
        '',
        'install_logrotate_config() {',
        '  if ! command -v logrotate >/dev/null 2>&1; then',
        '    echo "[WARN] logrotate not found on remote host, skipping log rotation config"',
        '    return 0',
        '  fi',
        '  cat > /etc/logrotate.d/maclaw-hub <<LOGROTATEEOF',
        '$REMOTE_HUB_DIR/data/logs/*.out.log $REMOTE_HUBCENTER_DIR/*.out $REMOTE_HUBCENTER_DIR/data/logs/*.log {',
        '    weekly',
        '    rotate 4',
        '    compress',
        '    missingok',
        '    notifempty',
        '    copytruncate',
        '    maxsize 512M',
        '}',
        '$REMOTE_HUB_DIR/data/logs/hub.log $REMOTE_HUB_DIR/data/logs/registration.log {',
        '    weekly',
        '    rotate 4',
        '    compress',
        '    missingok',
        '    notifempty',
        '    copytruncate',
        '    maxsize 64M',
        '}',
        'LOGROTATEEOF',
        '  chmod 644 /etc/logrotate.d/maclaw-hub',
        '  logrotate -d /etc/logrotate.d/maclaw-hub >/dev/null 2>&1 \',
        '    && echo "[remote] logrotate config installed: /etc/logrotate.d/maclaw-hub" \',
        '    || echo "[WARN] logrotate config failed validation: /etc/logrotate.d/maclaw-hub"',
        '}',
        '',
        'rand_secret() {',
        '  if command -v openssl >/dev/null 2>&1; then',
        '    openssl rand -base64 48 | tr -d ''\n''',
        '  else',
        '    dd if=/dev/urandom bs=48 count=1 2>/dev/null | base64 | tr -d ''\n''',
        '  fi',
        '}',
        '',
        'deploy_maclawsrv() {',
        '  if [ ! -f "$SRC_ROOT/bin/maclawsrv" ]; then',
        '    echo "[ERROR] Missing maclawsrv binary: $SRC_ROOT/bin/maclawsrv" >&2',
        '    exit 1',
        '  fi',
        '  echo "[remote] Deploying maclawsrv..."',
        '  mkdir -p "$MACLAWSRV_DIR/bin" "$MACLAWSRV_DIR/data" "$MACLAWSRV_DIR/logs"',
        '  if [ -f "$MACLAWSRV_DIR/bin/maclawsrv" ]; then',
        '    cp -f "$MACLAWSRV_DIR/bin/maclawsrv" "$MACLAWSRV_DIR/bin/maclawsrv.previous"',
        '  fi',
        '  cp -f "$SRC_ROOT/bin/maclawsrv" "$MACLAWSRV_DIR/bin/maclawsrv"',
        '  chmod +x "$MACLAWSRV_DIR/bin/maclawsrv"',
        '  if [ ! -f "$MACLAWSRV_DIR/.env" ]; then',
        '    admin_secret=$(rand_secret)',
        '    token_secret=$(rand_secret)',
        '    cat > "$MACLAWSRV_DIR/.env" <<ENVEOF',
        'MACLAW_DATA_ROOT=$MACLAWSRV_DIR/data',
        'MACLAW_HTTP_ADDR=$MACLAWSRV_BIND_ADDR',
        'MACLAW_ALLOW_INSECURE_HTTP=true',
        'MACLAW_ADMIN_SECRET=$admin_secret',
        'MACLAW_TOKEN_SECRET=$token_secret',
        'MACLAW_ADMIN_WEB_DEFAULT_LOCALE=zh-CN',
        'MACLAW_ENABLE_SCHEDULER=true',
        'ENVEOF',
        '    chmod 600 "$MACLAWSRV_DIR/.env"',
        '    echo "[remote] Created $MACLAWSRV_DIR/.env with generated secrets."',
        '  else',
        '    grep -q ''^MACLAW_DATA_ROOT='' "$MACLAWSRV_DIR/.env" || echo "MACLAW_DATA_ROOT=$MACLAWSRV_DIR/data" >> "$MACLAWSRV_DIR/.env"',
        '    grep -q ''^MACLAW_HTTP_ADDR='' "$MACLAWSRV_DIR/.env" || echo "MACLAW_HTTP_ADDR=$MACLAWSRV_BIND_ADDR" >> "$MACLAWSRV_DIR/.env"',
        '    grep -q ''^MACLAW_ALLOW_INSECURE_HTTP='' "$MACLAWSRV_DIR/.env" || echo "MACLAW_ALLOW_INSECURE_HTTP=true" >> "$MACLAWSRV_DIR/.env"',
        '    grep -q ''^MACLAW_ADMIN_WEB_DEFAULT_LOCALE='' "$MACLAWSRV_DIR/.env" || echo "MACLAW_ADMIN_WEB_DEFAULT_LOCALE=zh-CN" >> "$MACLAWSRV_DIR/.env"',
        '    grep -q ''^MACLAW_ENABLE_SCHEDULER='' "$MACLAWSRV_DIR/.env" || echo "MACLAW_ENABLE_SCHEDULER=true" >> "$MACLAWSRV_DIR/.env"',
        '  fi',
        '  cat > "$MACLAWSRV_DIR/start.sh" <<''STARTEOF''',
        '#!/bin/sh',
        'set -eu',
        'cd "$(dirname "$0")"',
        'set -a',
        '. ./.env',
        'set +a',
        'pkill -f "bin/maclawsrv" 2>/dev/null || true',
        'sleep 1',
        'nohup ./bin/maclawsrv > ./logs/maclawsrv.log 2>&1 &',
        'echo "MaClawSrv started (PID: $!)"',
        'STARTEOF',
        '  chmod +x "$MACLAWSRV_DIR/start.sh"',
        '  restart_maclawsrv() {',
        '    if command -v systemctl >/dev/null 2>&1; then',
        '      cat > /etc/systemd/system/maclawsrv.service <<SERVICEEOF',
        '[Unit]',
        'Description=MaClawSrv REST service',
        'After=network.target',
        '',
        '[Service]',
        'Type=simple',
        'WorkingDirectory=$MACLAWSRV_DIR',
        'EnvironmentFile=$MACLAWSRV_DIR/.env',
        'ExecStart=$MACLAWSRV_DIR/bin/maclawsrv',
        'Restart=always',
        'RestartSec=3',
        'StandardOutput=append:$MACLAWSRV_DIR/logs/maclawsrv.log',
        'StandardError=append:$MACLAWSRV_DIR/logs/maclawsrv.err.log',
        '',
        '[Install]',
        'WantedBy=multi-user.target',
        'SERVICEEOF',
        '      systemctl daemon-reload || return 1',
        '      systemctl enable maclawsrv.service >/dev/null 2>&1 || true',
        '      systemctl restart maclawsrv.service || return 1',
        '      return 0',
        '    fi',
        '    ( cd "$MACLAWSRV_DIR" && ./start.sh ) || return 1',
        '    return 0',
        '  }',
        '  health_maclawsrv() {',
        '    if command -v curl >/dev/null 2>&1; then',
        '      curl -fsS -m 3 "http://127.0.0.1:$MACLAWSRV_PORT/version" >/dev/null 2>&1',
        '      return $?',
        '    fi',
        '    return 0',
        '  }',
        '  if ! restart_maclawsrv; then',
        '    echo "[ERROR] maclawsrv restart failed" >&2',
        '    exit 1',
        '  fi',
        '  ok=0',
        '  i=0',
        '  while [ "$i" -lt 30 ]; do',
        '    if health_maclawsrv; then ok=1; break; fi',
        '    i=$((i + 1))',
        '    sleep 2',
        '  done',
        '  if [ "$ok" != "1" ]; then',
        '    echo "[ERROR] maclawsrv health check failed; rolling back to the previous binary" >&2',
        '    if [ -f "$MACLAWSRV_DIR/bin/maclawsrv.previous" ]; then',
        '      cp -f "$MACLAWSRV_DIR/bin/maclawsrv.previous" "$MACLAWSRV_DIR/bin/maclawsrv"',
        '      chmod +x "$MACLAWSRV_DIR/bin/maclawsrv"',
        '      restart_maclawsrv || true',
        '    fi',
        '    exit 1',
        '  fi',
        '  echo "[remote] maclawsrv deployed and healthy."',
        '}',
        '',
        'deploy_desktopd() {',
        '  echo "[remote] Deploying desktopd..."',
        '  if [ ! -f "$SRC_ROOT/bin/desktopd" ]; then',
        '    echo "[ERROR] Missing desktopd binary: $SRC_ROOT/bin/desktopd" >&2',
        '    exit 1',
        '  fi',
        '  if [ ! -f "$SRC_ROOT/desktopd/remote_deploy.sh" ]; then',
        '    echo "[ERROR] Missing desktopd remote deploy script" >&2',
        '    exit 1',
        '  fi',
        '  if [ ! -d "$SRC_ROOT/desktopd/image" ]; then',
        '    echo "[ERROR] Missing desktopd image build context" >&2',
        '    exit 1',
        '  fi',
        '  ddir="$REMOTE_TMP_DIR/desktopd_deploy"',
        '  rm -rf "$ddir"',
        '  mkdir -p "$ddir/stage/bin" "$ddir/stage/image"',
        '  cp -f "$SRC_ROOT/bin/desktopd" "$ddir/stage/bin/desktopd"',
        '  cp -R "$SRC_ROOT/desktopd/image/." "$ddir/stage/image/"',
        '  tar -czf "$ddir/desktopd-deploy.tar.gz" -C "$ddir/stage" .',
        '  cp -f "$SRC_ROOT/desktopd/remote_deploy.sh" "$ddir/remote_deploy.sh"',
        '  sed -i ''s/\r$//'' "$ddir/remote_deploy.sh"',
        '  REMOTE_TMP_DIR="$ddir" \',
        '  DESKTOPD_DEPLOY_DIR="$DESKTOPD_DEPLOY_DIR" \',
        '  DESKTOPD_BIND_ADDR="$DESKTOPD_BIND_ADDR" \',
        '  DESKTOPD_PORT="$DESKTOPD_PORT" \',
        '  DESKTOPD_ADVERTISE_HOST="$DESKTOPD_ADVERTISE_HOST" \',
        '  DESKTOPD_IMAGE="$DESKTOPD_IMAGE" \',
        '  DESKTOPD_SKIP_IMAGE_BUILD="$DESKTOPD_SKIP_IMAGE_BUILD" \',
        '  DESKTOPD_IMAGE_FROM="$DESKTOPD_IMAGE_FROM" \',
        '  sh "$ddir/remote_deploy.sh"',
        '  rm -rf "$ddir"',
        '  echo "[remote] desktopd deployed."',
        '}',
        '',
        'if [ "$DEPLOY_HUBCENTER" = "1" ]; then',
        '  echo "[remote] Deploying hubcenter files..."',
        '  deploy_hubcenter',
        '  clean_hubcenter_db_if_requested',
        'fi',
        '',
        'if [ "$DEPLOY_HUB" = "1" ]; then',
        '  echo "[remote] Deploying hub files..."',
        '  deploy_hub',
        '  if [ "$ENSURE_HUB_MODELS" = "1" ]; then',
        '    ensure_hub_models',
        '  fi',
        'fi',
        '',
        'if [ "$DEPLOY_HUBCENTER" = "1" ]; then',
        '  echo "[remote] Restarting hubcenter..."',
        '  if [ -x "$REMOTE_HUBCENTER_DIR/start.sh" ]; then',
        '    cd "$REMOTE_HUBCENTER_DIR"',
        '    ./start.sh',
        '  fi',
        'fi',
        '',
        'if [ "$DEPLOY_HUB" = "1" ]; then',
        '  echo "[remote] Restarting hub..."',
        '  if [ -x "$REMOTE_HUB_DIR/start.sh" ]; then',
        '    cd "$REMOTE_HUB_DIR"',
        '    ./start.sh',
        '  fi',
        'fi',
        '',
        'if [ "$DEPLOY_MACLAWSRV" = "1" ]; then',
        '  deploy_maclawsrv',
        'fi',
        '',
        'if [ "$DEPLOY_DESKTOPD" = "1" ]; then',
        '  deploy_desktopd',
        'fi',
        '',
        'install_logrotate_config',
        '',
        'rm -rf "$SRC_ROOT"',
        'rm -rf "$REMOTE_TMP_DIR/desktopd_deploy"',
        'rm -f "$ARCHIVE_PATH" "$REMOTE_TMP_DIR/remote_deploy.sh"',
        'if [ -n "$HUBCENTER_CONFIG_BASENAME" ]; then',
        '  rm -f "$REMOTE_TMP_DIR/$HUBCENTER_CONFIG_BASENAME"',
        'fi',
        'if [ -n "$HUB_CONFIG_BASENAME" ]; then',
        '  rm -f "$REMOTE_TMP_DIR/$HUB_CONFIG_BASENAME"',
        'fi',
        '',
        'echo "Remote build and deploy finished."'
    )
    Set-Content -LiteralPath $Path -Value ($lines -join "`r`n") -Encoding ASCII
}

function Get-ConnectionArgs {
    param(
        [string]$UserName,
        [string]$HostName,
        [int]$Port,
        [string]$Password,
        [string]$HostKey
    )

    $connArgs = @('-batch')
    if (-not [string]::IsNullOrWhiteSpace($HostKey)) {
        $connArgs += @('-hostkey', $HostKey)
    }
    $connArgs += @('-P', [string]$Port, '-pw', $Password, "$UserName@$HostName")
    return ,$connArgs
}

function Invoke-Plink {
    param(
        [string]$PlinkExe,
        [string[]]$ConnectionArgs,
        [string]$CommandText
    )

    # Only for short, simple one-liners. Anything multi-line or containing
    # quotes / $() / {} must go through Invoke-PlinkScript instead — see the
    # comment there.
    & $PlinkExe @ConnectionArgs $CommandText
    if ($LASTEXITCODE -ne 0) {
        throw "Remote command failed: $CommandText"
    }
}

function Invoke-PlinkCapture {
    param(
        [string]$PlinkExe,
        [string[]]$ConnectionArgs,
        [string]$CommandText
    )

    # Same caveat as Invoke-Plink: prefer Invoke-PlinkScript -Capture for
    # anything that is not a trivial one-liner.
    $output = & $PlinkExe @ConnectionArgs $CommandText
    if ($LASTEXITCODE -ne 0) {
        throw "Remote command failed: $CommandText"
    }
    return ($output | Out-String).Trim()
}

function Invoke-PlinkScript {
    param(
        [string]$PlinkExe,
        [string[]]$ConnectionArgs,
        [string]$ScriptText,
        [string]$Label = 'remote script',
        [switch]$Capture
    )

    # Run a multi-line shell script on the remote host.
    #
    # Do NOT pass the script text as an inline command argument: PowerShell
    # rebuilds the native command line from the argv value, and multi-line /
    # complex shell text does not survive that round trip.  The remote bash
    # then sees a mangled script ("set: -: invalid option", "syntax error near
    # unexpected token `fi`") and the step silently misbehaves.  `plink -m`
    # ships the script as a file instead, byte for byte.
    $tempFile = Join-Path $env:TEMP ("plink-script-{0}.sh" -f ([guid]::NewGuid().ToString('N')))
    try {
        # `plink -m` forwards the file verbatim, so the script must already be
        # LF-only and BOM-free, otherwise CR / EF BB BF leak into the first
        # remote commands.
        $normalized = $ScriptText -replace "`r`n", "`n"
        $normalized = $normalized -replace "`r", "`n"
        $normalized = $normalized.TrimStart([char]0xFEFF)
        if (-not $normalized.EndsWith("`n")) {
            $normalized += "`n"
        }
        $utf8NoBom = New-Object System.Text.UTF8Encoding($false)
        [System.IO.File]::WriteAllText($tempFile, $normalized, $utf8NoBom)

        # `-m` is a plink option, so it has to land before the user@host argument
        # that terminates the connection argument list.
        $optionArgs = $ConnectionArgs[0..($ConnectionArgs.Length - 2)]
        $targetSpec = $ConnectionArgs[-1]
        # Decide success purely from the exit code.  A remote command writing to
        # stderr (nginx -t warnings, npm warnings) raises a NativeCommandError
        # record; Windows PowerShell 5.1 does not turn that into a terminating
        # error even under $ErrorActionPreference = 'Stop' (verified), but
        # PowerShell 7.4+ does honour it via $PSNativeCommandUseErrorActionPreference.
        # Scoping the preference keeps this step from ever being skipped into a
        # misleading "non-fatal WARN" because of harmless remote stderr.
        $previousErrorActionPreference = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            if ($Capture) {
                $scriptOutput = & $PlinkExe @optionArgs '-m' $tempFile $targetSpec
            }
            else {
                & $PlinkExe @optionArgs '-m' $tempFile $targetSpec
            }
            $exitCode = $LASTEXITCODE
        }
        finally {
            $ErrorActionPreference = $previousErrorActionPreference
        }
        if ($exitCode -ne 0) {
            throw "Remote command failed: $Label"
        }
        if ($Capture) {
            return ($scriptOutput | Out-String).Trim()
        }
    }
    finally {
        try {
            if ([System.IO.File]::Exists($tempFile)) {
                [System.IO.File]::Delete($tempFile)
            }
        }
        catch {
            Write-Warning ("Failed to remove temporary script {0}: {1}" -f $tempFile, $_.Exception.Message)
        }
    }
}

function Invoke-PscpUpload {
    param(
        [string]$PscpExe,
        [string[]]$ConnectionArgs,
        [string]$LocalPath,
        [string]$RemotePath
    )

    $scpArgs = $ConnectionArgs[0..($ConnectionArgs.Length - 2)]
    $target = $ConnectionArgs[-1]
    & $PscpExe @scpArgs $LocalPath "$($target):$RemotePath"
    if ($LASTEXITCODE -ne 0) {
        throw "Upload failed: $LocalPath -> $RemotePath"
    }
}

function Invoke-RemoteNginxHubProxyFix {
    param(
        [string]$PlinkExe,
        [string[]]$ConnectionArgs,
        [pscustomobject]$Target
    )

    if (-not $Target.DeployHub) {
        return
    }
    if (-not ($Target.PSObject.Properties.Name -contains 'NginxHubProxyPort')) {
        return
    }

    $configPath = if ($Target.PSObject.Properties.Name -contains 'NginxConfigPath') { [string]$Target.NginxConfigPath } else { '' }
    $serverName = if ($Target.PSObject.Properties.Name -contains 'NginxHubServerName') { [string]$Target.NginxHubServerName } else { '' }
    $proxyPort = [string]$Target.NginxHubProxyPort
    if ([string]::IsNullOrWhiteSpace($configPath) -or [string]::IsNullOrWhiteSpace($serverName) -or [string]::IsNullOrWhiteSpace($proxyPort)) {
        return
    }

    $serverPattern = ($serverName -replace '\.', '\.')
    $command = @"
set -e
if [ -f '$configPath' ]; then
  cp -a '$configPath' '$configPath.bak.codex-nginx-proxy'
  sed -i '/server_name[[:space:]]\+$serverPattern;/,/^}/s#proxy_pass http://127\.0\.0\.1:[0-9]\+;#proxy_pass http://127.0.0.1:$proxyPort;#' '$configPath'
  nginx -t
  if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet nginx; then
    systemctl reload nginx
  else
    nginx -s reload
  fi
fi
"@

    Write-Host ("Ensuring nginx proxy for {0} -> 127.0.0.1:{1} on {2}..." -f $serverName, $proxyPort, $Target.Host) -ForegroundColor Cyan
    try {
        Invoke-PlinkScript -PlinkExe $PlinkExe -ConnectionArgs $ConnectionArgs -ScriptText $command -Label ("nginx proxy fix for {0} on {1}" -f $serverName, $Target.Host)
    } catch {
        Write-Host ("  [WARN] nginx proxy fix skipped (non-fatal): {0}" -f $_.Exception.Message) -ForegroundColor Yellow
    }
}

function Invoke-UrlStatusCheck {
    param(
        [string]$Url,
        [string]$Method = 'Get',
        [string]$Body = $null,
        [string]$ContentType = 'application/json',
        [int]$TimeoutSec = 10,
        [int]$Attempts = 3
    )

    $curlExe = Get-Command 'curl.exe' -ErrorAction SilentlyContinue
    if ($null -ne $curlExe) {
        $curlArgs = @('--silent', '--show-error', '--output', 'NUL', '--write-out', '%{http_code}', '--max-time', [string]$TimeoutSec)
        # HTTPS verification is intentionally relaxed only for post-deploy
        # probes: a peer with a bad certificate must not mask a completed rollout.
        if ($Url -match '^https://') {
            $curlArgs += '--insecure'
        }
        $httpMethod = $Method.ToUpperInvariant()
        if ($httpMethod -ne 'GET') {
            $curlArgs += @('--request', $httpMethod)
        }
        if (-not [string]::IsNullOrEmpty($Body) -and $Method -notin @('Get', 'Head')) {
            $curlArgs += @('--header', ("Content-Type: {0}" -f $ContentType), '--data', $Body)
        }
        $curlArgs += $Url

        # A freshly restarted service can be slow on its very first request
        # (cold caches, template/JIT warmup), so a single timeout must not be
        # reported as a failed rollout.  Retry a few times and only fail when
        # no attempt produced a real HTTP status code.
        $lastExit = 0
        $lastOutput = ''
        for ($attempt = 1; $attempt -le [Math]::Max(1, $Attempts); $attempt++) {
            $output = & $curlExe.Source @curlArgs
            $lastExit = $LASTEXITCODE
            $lastOutput = ($output | Out-String).Trim()
            # curl exits 0 on success, or 28 when --max-time elapsed.  On exit
            # 28 --write-out still emits the status code if the response headers
            # already arrived, which is a healthy response rather than a
            # failure.  Exit 28 with 000 means nothing was received at all.
            # Every other exit code (DNS, TLS, connection refused, ...) is a
            # genuine error and must never be treated as success.
            if ($lastExit -eq 0 -or $lastExit -eq 28) {
                if ($lastOutput -match '^[1-5]\d{2}$') {
                    if ($attempt -gt 1) {
                        Write-Host ("    (retry {0} succeeded for {1})" -f $attempt, $Url) -ForegroundColor DarkGray
                    }
                    elseif ($lastExit -ne 0) {
                        Write-Host ("    (curl exit {0} but HTTP {1} received for {2})" -f $lastExit, $lastOutput, $Url) -ForegroundColor DarkGray
                    }
                    return [int]$lastOutput
                }
            }
            else {
                Write-Host ("    (curl exit {0} for {1}: {2})" -f $lastExit, $Url, $lastOutput) -ForegroundColor DarkGray
            }
            if ($attempt -lt [Math]::Max(1, $Attempts)) {
                Start-Sleep -Seconds 3
            }
        }
        throw ("curl smoke check failed after {0} attempt(s) (exit {1}): {2} ({3})" -f [Math]::Max(1, $Attempts), $lastExit, $lastOutput, $Url)
    }

    try {
        $args = @{
            Uri = $Url
            Method = $Method
            UseBasicParsing = $true
            TimeoutSec = $TimeoutSec
        }
        if (-not [string]::IsNullOrEmpty($Body) -and $Method -notin @('Get', 'Head')) {
            $args.Body = $Body
            $args.ContentType = $ContentType
        }
        $response = Invoke-WebRequest @args
        return [int]$response.StatusCode
    }
    catch {
        $resp = $null
        if ($null -ne $_.Exception) {
            $resp = $_.Exception.Response
        }
        if ($null -ne $resp) {
            try {
                return [int]$resp.StatusCode
            }
            catch {
                try {
                    return [int]$resp.StatusCode.value__
                }
                catch {
                }
            }
        }
        throw
    }
}

function Wait-DeploymentReady {
    <#
      Block until every readiness URL answers 200, or the budget runs out.

      A restart is not the same thing as ready.  hubcenter replays its HA op
      history during startup before it binds 9388, and that replay is long:
      on hc-3 it was measured at ~66s with ops=16017 (2026-09-16, run13),
      i.e. ~72s from process launch to "listening on 0.0.0.0:9388".  Probing
      before the listener exists makes nginx answer 502 and turned a healthy
      rollout into a failed deploy.  The op history only grows, so the window
      only widens - waiting for readiness is what makes the smoke check
      meaningful instead of a race.

      Returns $true when ready, $false on timeout.  Callers still run their
      assertions afterwards either way, so a genuinely broken host reports the
      real problem rather than just "not ready".
    #>
    param(
        [string[]]$Urls,
        [int]$TimeoutSec = 180,
        [int]$IntervalSec = 5,
        [int]$ProbeTimeoutSec = 10
    )

    $pending = @($Urls | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    if ($pending.Count -eq 0) {
        return $true
    }

    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    $attempt = 0
    while ($true) {
        $attempt++
        $notReady = @()
        foreach ($url in $pending) {
            $ok = $false
            try {
                if ((Invoke-UrlStatusCheck -Url $url -TimeoutSec $ProbeTimeoutSec -Attempts 1) -eq 200) {
                    $ok = $true
                }
            }
            catch {
                # A connection refusal or timeout while the service is still
                # starting up is exactly what we are waiting on.
            }
            if (-not $ok) {
                $notReady += $url
            }
        }

        if ($notReady.Count -eq 0) {
            if ($attempt -gt 1) {
                Write-Host ("    (ready after {0} probe(s))" -f $attempt) -ForegroundColor DarkGray
            }
            return $true
        }

        if ((Get-Date) -ge $deadline) {
            Write-Host ("    [WARN] still not ready after {0}s: {1}" -f $TimeoutSec, ($notReady -join ', ')) -ForegroundColor Yellow
            return $false
        }

        Write-Host ("    waiting for readiness ({0} pending, {1}s elapsed)..." -f $notReady.Count, [int]((Get-Date) - $deadline.AddSeconds($TimeoutSec)).TotalSeconds) -ForegroundColor DarkGray
        Start-Sleep -Seconds $IntervalSec
    }
}

function Assert-HubCenterProblemReportAdminAsset {
    param(
        [string]$BaseUrl,
        [string]$ExpectedScriptSrc,
        [int]$TimeoutSec = 10
    )

    $baseUrl = $BaseUrl.TrimEnd('/')
    $pagePath = Join-Path ([System.IO.Path]::GetTempPath()) ("hubcenter-admin-{0}.html" -f [guid]::NewGuid().ToString('N'))
    $scriptPath = Join-Path ([System.IO.Path]::GetTempPath()) ("hubcenter-problem-reports-{0}.js" -f [guid]::NewGuid().ToString('N'))
    try {
        $curlExe = Get-Command 'curl.exe' -ErrorAction SilentlyContinue
        if ($null -eq $curlExe) {
            throw 'curl.exe is required for the problem reports admin asset check'
        }
        & $curlExe.Source --silent --show-error --fail --insecure --max-time $TimeoutSec --retry 2 --retry-delay 1 --output $pagePath ($baseUrl + '/admin')
        if ($LASTEXITCODE -ne 0) { throw 'could not fetch admin HTML' }
        $adminPage = Get-Content -LiteralPath $pagePath -Raw
        if ($adminPage -notmatch '/admin/assets/js/problem-reports-tab\.js') {
            throw 'admin HTML does not reference the problem reports script'
        }
        $scriptMatch = [regex]::Match($adminPage, '<script\s+src="(?<src>/admin/assets/js/problem-reports-tab\.js[^\"]*)"')
        if (-not $scriptMatch.Success) {
            throw 'admin HTML does not provide a problem reports script URL'
        }
        $actualScriptSrc = $scriptMatch.Groups['src'].Value
        if (-not [string]::IsNullOrWhiteSpace($ExpectedScriptSrc) -and $actualScriptSrc -ne $ExpectedScriptSrc) {
            throw ("admin HTML references stale problem reports script: expected {0}, got {1}" -f $ExpectedScriptSrc, $actualScriptSrc)
        }
        $scriptURL = $baseUrl + $actualScriptSrc
        $separator = if ($scriptURL.Contains('?')) { '&' } else { '?' }
        # Verify the exact cache-versioned script referenced by the page.  The
        # nonce also prevents an intermediary cache from making a stale asset
        # appear healthy immediately after a deployment.
        $scriptURL += ($separator + 'deploy_check=' + [guid]::NewGuid().ToString('N'))
        & $curlExe.Source --silent --show-error --fail --insecure --max-time $TimeoutSec --retry 2 --retry-delay 1 --header 'Cache-Control: no-cache' --output $scriptPath $scriptURL
        if ($LASTEXITCODE -ne 0) { throw 'could not fetch the problem reports script' }
        $script = Get-Content -LiteralPath $scriptPath -Raw
        if ($script -notmatch 'installWhenAdminShellReady') {
            throw 'problem reports script is missing or is an obsolete version'
        }
        if ($script -notmatch 'URL\.createObjectURL' -or $script -notmatch "Authorization: 'Bearer '") {
            throw 'problem reports script is missing authenticated local attachment download support'
        }
    }
    catch {
        throw ("problem reports admin asset check failed: {0}" -f $_.Exception.Message)
    }
    finally {
        Remove-Item -LiteralPath $pagePath, $scriptPath -Force -ErrorAction SilentlyContinue
    }
}

function Assert-HubCenterPetStoreAdminAssets {
    param(
        [string]$BaseUrl,
        [pscustomobject]$ExpectedAssetSources,
        [int]$TimeoutSec = 10
    )

    $baseUrl = $BaseUrl.TrimEnd('/')
    $pagePath = Join-Path ([System.IO.Path]::GetTempPath()) ("hubcenter-admin-{0}.html" -f [guid]::NewGuid().ToString('N'))
    $cssPath = Join-Path ([System.IO.Path]::GetTempPath()) ("hubcenter-petstore-{0}.css" -f [guid]::NewGuid().ToString('N'))
    $scriptPath = Join-Path ([System.IO.Path]::GetTempPath()) ("hubcenter-petstore-{0}.js" -f [guid]::NewGuid().ToString('N'))
    try {
        $curlExe = Get-Command 'curl.exe' -ErrorAction SilentlyContinue
        if ($null -eq $curlExe) {
            throw 'curl.exe is required for the Pet Store admin asset check'
        }
        & $curlExe.Source --silent --show-error --fail --insecure --max-time $TimeoutSec --retry 2 --retry-delay 1 --output $pagePath ($baseUrl + '/admin')
        if ($LASTEXITCODE -ne 0) { throw 'could not fetch admin HTML' }
        $adminPage = Get-Content -LiteralPath $pagePath -Raw
        $cssMatch = [regex]::Match($adminPage, '<link\s+rel="stylesheet"\s+href="(?<src>/admin/assets/css/admin-shell\.css[^\"]*)"')
        $scriptMatch = [regex]::Match($adminPage, '<script\s+src="(?<src>/admin/assets/js/petstore-admin\.js[^\"]*)"')
        if (-not $cssMatch.Success -or -not $scriptMatch.Success) {
            throw 'admin HTML does not provide the Pet Store preview assets'
        }
        $actualCSSSrc = $cssMatch.Groups['src'].Value
        $actualScriptSrc = $scriptMatch.Groups['src'].Value
        if ($null -ne $ExpectedAssetSources -and ($actualCSSSrc -ne $ExpectedAssetSources.CSS -or $actualScriptSrc -ne $ExpectedAssetSources.Script)) {
            throw ("admin HTML references stale Pet Store assets: expected CSS {0}, script {1}; got CSS {2}, script {3}" -f $ExpectedAssetSources.CSS, $ExpectedAssetSources.Script, $actualCSSSrc, $actualScriptSrc)
        }
        foreach ($asset in @(
                [pscustomobject]@{ Label = 'stylesheet'; Src = $actualCSSSrc; Path = $cssPath; Marker = '.pet-admin-preview[hidden]{display:none}' },
                [pscustomobject]@{ Label = 'script'; Src = $actualScriptSrc; Path = $scriptPath; Marker = 'setPetStorePreviewVisibility' }
            )) {
            $assetURL = $baseUrl + $asset.Src
            $separator = if ($assetURL.Contains('?')) { '&' } else { '?' }
            $assetURL += ($separator + 'deploy_check=' + [guid]::NewGuid().ToString('N'))
            & $curlExe.Source --silent --show-error --fail --insecure --max-time $TimeoutSec --retry 2 --retry-delay 1 --header 'Cache-Control: no-cache' --output $asset.Path $assetURL
            if ($LASTEXITCODE -ne 0) { throw ("could not fetch Pet Store {0}" -f $asset.Label) }
            $content = Get-Content -LiteralPath $asset.Path -Raw
            if (-not $content.Contains($asset.Marker)) {
                throw ("Pet Store {0} is missing the preview toggle fix" -f $asset.Label)
            }
        }
    }
    catch {
        throw ("Pet Store admin asset check failed: {0}" -f $_.Exception.Message)
    }
    finally {
        Remove-Item -LiteralPath $pagePath, $cssPath, $scriptPath -Force -ErrorAction SilentlyContinue
    }
}

# Wrap a value in single quotes for a remote bash shell, escaping any embedded
# single quotes as '\'' so the token survives byte-for-byte through plink -m.
function ConvertTo-ShellSingleQuoted {
    param([string]$Value)
    if ($null -eq $Value) { $Value = '' }
    return "'" + ([string]$Value -replace "'", "'\''") + "'"
}

# Re-run ONE post-deploy smoke check from a production host (plink), giving a
# vantage point independent of the deploy machine's own network path.
#
# The deploy machine's egress can carry a transparent carrier cache in front of
# the public URLs (observed 2026-11-29/30: a stale /admin HTML for
# hub.maclaw.top that only the operator's China-Telecom path saw, which kept
# failing the two /admin checks across three consecutive deploys even though
# the origin was serving the fresh build). A production host is the true
# "internet" vantage point, so a check that passes there is a local-path
# artifact, not a rollout failure.
#
# Returns 'pass', 'fail:<code-or-detail>', or 'unavailable' (the via host
# could not be reached, so no independent view was obtained).
function Invoke-RemoteSmokeCheck {
    param(
        [string]$PlinkExe,
        [string]$ViaHost,
        [string]$ViaHostKey,
        [string]$UserName,
        [int]$Port,
        [string]$Password,
        [object]$Check,
        [int]$TimeoutSec = 20
    )

    # HTTP methods are case-sensitive on the wire: nginx rejects 'Get'/'Post'
    # (400) but accepts 'GET'/'POST', so normalize before handing to curl.
    $method = if ($Check.PSObject.Properties.Name -contains 'Method') { [string]$Check.Method } else { 'Get' }
    $method = $method.ToUpperInvariant()
    $body = if (($Check.PSObject.Properties.Name -contains 'Body') -and -not [string]::IsNullOrWhiteSpace($Check.Body)) { [string]$Check.Body } else { '' }
    $ctype = if ($Check.PSObject.Properties.Name -contains 'ContentType') { [string]$Check.ContentType } else { 'application/json' }
    $marker = if ($Check.PSObject.Properties.Name -contains 'BodyMarker') { [string]$Check.BodyMarker } else { '' }

    # Single-quoted here-string: every $ / backtick stays literal for the
    # remote bash; only the header line (the check parameters) is injected.
    $header = "url=" + (ConvertTo-ShellSingleQuoted $Check.Url) +
        '; method=' + (ConvertTo-ShellSingleQuoted $method) +
        '; body=' + (ConvertTo-ShellSingleQuoted $body) +
        '; ctype=' + (ConvertTo-ShellSingleQuoted $ctype) +
        '; want=' + (ConvertTo-ShellSingleQuoted ([string]$Check.Want)) +
        '; marker=' + (ConvertTo-ShellSingleQuoted $marker) +
        '; timeout=' + (ConvertTo-ShellSingleQuoted ([string]$TimeoutSec)) + "`n"
    $script = $header + @'
out=$(mktemp /tmp/smoke_XXXXXX)
curlargs=(--silent --show-error --insecure --max-time "$timeout" -o "$out" -w '%{http_code}')
if [ "$method" != "GET" ]; then
  curlargs+=(--request "$method")
  if [ -n "$body" ]; then
    curlargs+=(--header "Content-Type: $ctype" --data "$body")
  fi
fi
code=$(curl "${curlargs[@]}" "$url" 2>/dev/null)
[ -z "$code" ] && code=000
if [ "$code" = "$want" ]; then
  if [ -n "$marker" ] && ! grep -q -- "$marker" "$out" 2>/dev/null; then
    echo "smoke:fail:$code:marker-missing"
  else
    echo "smoke:pass:$code"
  fi
else
  echo "smoke:fail:$code"
fi
rm -f "$out"
'@

    try {
        $connectionArgs = Get-ConnectionArgs -UserName $UserName -HostName $ViaHost -Port $Port -Password $Password -HostKey $ViaHostKey
        $output = Invoke-PlinkScript -PlinkExe $PlinkExe -ConnectionArgs $connectionArgs -ScriptText $script -Label ("remote smoke re-check via {0}" -f $ViaHost) -Capture
    }
    catch {
        return 'unavailable'
    }
    if ($output -match 'smoke:pass:') {
        return 'pass'
    }
    if ($output -match 'smoke:fail:') {
        return ('fail:' + (($output -split 'smoke:fail:')[1]))
    }
    return 'unavailable'
}

function Invoke-PostDeploySmokeCheck {
    param(
        [object[]]$Targets,
        [string]$ExpectedHubCenterProblemReportsScriptSrc,
        [pscustomobject]$ExpectedHubCenterPetStoreAssetSources,
        # 20s rather than 10s: the first /admin render after a restart is a cold
        # template/asset path and was measured at ~6.5s on the slowest host
        # (Ubuntu 18.04), leaving too little headroom for a transient stall.
        [int]$TimeoutSec = 20,
        # Budget for waiting on a freshly restarted service to bind its port.
        # Must exceed hubcenter's HA-op replay (~72s measured), and that replay
        # grows with the op history, so this is deliberately generous.
        [int]$ReadyTimeoutSec = 180
    )

    $failures = @()
    foreach ($target in $Targets) {
        # Wait for the restarted services to actually serve before asserting on
        # them.  Only the last host is usually cold here (the earlier hosts were
        # restarted minutes ago while the remaining uploads ran), so in the
        # common case this costs two quick probes and one real wait.
        $readyUrls = @()
        if ($target.DeployHubCenter) {
            $readyUrls += ("https://{0}/healthz" -f $target.Host)
        }
        if ($target.DeployHub -and -not [string]::IsNullOrWhiteSpace($target.HubPublicUrl)) {
            $readyUrls += ("{0}/healthz" -f $target.HubPublicUrl.TrimEnd('/'))
        }
        if ($readyUrls.Count -gt 0) {
            Write-Host ("  waiting for {0} to be ready..." -f $target.Host) -ForegroundColor DarkGray
            $null = Wait-DeploymentReady -Urls $readyUrls -TimeoutSec $ReadyTimeoutSec
        }

        $checks = @()
        if ($target.DeployHubCenter) {
            $checks += [pscustomobject]@{ Label = 'hubcenter healthz'; Url = ("https://{0}/healthz" -f $target.Host); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hubcenter admin'; Url = ("https://{0}/admin" -f $target.Host); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hubcenter hub action route'; Url = ("https://{0}/api/admin/hubs/registration-policy" -f $target.Host); Method = 'Post'; Body = '{"hub_id":"smoke"}'; Want = 401 }
        }
        if ($target.DeployHub -and -not [string]::IsNullOrWhiteSpace($target.HubPublicUrl)) {
            $checks += [pscustomobject]@{ Label = 'hub healthz'; Url = ("{0}/healthz" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hub admin'; Url = ("{0}/admin" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hub cloud workspace admin page'; Url = ("{0}/admin" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200; BodyMarker = 'tenantCloudWorkspaceSettingsCard' }
            $checks += [pscustomobject]@{ Label = 'hub cloud workspace admin script'; Url = ("{0}/admin/cloud-workspace-tab.js" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200; BodyMarker = 'loadTenantCloudWorkspaceSettings' }
            $checks += [pscustomobject]@{ Label = 'hub cloud workspace settings api'; Url = ("{0}/api/admin/cloud-workspaces/settings" -f $target.HubPublicUrl.TrimEnd('/')); Want = 401 }
            $checks += [pscustomobject]@{ Label = 'hub pet pack v2 guide'; Url = ("{0}/pet-pack-help?lang=zh" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200; BodyMarker = 'native-skeleton' }
            $checks += [pscustomobject]@{ Label = 'hub card store page'; Url = ("{0}/card_store?tenant_id=tenant_default" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hub card store public api'; Url = ("{0}/api/card-store/products?tenant_id=tenant_default" -f $target.HubPublicUrl.TrimEnd('/')); Want = 200 }
            $checks += [pscustomobject]@{ Label = 'hub card store admin api'; Url = ("{0}/api/admin/card-store/config" -f $target.HubPublicUrl.TrimEnd('/')); Want = 401 }
            $edgeWant = if ((Get-DeployEdgeNodesValue) -in @('1', 'on', 'true', 'yes')) { 401 } else { 404 }
            $checks += [pscustomobject]@{ Label = 'hub intranet node route'; Url = ("{0}/api/v1/bots/desktop-node" -f $target.HubPublicUrl.TrimEnd('/')); Want = $edgeWant }
        }

        if ($target.DeployHubCenter) {
            try {
                Assert-HubCenterProblemReportAdminAsset -BaseUrl ("https://{0}" -f $target.Host) -ExpectedScriptSrc $ExpectedHubCenterProblemReportsScriptSrc -TimeoutSec $TimeoutSec
                Write-Host ("  - {0}: hubcenter problem reports admin asset -> OK" -f $target.Host)
            }
            catch {
                Write-Host ("  - {0}: hubcenter problem reports admin asset -> ERROR" -f $target.Host)
                $failures += ("{0}: {1}" -f $target.Host, $_.Exception.Message)
            }
            try {
                Assert-HubCenterPetStoreAdminAssets -BaseUrl ("https://{0}" -f $target.Host) -ExpectedAssetSources $ExpectedHubCenterPetStoreAssetSources -TimeoutSec $TimeoutSec
                Write-Host ("  - {0}: hubcenter Pet Store admin assets -> OK" -f $target.Host)
            }
            catch {
                Write-Host ("  - {0}: hubcenter Pet Store admin assets -> ERROR" -f $target.Host)
                $failures += ("{0}: {1}" -f $target.Host, $_.Exception.Message)
            }
        }

        # Vantage point for re-checks: another production host is a truer
        # "internet" view than the deploy machine's own egress, which can
        # carry a transparent carrier cache in front of these public URLs.
        $viaTarget = $Targets | Where-Object { $_.Host -ne $target.Host } | Select-Object -First 1
        if (-not $viaTarget) { $viaTarget = $target }

        foreach ($check in $checks) {
            $localFailure = $null
            try {
                $method = if ($check.PSObject.Properties.Name -contains 'Method') { $check.Method } else { 'Get' }
                $body = if (($check.PSObject.Properties.Name -contains 'Body') -and -not [string]::IsNullOrWhiteSpace($check.Body)) { $check.Body } else { $null }
                $status = Invoke-UrlStatusCheck -Url $check.Url -Method $method -Body $body -TimeoutSec $TimeoutSec
                if ($status -ne $check.Want) {
                    $localFailure = ("expected {0}, got {1}" -f $check.Want, $status)
                }
                elseif (($check.PSObject.Properties.Name -contains 'BodyMarker') -and -not [string]::IsNullOrWhiteSpace($check.BodyMarker)) {
                    $response = Invoke-WebRequest -Uri $check.Url -UseBasicParsing -TimeoutSec $TimeoutSec
                    if (-not ([string]$response.Content).Contains($check.BodyMarker)) {
                        $localFailure = ("response is missing required marker {0}" -f $check.BodyMarker)
                    }
                }
            }
            catch {
                $localFailure = (($_ | Out-String).Trim())
            }

            if ($null -eq $localFailure) {
                Write-Host ("  - {0}: {1} -> {2}" -f $target.Host, $check.Label, $status)
                continue
            }

            # Local attempt failed. Before failing the rollout, re-run the same
            # check from a production host: only a check that fails there too
            # is a real smoke failure. The deploy machine's own network path can
            # serve cached/stale content for these public URLs (see
            # Invoke-RemoteSmokeCheck), and that must not block a good rollout.
            $remoteResult = Invoke-RemoteSmokeCheck -PlinkExe $plinkExe -ViaHost $viaTarget.Host -ViaHostKey $viaTarget.HostKey -UserName $sshUser -Port $sshPort -Password $password -Check $check -TimeoutSec $TimeoutSec
            if ($remoteResult -eq 'pass') {
                Write-Host ("  - {0}: {1} -> {2}" -f $target.Host, $check.Label, $check.Want)
                Write-Host ("    (local attempt failed: {0}; re-verified from {1} - local network path artifact, rollout not failed)" -f $localFailure, $viaTarget.Host) -ForegroundColor DarkGray
            }
            elseif ($remoteResult -eq 'unavailable') {
                Write-Host ("  - {0}: {1} -> ERROR" -f $target.Host, $check.Label)
                $failures += ("{0}: {1} failed: {2}; remote re-check via {3} unavailable ({4})" -f $target.Host, $check.Label, $localFailure, $viaTarget.Host, $check.Url)
            }
            else {
                Write-Host ("  - {0}: {1} -> ERROR" -f $target.Host, $check.Label)
                $failures += ("{0}: {1} failed locally ({2}) and from {3} ({4})" -f $target.Host, $check.Label, $localFailure, $remoteResult, $check.Url)
            }
        }
    }

    if ($failures.Count -gt 0) {
        throw ("Post-deploy smoke check failed:`n - " + ($failures -join "`n - "))
    }
}
function Invoke-RemotePrecheck {
    param(
        [string]$PlinkExe,
        [string[]]$ConnectionArgs,
        [pscustomobject]$Target
    )

    $mkdirDirs = @($Target.RemoteTmpDir)
    if ($Target.DeployHub) {
        $mkdirDirs += $Target.RemoteHubDir
    }
    if ($Target.DeployHubCenter) {
        $mkdirDirs += $Target.RemoteHubCenterDir
    }
    if ($Target.DeployMaclawSrv) {
        $mkdirDirs += $Target.MaclawSrvDir
    }
    if ($Target.DeployDesktoPD) {
        $mkdirDirs += $Target.DesktoPDDir
    }
    $mkdirArgs = ($mkdirDirs | ForEach-Object { '"{0}"' -f $_ }) -join ' '

    $checks = @(
        'PATH="$PATH:/usr/local/go/bin:/root/go/bin"; export PATH',
        '[ -n "$(command -v sh 2>/dev/null)" ] || { echo "missing:sh"; exit 1; }',
        '[ -n "$(command -v tar 2>/dev/null)" ] || { echo "missing:tar"; exit 1; }',
        '[ -n "$(command -v sha256sum 2>/dev/null)" ] || { echo "missing:sha256sum"; exit 1; }',
        ('mkdir -p {0} >/dev/null 2>&1 || {{ echo "mkdir-failed"; exit 1; }}' -f $mkdirArgs),
        ('[ -w "{0}" ] || {{ echo "not-writable:{0}"; exit 1; }}' -f $Target.RemoteTmpDir)
    )
    if ($Target.DeployHubCenter) {
        $checks += ('[ -w "{0}" ] || {{ echo "not-writable:{0}"; exit 1; }}' -f $Target.RemoteHubCenterDir)
    }
    if ($Target.DeployHub) {
        $checks += ('[ -w "{0}" ] || {{ echo "not-writable:{0}"; exit 1; }}' -f $Target.RemoteHubDir)
        $checks += '(command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1) || { echo "missing:curl-or-wget"; exit 1; }'
    }
    if ($Target.DeployMaclawSrv) {
        $checks += ('[ -w "{0}" ] || {{ echo "not-writable:{0}"; exit 1; }}' -f $Target.MaclawSrvDir)
    }
    if ($Target.DeployDesktoPD) {
        $checks += ('[ -w "{0}" ] || {{ echo "not-writable:{0}"; exit 1; }}' -f $Target.DesktoPDDir)
        $checks += 'command -v docker >/dev/null 2>&1 || { echo "missing:docker"; exit 1; }'
        $checks += 'command -v tar >/dev/null 2>&1 || { echo "missing:tar"; exit 1; }'
    }
    $checks += 'echo "precheck:ok"'
    $command = ($checks -join ' && ')
    # Ship the probe via `plink -m`: this text is full of quotes, $() and {} that
    # do not survive PowerShell's inline native-argument round trip, and a
    # silently mangled precheck would let a broken host slip through the gate.
    $output = Invoke-PlinkScript -PlinkExe $PlinkExe -ConnectionArgs $ConnectionArgs -ScriptText $command -Label ("remote precheck for {0}" -f $Target.Host) -Capture
    if ($output -notmatch 'precheck:ok') {
        throw ("Remote precheck failed on {0}: {1}" -f $Target.Host, $output)
    }
    return $output
}

$rootDir = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$powerShellExe = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
$promptScript = Join-Path $rootDir 'prompt_password.ps1'
$renderScript = Join-Path $rootDir 'deploy\render-hubcenter-ha-configs.ps1'

if (-not (Test-Path (Join-Path $rootDir 'go.mod'))) { throw 'Missing go.mod' }
if (-not (Test-Path (Join-Path $rootDir 'go.sum'))) { throw 'Missing go.sum' }
if (-not (Test-Path (Join-Path $rootDir 'hub\cmd\hub'))) { throw 'Missing hub source.' }
if (-not (Test-Path (Join-Path $rootDir 'hubcenter\cmd\hubcenter'))) { throw 'Missing hubcenter source.' }
if (-not (Test-Path $renderScript)) { throw 'Missing HA config render script.' }

$plinkExe = Require-Tool 'plink.exe'
$pscpExe = Require-Tool 'pscp.exe'
$tarExe = Require-Tool 'tar.exe'

$sshUser = Get-EnvOrDefault 'REMOTE_USER' 'root'
$sshPort = [int](Get-EnvOrDefault 'REMOTE_PORT' '22')
$hubModelBaseUrl = Get-EnvOrDefault 'HUB_MODEL_BASE_URL' 'https://github.com/RapidAI/MaClaw/releases/download/Model_Release'
$hubModelFiles = Get-EnvOrDefault 'HUB_MODEL_FILES' 'Qwen3-Embedding-0.6B-Q8_0.gguf head_mlp_qwen3go_r13f1.json tool_head_ovr_qwen3go_r5.json interrupt_relevance_qwen3go.json sensevoice-small-q8.gguf campplus-cn-common.cmpg omniparser-v2.yolow kokoro-v1_0.koro kokoro_82m_selected_voices_koro_v2.zip ocr-models.zip formulanet-encoder.onnx formulanet-decoder.onnx formulanet-decoder-past.onnx formulanet-tokenizer.json PP-DocLayoutV3.onnx PP-DocLayoutV3.onnx.data unet.onnx'

$brandKey = $Brand.ToLowerInvariant()
$brandBuildTag = ''
$hubBinaryName = 'maclaw-hub'
$hubCenterBinaryName = 'maclaw-hubcenter'
$meetingASRWorkerBinaryName = 'meeting_asr_worker'
if ($brandKey -eq 'tigerclaw') {
    $brandBuildTag = 'oem_qianxin'
    $hubBinaryName = 'tigerclaw-hub'
    $hubCenterBinaryName = 'tigerclaw-hubcenter'
}

$targets = @(
    [pscustomobject]@{
        Name = 'hc-1'
        Host = Get-TargetSetting 'DEPLOY_HOST' 'hc-1' 'hubs.mypapers.top'
        HostKey = Get-EnvOrDefault 'DEPLOY_HOSTKEY_HC1' 'ssh-ed25519 255 SHA256:i4dErlVhnE3VDG7s6lOJ/cg3wfyqf1bgRXSqIddwuog'
        RemoteTmpDir = Get-TargetSetting 'REMOTE_TMP_DIR' 'hc-1' '/tmp/aicoder_deploy'
        RemoteHubDir = Get-TargetSetting 'REMOTE_HUB_DIR' 'hc-1' '/data/soft/hub'
        RemoteHubCenterDir = Get-TargetSetting 'REMOTE_HUBCENTER_DIR' 'hc-1' '/data/soft/hubcenter'
        HubCenterDBPath = './data/codeclaw-hubcenter.db'
        DeployHubCenter = $true
        HubCenterConfig = 'hubcenter-hc-1.yaml'
        DeployHub = $true
        HubConfig = 'hub-mypapers.yaml'
        HubPublicUrl = 'https://hub.mypapers.top'
        # MaClawSrv + desktopd run on this host; both deploy with the hub.
        DeployMaclawSrv = (Get-TargetSetting 'DEPLOY_MACLAWSRV' 'hc-1' '1') -ne '0'
        MaclawSrvDir = Get-TargetSetting 'MACLAWSRV_DIR' 'hc-1' '/data/soft/maclaw_srv'
        MaclawSrvBindAddr = Get-TargetSetting 'MACLAWSRV_BIND_ADDR' 'hc-1' ':18080'
        MaclawSrvPort = Get-TargetSetting 'MACLAWSRV_PORT' 'hc-1' '18080'
        DeployDesktoPD = (Get-TargetSetting 'DEPLOY_DESKTOPD' 'hc-1' '1') -ne '0'
        DesktoPDDir = Get-TargetSetting 'DESKTOPD_DEPLOY_DIR' 'hc-1' '/data/soft/maclaw_desktopd'
        DesktoPDBindAddr = Get-TargetSetting 'DESKTOPD_BIND_ADDR' 'hc-1' '127.0.0.1:18081'
        DesktoPDPort = Get-TargetSetting 'DESKTOPD_PORT' 'hc-1' '18081'
        DesktoPDAdvertiseHost = Get-TargetSetting 'DESKTOPD_ADVERTISE_HOST' 'hc-1' 'maclawsrv.mypapers.top'
    },
    [pscustomobject]@{
        Name = 'hc-2'
        Host = Get-TargetSetting 'DEPLOY_HOST' 'hc-2' 'hubs.maclaw.top'
        HostKey = Get-EnvOrDefault 'DEPLOY_HOSTKEY_HC2' 'ssh-ed25519 255 SHA256:yoyEXbuT2kezyG9Y8cJDZplBMZgaPAN7+sureAkVRVE'
        RemoteTmpDir = Get-TargetSetting 'REMOTE_TMP_DIR' 'hc-2' '/tmp/aicoder_deploy'
        RemoteHubDir = Get-TargetSetting 'REMOTE_HUB_DIR' 'hc-2' '/data/soft/hub'
        RemoteHubCenterDir = Get-TargetSetting 'REMOTE_HUBCENTER_DIR' 'hc-2' '/data/soft/hubcenter'
        HubCenterDBPath = './data/codeclaw-hubcenter.db'
        DeployHubCenter = $true
        HubCenterConfig = 'hubcenter-hc-2.yaml'
        DeployHub = $true
        HubConfig = 'hub-maclaw.yaml'
        HubPublicUrl = 'https://hub.maclaw.top'
        NginxConfigPath = '/etc/nginx/conf.d/maclaw.top.conf'
        NginxHubServerName = 'hub.maclaw.top'
        NginxHubProxyPort = '9399'
        # MaClawSrv + desktopd run on this host; both deploy with the hub.
        DeployMaclawSrv = (Get-TargetSetting 'DEPLOY_MACLAWSRV' 'hc-2' '1') -ne '0'
        MaclawSrvDir = Get-TargetSetting 'MACLAWSRV_DIR' 'hc-2' '/data/soft/maclaw_srv'
        MaclawSrvBindAddr = Get-TargetSetting 'MACLAWSRV_BIND_ADDR' 'hc-2' ':18080'
        MaclawSrvPort = Get-TargetSetting 'MACLAWSRV_PORT' 'hc-2' '18080'
        DeployDesktoPD = (Get-TargetSetting 'DEPLOY_DESKTOPD' 'hc-2' '1') -ne '0'
        DesktoPDDir = Get-TargetSetting 'DESKTOPD_DEPLOY_DIR' 'hc-2' '/data/soft/maclaw_desktopd'
        DesktoPDBindAddr = Get-TargetSetting 'DESKTOPD_BIND_ADDR' 'hc-2' '127.0.0.1:18081'
        DesktoPDPort = Get-TargetSetting 'DESKTOPD_PORT' 'hc-2' '18081'
        DesktoPDAdvertiseHost = Get-TargetSetting 'DESKTOPD_ADVERTISE_HOST' 'hc-2' 'maclawsrv.maclaw.top'
    },
    [pscustomobject]@{
        Name = 'hc-3'
        Host = Get-TargetSetting 'DEPLOY_HOST' 'hc-3' 'hubs2.maclaw.top'
        HostKey = Get-EnvOrDefault 'DEPLOY_HOSTKEY_HC3' 'ssh-ed25519 255 SHA256:e4P6+FeRZk+ERuReXtR+bE95uZCm1v2Ebei97bdJ5s4'
        RemoteTmpDir = Get-TargetSetting 'REMOTE_TMP_DIR' 'hc-3' '/tmp/aicoder_deploy'
        RemoteHubDir = Get-TargetSetting 'REMOTE_HUB_DIR' 'hc-3' '/data/soft/hub'
        RemoteHubCenterDir = Get-TargetSetting 'REMOTE_HUBCENTER_DIR' 'hc-3' '/data/soft/hubcenter'
        HubCenterDBPath = './data/codeclaw-hubcenter.db'
        DeployHubCenter = $true
        HubCenterConfig = 'hubcenter-hc-3.yaml'
        DeployHub = $true
        HubConfig = 'hub2-maclaw.yaml'
        HubPublicUrl = 'https://hub2.maclaw.top'
        # hc-3 has no MaClawSrv/desktopd install today; env overrides can
        # still opt in per host.
        DeployMaclawSrv = (Get-TargetSetting 'DEPLOY_MACLAWSRV' 'hc-3' '0') -ne '0'
        MaclawSrvDir = Get-TargetSetting 'MACLAWSRV_DIR' 'hc-3' '/data/soft/maclaw_srv'
        MaclawSrvBindAddr = Get-TargetSetting 'MACLAWSRV_BIND_ADDR' 'hc-3' ':18080'
        MaclawSrvPort = Get-TargetSetting 'MACLAWSRV_PORT' 'hc-3' '18080'
        DeployDesktoPD = (Get-TargetSetting 'DEPLOY_DESKTOPD' 'hc-3' '0') -ne '0'
        DesktoPDDir = Get-TargetSetting 'DESKTOPD_DEPLOY_DIR' 'hc-3' '/data/soft/maclaw_desktopd'
        DesktoPDBindAddr = Get-TargetSetting 'DESKTOPD_BIND_ADDR' 'hc-3' '127.0.0.1:18081'
        DesktoPDPort = Get-TargetSetting 'DESKTOPD_PORT' 'hc-3' '18081'
        DesktoPDAdvertiseHost = Get-TargetSetting 'DESKTOPD_ADVERTISE_HOST' 'hc-3' 'maclawsrv.maclaw.top'
    }
)

$skipTargetsValue = $SkipTargets
if ([string]::IsNullOrWhiteSpace($skipTargetsValue)) {
    $skipTargetsValue = Get-EnvOrDefault 'DEPLOY_SKIP_TARGETS' ''
}
if (-not [string]::IsNullOrWhiteSpace($skipTargetsValue)) {
    $skipSet = @{}
    $skipTargetsValue -split '[,;\s]+' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) } | ForEach-Object {
        $skipSet[$_.Trim().ToLowerInvariant()] = $true
    }
    $targets = @($targets | Where-Object {
        -not ($skipSet.ContainsKey($_.Name.ToLowerInvariant()) -or
            $skipSet.ContainsKey($_.Host.ToLowerInvariant()) -or
            (-not [string]::IsNullOrWhiteSpace($_.HubPublicUrl) -and $skipSet.ContainsKey(([uri]$_.HubPublicUrl).Host.ToLowerInvariant())))
    })
    if ($targets.Count -eq 0) {
        throw 'DEPLOY_SKIP_TARGETS excluded all deployment targets.'
    }
}

if ($Scope -eq 'hubcenter-only') {
    foreach ($target in $targets) {
        $target.DeployHub = $false
        $target.HubConfig = ''
        $target.HubPublicUrl = ''
    }
}
elseif ($Scope -eq 'hub-only') {
    foreach ($target in $targets) {
        $target.DeployHubCenter = $false
        $target.HubCenterConfig = ''
    }
    if ($CleanHubCenterDB) {
        throw '--clean-hubcenter-db cannot be used with hub-only.'
    }
}

# maclawsrv/desktopd only ride a full deploy; hubcenter-only/hub-only keep
# their narrow meaning. Explicit switches/env opt-outs win over the target
# defaults.
if ($Scope -ne 'full') {
    foreach ($target in $targets) {
        $target.DeployMaclawSrv = $false
        $target.DeployDesktoPD = $false
    }
}
if ($SkipMaclawSrv -or (Get-EnvOrDefault 'DEPLOY_SKIP_MACLAWSRV' '0') -eq '1') {
    foreach ($target in $targets) { $target.DeployMaclawSrv = $false }
}
if ($SkipDesktoPD -or (Get-EnvOrDefault 'DEPLOY_SKIP_DESKTOPD' '0') -eq '1') {
    foreach ($target in $targets) { $target.DeployDesktoPD = $false }
}

$passwordFile = Join-Path $env:TEMP ("deploy_all_password_{0}_{1}.txt" -f (Get-Random), (Get-Random))
$buildBaseRoot = Join-Path $rootDir 'build\deploy-ha'
$runStamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$buildRoot = Join-Path $buildBaseRoot ('run-{0}-{1}' -f $runStamp, $PID)
$stageRoot = Join-Path $buildRoot 'stage'
$renderedDir = Join-Path $rootDir 'deploy\rendered-configs-temp'
$archivePath = Join-Path $buildRoot 'maclaw-deploy.tar.gz'
$remoteScriptPath = Join-Path $buildRoot 'remote_deploy.sh'
$inventoryPath = Join-Path $rootDir 'deploy\hubcenter-ha.inventory.generated.psd1'
$modelStatuses = @()

try {
    $password = Prompt-PasswordIfNeeded -PromptScript $promptScript -PowerShellExe $powerShellExe -HostLabel ("$sshUser@{0}" -f $targets[0].Host) -PasswordFile $passwordFile

    $clusterSecret = Get-EnvOrDefault 'CLUSTER_SECRET' ''
    $secretSource = 'environment'
    if ([string]::IsNullOrWhiteSpace($clusterSecret)) {
        $clusterSecret = Get-ExistingClusterSecret -Path $inventoryPath
        if (-not [string]::IsNullOrWhiteSpace($clusterSecret)) {
            $secretSource = 'existing-inventory'
        }
        else {
            $clusterSecret = New-ClusterSecret
            $secretSource = 'generated'
        }
    }

    Write-Host ''
    Write-DeployStage '[1/9] Deployment topology'
    foreach ($target in $targets) {
        $components = @()
        if ($target.DeployHubCenter) { $components += ("hubcenter[{0}]" -f $target.RemoteHubCenterDir) }
        if ($target.DeployHub) { $components += ("hub[{0}]" -f $target.RemoteHubDir) }
        if ($target.DeployMaclawSrv) { $components += ("maclawsrv[{0}]" -f $target.MaclawSrvDir) }
        if ($target.DeployDesktoPD) { $components += ("desktopd[{0}]" -f $target.DesktoPDDir) }
        if ($components.Count -eq 0) {
            Write-Host ("  - {0}: (nothing selected for this scope)" -f $target.Host)
        }
        else {
            Write-Host ("  - {0}: {1}" -f $target.Host, ($components -join ' + '))
        }
    }
    Write-Host ("  Shared cluster secret: {0}" -f $secretSource)
    Write-Host ''

    Write-DeployStage '[2/9] Running remote prechecks...'
    foreach ($target in $targets) {
        $connectionArgs = Get-ConnectionArgs -UserName $sshUser -HostName $target.Host -Port $sshPort -Password $password -HostKey $target.HostKey
        Write-Host ("  - checking {0}" -f $target.Host)
        [void](Invoke-RemotePrecheck -PlinkExe $plinkExe -ConnectionArgs $connectionArgs -Target $target)
    }

    Write-DeployStage '[3/9] Preparing build workspace...'
    New-CleanDirectory -Path $buildRoot
    New-Item -ItemType Directory -Path $stageRoot -Force | Out-Null
    New-CleanDirectory -Path $renderedDir

    Write-DeployStage '[4/9] Rendering hubcenter/hub configs...'
    Write-InventoryFile -Path $inventoryPath -ClusterSecret $clusterSecret
    & $powerShellExe -NoProfile -ExecutionPolicy Bypass -File $renderScript -InventoryPath $inventoryPath -OutputDir $renderedDir
    if ($LASTEXITCODE -ne 0) {
        throw 'HA config rendering failed.'
    }

    Write-DeployStage '[5/9] Building local Linux binaries and staging deploy assets...'
    $shouldBuildHub = @($targets | Where-Object { $_.DeployHub }).Count -gt 0
    $shouldBuildHubCenter = @($targets | Where-Object { $_.DeployHubCenter }).Count -gt 0
    $shouldBuildMaclawSrv = @($targets | Where-Object { $_.DeployMaclawSrv }).Count -gt 0
    $shouldBuildDesktoPD = @($targets | Where-Object { $_.DeployDesktoPD }).Count -gt 0
    Build-LocalBinaries -SourceRoot $rootDir -OutputRoot $stageRoot -HubBinaryName $hubBinaryName -HubCenterBinaryName $hubCenterBinaryName -MeetingASRWorkerBinaryName $meetingASRWorkerBinaryName -BrandBuildTag $brandBuildTag -BuildHub $shouldBuildHub -BuildHubCenter $shouldBuildHubCenter -BuildMaclawSrv $shouldBuildMaclawSrv -BuildDesktoPD $shouldBuildDesktoPD
    Stage-DeployAssets -SourceRoot $rootDir -StageRoot $stageRoot
    if ($shouldBuildMaclawSrv) {
        Assert-DeployFileExists -Path (Join-Path $stageRoot 'bin\maclawsrv') -Label 'maclawsrv Linux binary'
    }
    if ($shouldBuildDesktoPD) {
        # desktopd/remote_deploy.sh builds maclaw-gui:2 from this context on
        # the Docker host, so the whole image dir (Dockerfile.v2, supervisor,
        # theme/) must ride the archive. __pycache__ is host noise.
        Write-Host '  - staging desktopd image build context...'
        $desktoPDImageSrc = Join-Path $rootDir 'desktopd\image'
        $desktoPDImageDst = Join-Path $stageRoot 'desktopd\image'
        Assert-DeployDirectoryHasFiles -Path $desktoPDImageSrc -Label 'desktopd image build context'
        New-Item -ItemType Directory -Path $desktoPDImageDst -Force | Out-Null
        Get-ChildItem -LiteralPath $desktoPDImageSrc -Recurse -File -Force | ForEach-Object {
            $relative = $_.FullName.Substring($desktoPDImageSrc.Length).TrimStart('\')
            if ($relative -match '(^|\\)__pycache__(\\|$)') { return }
            $destination = Join-Path $desktoPDImageDst $relative
            $destinationParent = Split-Path -Parent $destination
            if (-not [string]::IsNullOrWhiteSpace($destinationParent)) {
                New-Item -ItemType Directory -Path $destinationParent -Force | Out-Null
            }
            Copy-Item -LiteralPath $_.FullName -Destination $destination -Force
        }
        Assert-DeployFileExists -Path (Join-Path $stageRoot 'desktopd\image\Dockerfile.v2') -Label 'desktopd image Dockerfile.v2'
        Assert-DeployFileExists -Path (Join-Path $stageRoot 'desktopd\image\desktop_supervisor.py') -Label 'desktopd image supervisor'
        $desktoPDRemoteScript = Join-Path $rootDir 'desktopd\remote_deploy.sh'
        Assert-DeployFileExists -Path $desktoPDRemoteScript -Label 'desktopd remote deploy script'
        Copy-Item -LiteralPath $desktoPDRemoteScript -Destination (Join-Path $stageRoot 'desktopd\remote_deploy.sh') -Force
        Assert-DeployFileExists -Path (Join-Path $stageRoot 'bin\desktopd') -Label 'desktopd Linux binary'
    }
    $expectedHubCenterProblemReportsScriptSrc = Get-HubCenterProblemReportsScriptSrc -AdminIndexPath (Join-Path $stageRoot 'hubcenter\web\admin\index.html')
    $expectedHubCenterPetStoreAssetSources = Get-HubCenterPetStoreAdminAssetSources -AdminIndexPath (Join-Path $stageRoot 'hubcenter\web\admin\index.html')
    Write-Host ("  - HubCenter problem reports script: {0}" -f $expectedHubCenterProblemReportsScriptSrc)
    Write-Host ("  - HubCenter Pet Store assets: {0}, {1}" -f $expectedHubCenterPetStoreAssetSources.CSS, $expectedHubCenterPetStoreAssetSources.Script)

    Write-DeployStage '[6/9] Creating deploy archive...'
    & $tarExe -czf $archivePath -C $stageRoot .
    if ($LASTEXITCODE -ne 0) {
        throw 'Failed to create deploy archive.'
    }

    Write-DeployStage '[7/9] Writing remote deployment script...'
    Write-RemoteScript -Path $remoteScriptPath

    $targetIndex = 0
    foreach ($target in $targets) {
        $targetIndex++
        $connectionArgs = Get-ConnectionArgs -UserName $sshUser -HostName $target.Host -Port $sshPort -Password $password -HostKey $target.HostKey
        $hubCenterConfigPath = if ($target.DeployHubCenter) { Join-Path $renderedDir $target.HubCenterConfig } else { '' }
        $hubConfigPath = if ($target.DeployHub) { Join-Path $renderedDir $target.HubConfig } else { '' }
        $ensureHubModels = '0'

        if ($target.DeployHubCenter) {
            Assert-DeployFileExists -Path $hubCenterConfigPath -Label ("hubcenter config for {0}" -f $target.Name)
        }
        if ($target.DeployHub) {
            Assert-DeployFileExists -Path $hubConfigPath -Label ("hub config for {0}" -f $target.Name)
        }

        Write-Host ''
        Write-DeployStage ("[8/9][{0}/{1}] Uploading artifacts to {2}..." -f $targetIndex, $targets.Count, $target.Host)
        Invoke-Plink -PlinkExe $plinkExe -ConnectionArgs $connectionArgs -CommandText "mkdir -p $($target.RemoteTmpDir)"
        Invoke-PscpUpload -PscpExe $pscpExe -ConnectionArgs $connectionArgs -LocalPath $archivePath -RemotePath "$($target.RemoteTmpDir)/maclaw-deploy.tar.gz"
        Invoke-PscpUpload -PscpExe $pscpExe -ConnectionArgs $connectionArgs -LocalPath $remoteScriptPath -RemotePath "$($target.RemoteTmpDir)/remote_deploy.sh"
        if ($target.DeployHubCenter) {
            Invoke-PscpUpload -PscpExe $pscpExe -ConnectionArgs $connectionArgs -LocalPath $hubCenterConfigPath -RemotePath "$($target.RemoteTmpDir)/$($target.HubCenterConfig)"
        }
        if ($target.DeployHub) {
            Invoke-PscpUpload -PscpExe $pscpExe -ConnectionArgs $connectionArgs -LocalPath $hubConfigPath -RemotePath "$($target.RemoteTmpDir)/$($target.HubConfig)"
            $remoteModelLock = "$($target.RemoteHubDir)/data/models/.models-downloading"
            $remoteModelDir = "$($target.RemoteHubDir)/data/models"
            $remoteModelFilesList = ($hubModelFiles -split '\s+' | Where-Object { $_ }) -join ' '
            # The model name must stay OUTSIDE the single quotes: a single-quoted
            # '$name' is never expanded by the remote shell, so the probe used to
            # test for a literal file called "$name", always reported "missing",
            # and forced a needless model re-seed (~770 MB) on every deploy.
            $modelStateScript = (
                "missing=0; for name in $remoteModelFilesList; do " +
                "[ -s '$remoteModelDir'/" + '"$name"' + " ] || missing=1; done; " +
                "if [ -f '$remoteModelLock' ]; then echo downloading; " +
                "elif [ `$missing -eq 0 ]; then echo ready; else echo missing; fi"
            )
            $modelState = Invoke-PlinkScript -PlinkExe $plinkExe -ConnectionArgs $connectionArgs -ScriptText $modelStateScript -Label ("hub model state check for {0}" -f $target.Host) -Capture
            if ($modelState -eq 'ready') {
                $modelStatuses += ("{0}: existing models kept in {1}/data/models" -f $target.Host, $target.RemoteHubDir)
            }
            elseif ($modelState -eq 'downloading') {
                $modelStatuses += ("{0}: model download already running in background" -f $target.Host)
            }
            else {
                $ensureHubModels = '1'
                $modelStatuses += ("{0}: model download will be started in background to {1}/data/models" -f $target.Host, $target.RemoteHubDir)
            }
        }

        $deployHubFlag = if ($target.DeployHub) { '1' } else { '0' }
        $deployHubCenterFlag = if ($target.DeployHubCenter) { '1' } else { '0' }
        $cleanHubCenterDBFlag = if ($CleanHubCenterDB) { '1' } else { '0' }
        $envParts = @(
            ("export REMOTE_TMP_DIR={0}" -f (Quote-ShellEnvValue $target.RemoteTmpDir)),
            ("export REMOTE_HUB_DIR={0}" -f (Quote-ShellEnvValue $target.RemoteHubDir)),
            ("export REMOTE_HUBCENTER_DIR={0}" -f (Quote-ShellEnvValue $target.RemoteHubCenterDir)),
            ("export DEPLOY_HUBCENTER={0}" -f (Quote-ShellEnvValue $deployHubCenterFlag)),
            ("export DEPLOY_HUB={0}" -f (Quote-ShellEnvValue $deployHubFlag)),
            ("export CLEAN_HUBCENTER_DB={0}" -f (Quote-ShellEnvValue $cleanHubCenterDBFlag)),
            ("export HUBCENTER_DB_PATH={0}" -f (Quote-ShellEnvValue $target.HubCenterDBPath)),
            ("export ENSURE_HUB_MODELS={0}" -f (Quote-ShellEnvValue $ensureHubModels)),
            ("export HUB_MODEL_BASE_URL={0}" -f (Quote-ShellEnvValue $hubModelBaseUrl)),
            ("export HUB_MODEL_FILES={0}" -f (Quote-ShellEnvValue $hubModelFiles)),
            ("export HUB_BINARY_NAME={0}" -f (Quote-ShellEnvValue $hubBinaryName)),
            ("export HUBCENTER_BINARY_NAME={0}" -f (Quote-ShellEnvValue $hubCenterBinaryName)),
            ("export MEETING_ASR_WORKER_BINARY_NAME={0}" -f (Quote-ShellEnvValue $meetingASRWorkerBinaryName))
        )
        if ($target.DeployHubCenter) {
            $envParts += ("export HUBCENTER_CONFIG_BASENAME={0}" -f (Quote-ShellEnvValue $target.HubCenterConfig))
        }
        if ($target.DeployHub) {
            $envParts += ("export HUB_CONFIG_BASENAME={0}" -f (Quote-ShellEnvValue $target.HubConfig))
        }
        if ($target.DeployMaclawSrv) {
            $envParts += @(
                ('export DEPLOY_MACLAWSRV=1'),
                ("export MACLAWSRV_DIR={0}" -f (Quote-ShellEnvValue $target.MaclawSrvDir)),
                ("export MACLAWSRV_BIND_ADDR={0}" -f (Quote-ShellEnvValue $target.MaclawSrvBindAddr)),
                ("export MACLAWSRV_PORT={0}" -f (Quote-ShellEnvValue $target.MaclawSrvPort))
            )
        }
        if ($target.DeployDesktoPD) {
            $envParts += @(
                ('export DEPLOY_DESKTOPD=1'),
                ("export DESKTOPD_DEPLOY_DIR={0}" -f (Quote-ShellEnvValue $target.DesktoPDDir)),
                ("export DESKTOPD_BIND_ADDR={0}" -f (Quote-ShellEnvValue $target.DesktoPDBindAddr)),
                ("export DESKTOPD_PORT={0}" -f (Quote-ShellEnvValue $target.DesktoPDPort)),
                ("export DESKTOPD_ADVERTISE_HOST={0}" -f (Quote-ShellEnvValue $target.DesktoPDAdvertiseHost))
            )
            # Provider-specific desktopd knobs pass through only when set, so
            # the remote script keeps its own defaults (image tag, build vs
            # pull, proxy wiring) for an unset variable.
            $desktoPDEnvPassthrough = @(
                'DESKTOPD_IMAGE', 'DESKTOPD_SKIP_IMAGE_BUILD', 'DESKTOPD_IMAGE_FROM',
                'DESKTOPD_IMAGE_SOURCE', 'DESKTOPD_IMAGE_PULL_TIMEOUT', 'DESKTOPD_BASE_IMAGE',
                'DESKTOPD_APT_MIRROR', 'DESKTOPD_PROXY', 'DESKTOPD_PROXY_ADDR',
                'DESKTOPD_PROXY_TOKEN', 'DESKTOPD_PROXY_TLS_CERT', 'DESKTOPD_PROXY_TLS_KEY',
                'DESKTOPD_UPSTREAM_PROXY', 'DESKTOPD_UPSTREAM_PROXY_APPLY',
                'DESKTOPD_UPSTREAM_PROXY_NO_PROXY', 'DESKTOPD_DESKTOP_PROXY_URL',
                'DESKTOPD_REDROID_IMAGE_SOURCE', 'DESKTOPD_INTRANET'
            )
            foreach ($envName in $desktoPDEnvPassthrough) {
                $envValue = Get-EnvOrDefault $envName ''
                if (-not [string]::IsNullOrWhiteSpace($envValue)) {
                    $envParts += ("export {0}={1}" -f $envName, (Quote-ShellEnvValue $envValue))
                }
            }
        }

        $remoteCommand = "sed -i 's/\r$//' $($target.RemoteTmpDir)/remote_deploy.sh && chmod +x $($target.RemoteTmpDir)/remote_deploy.sh && {0} && $($target.RemoteTmpDir)/remote_deploy.sh" -f ($envParts -join ' && ')

        Write-DeployStage ("[9/9][{0}/{1}] Deploying uploaded binaries on {2}..." -f $targetIndex, $targets.Count, $target.Host)
        Invoke-Plink -PlinkExe $plinkExe -ConnectionArgs $connectionArgs -CommandText $remoteCommand
        Invoke-RemoteNginxHubProxyFix -PlinkExe $plinkExe -ConnectionArgs $connectionArgs -Target $target
    }

    Write-Host ''
    if ($NoCheck) {
        Write-Host 'Post-deploy smoke check skipped (--no-check).' -ForegroundColor Yellow
    }
    else {
        Write-Host 'Running post-deploy smoke checks...' -ForegroundColor Cyan
        # Give the just-restarted services a moment to finish coming up before
        # the first probe, so the cold-start request is not the one that times out.
        Start-Sleep -Seconds 3
        Invoke-PostDeploySmokeCheck -Targets $targets -ExpectedHubCenterProblemReportsScriptSrc $expectedHubCenterProblemReportsScriptSrc -ExpectedHubCenterPetStoreAssetSources $expectedHubCenterPetStoreAssetSources
    }

    Write-Host 'Deployment completed successfully.' -ForegroundColor Green
    Write-Host ("Total deploy wall time: {0:N1}s" -f $script:DeployTotalWatch.Elapsed.TotalSeconds) -ForegroundColor Green
    Write-Host ("Rendered configs: {0}" -f $renderedDir)
    Write-Host 'Services deployed:'
    foreach ($target in $targets) {
        $components = @()
        if ($target.DeployHubCenter) { $components += 'hubcenter' }
        if ($target.DeployHub) { $components += ("hub {0}" -f $target.HubPublicUrl) }
        if ($target.DeployMaclawSrv) { $components += ("maclawsrv {0}" -f $target.MaclawSrvDir) }
        if ($target.DeployDesktoPD) { $components += ("desktopd {0}" -f $target.DesktoPDDir) }
        Write-Host ("  - {0}: {1}" -f $target.Host, ($components -join ' + '))
    }
    if ($modelStatuses.Count -gt 0) {
        Write-Host 'Hub model status:'
        foreach ($status in $modelStatuses) {
            Write-Host ("  - {0}" -f $status)
        }
        Write-Host 'Model download log path:'
        foreach ($target in $targets | Where-Object { $_.DeployHub }) {
            Write-Host ("  - {0}: {1}/data/logs/model-download.log" -f $target.Host, $target.RemoteHubDir)
        }
    }
    if ($secretSource -eq 'generated') {
        Write-Host ''
        Write-Host 'Generated cluster secret for this rollout:' -ForegroundColor Yellow
        Write-Host $clusterSecret
    }
}
finally {
    if (Test-Path $passwordFile) {
        Remove-Item -LiteralPath $passwordFile -Force -ErrorAction SilentlyContinue
    }
}















