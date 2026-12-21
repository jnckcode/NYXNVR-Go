# NYX NVR v2.0 (Go) — Windows Vet, Test & Build Helper
$ErrorActionPreference = "Stop"

Set-Location $PSScriptRoot
Write-Host "[1/3] go vet ./..." -ForegroundColor Cyan
go vet ./...

Write-Host "[2/3] go test -v ./..." -ForegroundColor Cyan
go test -v ./...

Write-Host "[3/3] Building bin\nyxnvr.exe..." -ForegroundColor Cyan
New-Item -ItemType Directory -Force -Path bin | Out-Null
go build -trimpath -ldflags="-s -w" -o bin\nyxnvr.exe .\cmd\nyxnvr

$item = Get-Item bin\nyxnvr.exe
Write-Host ("[OK] Built {0} ({1:N2} MB)" -f $item.FullName, ($item.Length / 1MB)) -ForegroundColor Green

