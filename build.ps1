$ErrorActionPreference = 'Stop'
$projectDirectory = $PSScriptRoot
$env:GOCACHE = Join-Path $projectDirectory '.build\go-cache'
$env:GOPATH = Join-Path $projectDirectory '.build\go-path'
$env:GOTMPDIR = Join-Path $projectDirectory '.build\tmp'
$env:TEMP = $env:GOTMPDIR
$env:TMP = $env:GOTMPDIR
$env:GOTELEMETRY = 'off'
$env:GOTOOLCHAIN = 'local'
New-Item -ItemType Directory -Force -Path $env:GOCACHE,$env:GOPATH,$env:GOTMPDIR | Out-Null
Push-Location -LiteralPath $projectDirectory
try {
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw 'Tests failed' }
    go build -trimpath -ldflags '-s -w -H windowsgui' -o StorageMonitor.exe .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
    Write-Host "Built $projectDirectory\StorageMonitor.exe"
} finally {
    Pop-Location
}
