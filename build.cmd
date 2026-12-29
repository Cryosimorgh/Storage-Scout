@echo off
setlocal
cd /d "%~dp0"
set "GOCACHE=%~dp0.build\go-cache"
set "GOPATH=%~dp0.build\go-path"
set "GOTMPDIR=%~dp0.build\tmp"
set "TEMP=%GOTMPDIR%"
set "TMP=%GOTMPDIR%"
set "GOTELEMETRY=off"
set "GOTOOLCHAIN=local"
if not exist "%GOCACHE%" mkdir "%GOCACHE%"
if not exist "%GOPATH%" mkdir "%GOPATH%"
if not exist "%GOTMPDIR%" mkdir "%GOTMPDIR%"
go test ./...
if errorlevel 1 exit /b 1
go build -trimpath -ldflags "-s -w -H windowsgui" -o StorageMonitor.exe .
if errorlevel 1 exit /b 1
echo Built %~dp0StorageMonitor.exe
