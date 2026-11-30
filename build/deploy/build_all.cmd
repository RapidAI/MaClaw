@echo off
set CGO_ENABLED=0
set GOOS=linux
set GOARCH=amd64
call scripts\goheavy.cmd go build -ldflags "-s -w -X main.serviceVersion=12759 -X main.serviceCommit=ffa587e2-dirty -X main.serviceBuiltAt=2026-11-30T02:30:15Z" -o build\deploy\maclawsrv .\MaClawSrv
if errorlevel 1 exit /b 1
call scripts\goheavy.cmd go build -ldflags "-s -w -X main.serviceVersion=12759 -X main.serviceCommit=ffa587e2-dirty -X main.serviceBuiltAt=2026-11-30T02:30:15Z" -o build\deploy\maclaw-hub .\hub\cmd\hub
if errorlevel 1 exit /b 1
call scripts\goheavy.cmd go build -ldflags "-s -w -X main.serviceVersion=12759 -X main.serviceCommit=ffa587e2-dirty -X main.serviceBuiltAt=2026-11-30T02:30:15Z" -o build\deploy\desktopd .\desktopd\cmd\desktopd
if errorlevel 1 exit /b 1
