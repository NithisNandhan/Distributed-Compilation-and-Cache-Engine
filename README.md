# Distributed Compilation and Build Cache Engine

**Compiler Design Lab · Project A33 · Team 8**
Nithis Nandhan E · Sanjith Venkat Manavathi · Aditya Bhatt · Muskan Goyal

A build tool for C/C++ projects written in Go. A **coordinator** works out which headers every source file depends on, fingerprints each file with SHA-256 and reuses cached object files when nothing has changed. Files that do need compiling are sent over **gRPC** to **worker daemons**, which run GCC in parallel and send the objects back. The coordinator caches them and links the final executable.

```
 coordinator                                          workers
 ┌────────────┐  MISS  ┌──────────────┐  gRPC   ┌──────────────────┐
 │ 1. Scan    │──────▶│ 2. Shared    │───────▶│ Worker 1 :50051  │
 │ DAG+SHA256 │        │    queue     │───────▶│ Worker 2 :50052  │
 └─────┬──────┘        └──────────────┘         └────────┬─────────┘
       │ lookup                                          │ object bytes
       ▼                                                 ▼
 ┌────────────┐  HIT   ┌──────────────────────────────────────────┐
 │ 3. Linker  │◀──────│ Object cache  cache_data/<hash>.o        │
 └─────┬──────┘        └──────────────────────────────────────────┘
       ▼
  build_output.exe   (link skipped when nothing changed)
```

More detail: [flow.txt](flow.txt) (step-by-step build flow) · [requirement.txt](requirement.txt) (everything to install) · [readme.txt](readme.txt) (plain-text notes).

---

## Contents

