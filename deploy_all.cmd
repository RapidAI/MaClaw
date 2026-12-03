@echo off
setlocal EnableExtensions

set "ROOT_DIR=%~dp0"
set "POWERSHELL=%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe"
set "SCRIPT_PATH=%ROOT_DIR%deploy\deploy_all_ha.ps1"
set "PS_ARGS="

if not exist "%SCRIPT_PATH%" (
  echo [ERROR] Missing deployment script: %SCRIPT_PATH%
  exit /b 1
)

:parse_args
if "%~1"=="" goto run
if /I "%~1"=="-h" goto usage
if /I "%~1"=="--help" goto usage
if /I "%~1"=="/h" goto usage
if /I "%~1"=="/?" goto usage
if /I "%~1"=="hubcenter-only" (
  set "PS_ARGS=%PS_ARGS% -Scope hubcenter-only"
  shift
  goto parse_args
)
if /I "%~1"=="hub-only" (
  set "PS_ARGS=%PS_ARGS% -Scope hub-only"
  shift
  goto parse_args
)
if /I "%~1"=="full" (
  set "PS_ARGS=%PS_ARGS% -Scope full"
  shift
  goto parse_args
)
if /I "%~1"=="--no-check" (
  set "PS_ARGS=%PS_ARGS% -NoCheck"
  shift
  goto parse_args
)
if /I "%~1"=="--clean-hubcenter-db" (
  set "PS_ARGS=%PS_ARGS% -CleanHubCenterDB"
  shift
  goto parse_args
)
if /I "%~1"=="-NoCheck" (
  set "PS_ARGS=%PS_ARGS% -NoCheck"
  shift
  goto parse_args
)
if /I "%~1"=="--brand" (
  if "%~2"=="" (
    echo [ERROR] Missing value for --brand
    exit /b 1
  )
  set "PS_ARGS=%PS_ARGS% -Brand %~2"
  shift
  shift
  goto parse_args
)
if /I "%~1"=="--skip-targets" (
  if "%~2"=="" (
    echo [ERROR] Missing value for --skip-targets
    exit /b 1
  )
  set "PS_ARGS=%PS_ARGS% -SkipTargets %~2"
  shift
  shift
  goto parse_args
)
if /I "%~1"=="--skip-maclawsrv" (
  set "PS_ARGS=%PS_ARGS% -SkipMaclawSrv"
  shift
  goto parse_args
)
if /I "%~1"=="--skip-desktopd" (
  set "PS_ARGS=%PS_ARGS% -SkipDesktoPD"
  shift
  goto parse_args
)
echo [ERROR] Unknown argument: %~1
exit /b 1

:run
set "PAUSE_ON_EXIT="
if not defined REMOTE_PASS (
  set "PAUSE_ON_EXIT=1"
)

rem Intranet node routes exist only when the Hub process has this set.
rem deploy_all writes /data/soft/hub/edge.env and the start scripts load it.
if not defined HUB_EDGE_NODES set "HUB_EDGE_NODES=on"

"%POWERSHELL%" -NoProfile -ExecutionPolicy Bypass -File "%SCRIPT_PATH%" %PS_ARGS%
set "EXIT_CODE=%ERRORLEVEL%"

if defined PAUSE_ON_EXIT (
  echo.
  pause
)

exit /b %EXIT_CODE%

:usage
echo Usage:
echo   deploy_all.cmd [full^|hubcenter-only^|hub-only] [--no-check] [--clean-hubcenter-db] [--brand rapidai^|tigerclaw] [--skip-targets hc-3,hubs2.maclaw.top,hub2.maclaw.top] [--skip-maclawsrv] [--skip-desktopd]
echo.
echo   HUB_EDGE_NODES defaults to on for this deploy. Set HUB_EDGE_NODES=off to leave the intranet node routes unregistered.
echo.
echo   --clean-hubcenter-db  Backup and rebuild remote HubCenter SQLite DB without ha_sync_ops/ha_applied_ops.
echo   --skip-maclawsrv      Skip MaClawSrv on this run (full scope deploys it to hc-1/hc-2 by default).
echo   --skip-desktopd       Skip desktopd on this run (full scope deploys it to hc-1/hc-2 by default).
exit /b 0
