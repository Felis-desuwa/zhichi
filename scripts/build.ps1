﻿# 编译全部程序到 bin\：Windows 被控端、测试工具、Windows/Linux 两版服务端。
#   powershell -ExecutionPolicy Bypass -File scripts\build.ps1
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    $local = Get-ChildItem "$env:USERPROFILE\sdk" -Directory -Filter 'go*' -ErrorAction SilentlyContinue | Sort-Object Name | Select-Object -Last 1
    if ($local) { $env:PATH = "$($local.FullName)\bin;$env:PATH" } else { Write-Error '没找到 Go，请先安装：https://go.dev/dl/'; exit 1 }
}

function Invoke-Step($name, [scriptblock]$cmd) {
    & $cmd
    if ($LASTEXITCODE -ne 0) { Write-Host "失败：$name" -ForegroundColor Red; exit 1 }
}

New-Item -ItemType Directory -Force bin | Out-Null
Invoke-Step 'go vet' { go vet ./... }
Invoke-Step 'Windows 版' { go build -trimpath -o bin\ ./cmd/... }
$env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
Invoke-Step 'Linux 服务端' { go build -trimpath -ldflags '-s -w' -o bin\zhichi-server-linux-amd64 ./cmd/zhichi-server }
Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
Copy-Item deploy\install-server.sh bin\ -Force

Write-Host '编译完成：'
Get-ChildItem bin | Select-Object Name, @{n='MB';e={[math]::Round($_.Length/1MB,1)}} | Format-Table -AutoSize