1. [Requirements](#1-requirements)
2. [Build the project](#2-build-the-project)
3. [Run the demo (2 files)](#3-run-the-demo-2-files)
4. [Run a large project (201 files)](#4-run-a-large-project-201-files)
5. [Demonstrate each feature](#5-demonstrate-each-feature)
6. [Run the tests](#6-run-the-tests)
7. [Run the benchmark](#7-run-the-benchmark)
8. [Workers on other machines](#8-workers-on-other-machines)
9. [Command reference](#9-command-reference)
10. [Project layout](#10-project-layout)
11. [Troubleshooting](#11-troubleshooting)

---

## 1. Requirements

| Tool | Version | Check with |
|---|---|---|
| Go | 1.26.5 or newer | `go version` |
| GCC | any recent version (tested: MinGW GCC 6.3.0) | `gcc --version` |
| PowerShell | 5.1+ (Windows, for the benchmark script) | `$PSVersionTable.PSVersion` |

Go libraries (gRPC, Protocol Buffers) are downloaded automatically. Full list in [requirement.txt](requirement.txt).

---

## 2. Build the project

Open a terminal in the project folder:

```powershell
cd C:\Users\<you>\OneDrive\Desktop\compilerDesignProject
```

Download dependencies and build every program into `bin\`:

```powershell
go mod download
go build -o bin/ ./cmd/...
```

You now have:

| Program | Purpose |
|---|---|
| `bin\worker.exe` | worker daemon that compiles files |
| `bin\coordinator.exe` | distributed, cached, parallel build |
| `bin\sequential.exe` | same pipeline, one file at a time (baseline) |
| `bin\genworkload.exe` | generates large test projects |
| `bin\bench.exe` | runs the full benchmark |

> On Linux/macOS the commands are the same with `./bin/worker` instead of `.\bin\worker.exe`.

---

## 3. Run the demo (2 files)

You need **three terminals**, all in the project folder.

**Terminal 1 — Worker 1**
```powershell
.\bin\worker.exe -port 50051
```

**Terminal 2 — Worker 2**
```powershell
.\bin\worker.exe -port 50052
```

Each prints a line like:
```
Worker worker-50051 running on port :50051 (toolchain: gcc 6.3.0 mingw32, max jobs: 12)...
```

**Terminal 3 — Coordinator**
```powershell
.\bin\coordinator.exe -v        # first build: both files are CACHE MISS and compiled on the workers
.\bin\coordinator.exe           # second build: 100% CACHE HIT, link skipped
.\build_output.exe              # prints: Result: 60
```

The default project is `test_files\` (`main.c`, `helper.c`, `helper.h`). `-v` shows dependencies, SHA-256 keys, hits/misses and per-file timings.

---

## 4. Run a large project (201 files)

Keep both workers running, then in Terminal 3:

```powershell
# generate 200 modules + main.c with layered headers
.\bin\genworkload.exe -out workloads/large -modules 200

# distributed parallel build
.\bin\coordinator.exe -src workloads/large -I include,. -slots 6 -out large_parallel

# same build, one file at a time, for comparison (fresh cache so nothing is reused)
.\bin\sequential.exe -src workloads/large -I include,. -cache cache_seq -out large_sequential

# both executables print the same checksum
.\large_parallel.exe
.\large_sequential.exe
```

Compare the `[Performance] Total build time` lines at the end of each run.

---

## 5. Demonstrate each feature

Run these in Terminal 3 with both workers running, in order. They work on a copy of the demo project, so `test_files\` is never modified:

```powershell
Remove-Item -Recurse -Force demo, cache_demo -ErrorAction SilentlyContinue
Copy-Item -Recurse test_files demo
.\bin\coordinator.exe -src demo -cache cache_demo     # first build: 2 misses
```

**Cache hit (nothing changed)**
```powershell
.\bin\coordinator.exe -src demo -cache cache_demo
```
→ `Cache-hit ratio: 100.0%`, `link skipped`.

**Source change → only that file recompiles**
```powershell
Add-Content demo\main.c "`n// edit"
.\bin\coordinator.exe -src demo -cache cache_demo -v
```
→ `CACHE MISS main.c`, `helper.c` is still a hit.

**Header change → every file that includes it recompiles**
```powershell
Add-Content demo\helper.h "`n// edit"
.\bin\coordinator.exe -src demo -cache cache_demo -v
```
→ both `main.c` and `helper.c` miss, because both include `helper.h`.

**Compiler flag change → new cache keys**
```powershell
.\bin\coordinator.exe -src demo -cache cache_demo -flags "-O0"
```

**Worker failure → work moves to the other worker**
Stop Worker 2 (press `Ctrl+C` in Terminal 2), then:
```powershell
.\bin\coordinator.exe -src demo -cache cache_failover
```
→ `localhost:50052 unavailable`, all files compiled on Worker 1, `BUILD SUCCEEDED`.

**No workers at all**
Stop Worker 1 as well, then:
```powershell
.\bin\coordinator.exe -src demo -cache cache_demo    # still succeeds: everything is cached
.\bin\coordinator.exe -src demo -cache cache_empty   # fails cleanly: "no healthy workers left"
```

**Compiler error is reported, not retried**
Restart the workers, then:
```powershell
Add-Content demo\helper.c "`nint broken( {"
.\bin\coordinator.exe -src demo -cache cache_demo
```
→ GCC's error message is printed and the build fails with exit code 1.

**Clean up the demo**
```powershell
Remove-Item -Recurse -Force demo, cache_demo, cache_failover, cache_empty -ErrorAction SilentlyContinue
```

**Save a JSON build report**
```powershell
.\bin\coordinator.exe -report build_report.json
Get-Content build_report.json
```

---

## 6. Run the tests

```powershell
go test ./...
```

Verbose, with every test name:

```powershell
go test -v ./pkg/...
```

The suite covers include parsing, transitive and cyclic includes, GCC's header search order, fingerprint changes for every input, atomic and concurrent cache writes, unsafe path rejection on workers, cold and warm builds, header-driven invalidation, worker failure mid-build, stopped workers, compile errors, sequential mode, mixed toolchains, and a full build over real gRPC. Tests that need GCC are skipped if it is not installed.

---

## 7. Run the benchmark

One command builds everything, generates the workload, starts two workers, runs every scenario three times and stops the workers:

```powershell
powershell -ExecutionPolicy Bypass -File scripts\run_benchmark.ps1 -Modules 200
```

Smaller and faster:

```powershell
powershell -ExecutionPolicy Bypass -File scripts\run_benchmark.ps1 -Modules 50 -Repeat 1
```

Results are saved to `results\bench_<modules>.txt` and `results\bench_<modules>.json`. Scenarios measured:

| Scenario | Meaning |
|---|---|
| Local GCC, sequential | plain `gcc -c` file by file, no cache, no workers (baseline) |
| Engine sequential | our pipeline, one request in flight |
| Engine parallel, 1 worker | parallel slots on one worker |
| Engine parallel, 2 workers | the full distributed build |
| Warm cache, no changes | rebuild with nothing edited |
| Warm cache, relink | all objects cached, executable deleted |
| One source edited | typical edit–compile cycle |
| Shared header edited | header included by every module |

Every executable's output is checked against the plain GCC build.

Script options: `-Modules`, `-Kernels` (compile cost per file), `-Repeat`, `-JobsPerWorker`, `-Slots`, `-ResultsDir`.

---

## 8. Workers on other machines

On each worker machine (GCC installed, same version on all):

```powershell
go build -o bin/ ./cmd/worker
.\bin\worker.exe -port 50051 -jobs 8
```

Allow the port through the firewall (Windows, run as administrator):

```powershell
New-NetFirewallRule -DisplayName "Build worker" -Direction Inbound -Protocol TCP -LocalPort 50051 -Action Allow
```

On the coordinator, list the worker addresses:

```powershell
.\bin\coordinator.exe -src workloads/large -I include,. -workers 192.168.1.20:50051,192.168.1.21:50051
```

> Traffic is plain gRPC without encryption. Use this on a trusted LAN only.

---

## 9. Command reference

### coordinator / sequential

| Flag | Default | Meaning |
|---|---|---|
| `-src DIR` | `test_files` | project root; every `.c`/`.cpp` under it is compiled |
| `-I a,b` | none | include folders, relative to `-src` |
| `-flags "..."` | `-O2` | compiler flags |
| `-ldflags "..."` | none | linker flags, e.g. `-lm` |
| `-workers a,b` | `localhost:50051,localhost:50052` | worker addresses |
| `-slots N` | `4` | requests in flight per worker |
| `-attempts N` | `3` | tries per file on network errors |
| `-timeout D` | `2m` | timeout for one compile request |
| `-cache DIR` | `cache_data` | object cache folder |
| `-out FILE` | `build_output` | output executable (`build_output_sequential` for sequential) |
| `-report FILE` | none | write a JSON build report |
| `-v` | off | per-file log |

### worker

| Flag | Default | Meaning |
|---|---|---|
| `-port N` | `50051` | port to listen on |
| `-jobs N` | CPU count | compilations at the same time |
| `-id NAME` | `worker-<port>` | name shown in logs |
| `-v` | off | log every task |

### genworkload

| Flag | Default | Meaning |
|---|---|---|
| `-out DIR` | `workloads/large` | where to write the project (the folder is replaced) |
| `-modules N` | `200` | number of modules, 1–999 |
| `-kernels N` | `4` | code per module (higher = slower to compile) |

Running without building first also works: replace `.\bin\coordinator.exe` with `go run ./cmd/coordinator`, and likewise for the other programs.

---

## 10. Project layout

```
cmd/
  coordinator/      distributed parallel build
  sequential/       one-at-a-time baseline (same engine)
  worker/           worker daemon
  genworkload/      large test project generator
  bench/            benchmark runner
pkg/
  build/            engine: scan, queue, failover, link, report  (+ end-to-end tests)
  dag/              #include parser and transitive dependency graph
  cache/            SHA-256 fingerprint and object store
  worker/           worker logic: job limit, safe workspace, GCC call
  linker/           linking, skipped when nothing changed
  rpc/              generated gRPC code
proto/              build_engine.proto (service definition)
scripts/            run_benchmark.ps1
test_files/         2-file demo project
results/            benchmark output
```

Regenerating the gRPC code after editing `proto/build_engine.proto` (needs `protoc`, `protoc-gen-go`, `protoc-gen-go-grpc`):

```powershell
$env:PATH = "$env:USERPROFILE\go\bin;$env:PATH"
protoc --go_out=. --go-grpc_out=. proto/build_engine.proto
```

---

## 11. Troubleshooting

| Problem | Fix |
|---|---|
| `bind: Only one usage of each socket address` when starting a worker | a worker is already on that port; close it or use another `-port` |
| `unavailable: ... actively refused it` | the worker is not running, or the address/port in `-workers` is wrong |
| `toolchain "..." differs from "..."` | that worker has a different GCC version; install the same version on all workers |
| `no healthy workers left` | start at least one worker; cached files still build without workers |
| `gcc: not found` | add GCC's `bin` folder (e.g. `C:\MinGW\bin`) to `PATH` |
| `running scripts is disabled` | use `powershell -ExecutionPolicy Bypass -File scripts\run_benchmark.ps1` |
| want a completely clean build | `Remove-Item -Recurse -Force cache_data` |
