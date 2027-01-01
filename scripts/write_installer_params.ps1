param(
    [string]$Root = (Split-Path $PSScriptRoot -Parent),
    [string]$AppName = '',
    [string]$Version = '',
    [string]$OutputDir = ''
)
$ErrorActionPreference = 'Stop'
$cfg = Get-Content (Join-Path $Root 'wails.json') -Raw | ConvertFrom-Json
$AppName = if ($AppName) { $AppName } else { [string]$cfg.name }
$OutputDir = if ($OutputDir) { $OutputDir } else { Join-Path $Root 'dist' }
$Version = if ($Version) { $Version } else { "$($cfg.info.productVersion).$([int](Get-Content (Join-Path $Root 'build_number')) )" }
$ProductName = $cfg.info.productName
$CompanyName = $cfg.info.companyName
$Copyright = $cfg.info.copyright
$lines = @(
    "!define INFO_PROJECTNAME `"$AppName`""
    "!define PRODUCT_EXECUTABLE `"$AppName.exe`""
    "!define INFO_PRODUCTNAME `"$ProductName`""
    "!define INFO_COMPANYNAME `"$CompanyName`""
    "!define INFO_COPYRIGHT `"$Copyright`""
    "!define INFO_PRODUCTVERSION `"$Version`""
    "!define ARG_WAILS_AMD64_BINARY `"$OutputDir\$AppName`_amd64.exe`""
    "!define ARG_WAILS_ARM64_BINARY `"$OutputDir\$AppName`_arm64.exe`""
    "!define ARG_MACLAWCLI_AMD64_BINARY `"$OutputDir\maclaw-cli`_amd64.exe`""
    "!define ARG_MACLAWCLI_ARM64_BINARY `"$OutputDir\maclaw-cli`_arm64.exe`""
    "!define ARG_ACPBRIDGE_AMD64_BINARY `"$OutputDir\maclaw-acp-bridge`_amd64.exe`""
    "!define ARG_ACPBRIDGE_ARM64_BINARY `"$OutputDir\maclaw-acp-bridge`_arm64.exe`""
    "!define ARG_GEMINIACP_AMD64_BINARY `"$OutputDir\gemini-desktop-acp`_amd64.exe`""
    "!define ARG_GEMINIACP_ARM64_BINARY `"$OutputDir\gemini-desktop-acp`_arm64.exe`""
    "!define ARG_RDPD_AMD64_BINARY `"$OutputDir\maclaw-rdpd`_amd64.exe`""
    "!define ARG_RDPD_ARM64_BINARY `"$OutputDir\maclaw-rdpd`_arm64.exe`""
    "!define ARG_PARSEC_VDD_INSTALLER `"$(Join-Path $Root 'build\windows\installer\third_party\parsec-vdd-0.45.0.0.exe')`""
)
# The ARM64 MaClaw binary needs an aarch64 CGO toolchain, so a build on an x86 host cannot produce it.
# The installer then skips the ARM64 payload instead of failing on the missing file.
if (-not (Test-Path (Join-Path $OutputDir "$AppName`_arm64.exe"))) {
    $lines += '!define BUILD_SKIP_ARM64_GUI'
}
$out = Join-Path $Root 'build\windows\installer\build_params.nsh.tmp'
[IO.File]::WriteAllText($out, ($lines -join [Environment]::NewLine), [Text.UTF8Encoding]::new($false))
