# Builds the binaries, generates a workload, starts two workers, runs the
# benchmark and stops the workers again.
#
#   powershell -ExecutionPolicy Bypass -File scripts\run_benchmark.ps1 -Modules 200
param(
    [int]$Modules = 200,
    [int]$Kernels = 4,
    [int]$Repeat = 3,
    [int]$JobsPerWorker = 6,
    [int]$Slots = 6,
    [string]$ResultsDir = "results"
)

$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot -Parent)

New-Item -ItemType Directory -Force bin, $ResultsDir | Out-Null

Write-Host "Building binaries..."
go build -o bin/ ./cmd/...
if (-not $?) { exit 1 }

$workload = "workloads/large_$Modules"
.\bin\genworkload.exe -out $workload -modules $Modules -kernels $Kernels

$workers = @()
try {
    foreach ($port in 50051, 50052) {
        $workers += Start-Process -FilePath ".\bin\worker.exe" `
            -ArgumentList "-port", $port, "-jobs", $JobsPerWorker `
            -PassThru -WindowStyle Hidden `
            -RedirectStandardOutput "$ResultsDir\worker_$port.log" `
            -RedirectStandardError "$ResultsDir\worker_$port.err"
    }

    Start-Sleep -Seconds 2

    # Tee-Object writes UTF-16 on PowerShell 5.1, so collect and save as UTF-8.
    $output = .\bin\bench.exe -src $workload -slots $Slots -repeat $Repeat `
        -json "$ResultsDir\bench_$Modules.json" | ForEach-Object { Write-Host $_; $_ }
    $output | Set-Content -Encoding utf8 "$ResultsDir\bench_$Modules.txt"
}
finally {
    $workers | ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
}
