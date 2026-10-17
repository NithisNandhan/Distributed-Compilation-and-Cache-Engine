DISTRIBUTED COMPILATION AND BUILD CACHE ENGINE
==============================================
Compiler Design Lab - Project A33 - Team 8
Nithis Nandhan E, Sanjith Venkat Manavathi, Aditya Bhatt, Muskan Goyal


WHAT IT DOES
------------
A build tool for C/C++ projects. A coordinator finds every source file,
works out which headers each one depends on, and computes a SHA-256
fingerprint of everything that affects the compiled object. Files whose
fingerprint is already in the local cache are not compiled again. The rest
are sent over gRPC to worker daemons, which compile them with GCC in
parallel and send the object files back. The coordinator caches the new
objects and links everything into one executable.

See flow.txt for a step-by-step walk through one build, and
requirement.txt for what needs to be installed.


PROJECT LAYOUT
--------------
cmd/coordinator/     parallel distributed build (main entry point)
cmd/sequential/      same pipeline with one request in flight (benchmark baseline)
cmd/worker/          worker daemon (gRPC server)
cmd/genworkload/     generates large synthetic C projects for testing
cmd/bench/           runs every benchmark scenario and prints a results table

pkg/build/           the build engine: scan, dispatch, failover, link, report
  engine.go          Run() and all build stages
  client.go          gRPC client, one persistent connection per worker
  cli.go             command-line flags and the console summary
  engine_test.go     end-to-end tests with real GCC and injected failures
pkg/dag/             #include parser and transitive dependency graph
pkg/cache/           SHA-256 fingerprint and on-disk object store
pkg/worker/          worker logic: job limit, safe workspace, GCC call
pkg/linker/          links objects; skips the link when nothing changed
pkg/rpc/             code generated from proto/build_engine.proto
proto/               the gRPC service definition

test_files/          the original two-file demo project (main.c, helper.c)
scripts/run_benchmark.ps1   builds, starts workers, benchmarks, stops workers
results/             benchmark output used in the Review 3 report


QUICK START (Windows PowerShell, from the project folder)
----------------------------------------------------------
1. Build everything:
       go build -o bin/ ./cmd/...

2. Start two workers, each in its own terminal:
       .\bin\worker.exe -port 50051
       .\bin\worker.exe -port 50052

3. Build the demo project:
       .\bin\coordinator.exe
   Run it again: both files are cache hits and the link is skipped.
   Add -v to see dependencies, hashes and per-file timings.

4. Build a large project (201 source files):
       .\bin\genworkload.exe -out workloads/large -modules 200
       .\bin\coordinator.exe -src workloads/large -I include,. -slots 6
       .\build_output.exe                   (prints the checksum)

"go run ./cmd/coordinator" etc. also works instead of the bin\ executables.


COORDINATOR / SEQUENTIAL FLAGS
------------------------------
-src DIR         project root; every .c/.cpp under it is compiled (default test_files)
-I a,b           include directories, relative to -src
-flags "..."     compiler flags (default "-O2")
-ldflags "..."   linker flags, e.g. "-lm"
-workers a,b     worker addresses (default localhost:50051,localhost:50052)
-slots N         requests in flight per worker (default 4)
-attempts N      tries per file for network errors (default 3)
-timeout D       timeout for one compile request (default 2m)
-cache DIR       cache directory (default cache_data)
-out FILE        output executable (default build_output / build_output_sequential)
-report FILE     also write the build report as JSON
-v               verbose per-file log

WORKER FLAGS
------------
-port N          port to listen on (default 50051)
-jobs N          compilations allowed at once (default: number of CPUs)
-id NAME         name shown in coordinator logs (default worker-<port>)
-v               log every task


HOW THE MAIN PIECES WORK
------------------------
Dependency analysis (pkg/dag)
  Reads #include lines. "x.h" is searched next to the including file, then
  in each -I folder; <x.h> only in -I folders - the same order GCC uses. It
  follows includes inside headers too, so a header two levels down is still
  a dependency. Headers not in the project (stdio.h) are ignored. Each file
  is read once per build and shared by all goroutines.

Cache (pkg/cache)
  The key is SHA-256 of: source path and content, every dependency path and
  content (sorted), all compiler flags, and the worker toolchain version.
  Objects are stored as cache_data/<key>.o. Writes go to a temporary file
  that is then renamed, so an entry is either complete or absent.

Workers (pkg/worker)
  Each worker limits itself to -jobs parallel compilations. For every
  request it recreates the project tree in a temporary folder (rejecting
  paths that leave it), runs gcc -c, and returns the object plus GCC's
  output. A Health call reports its name, toolchain and capacity.

Scheduling and failure handling (pkg/build)
  One gRPC connection per worker. All cache misses go into a single queue
  that every worker pulls from, -slots requests at a time, so faster workers
  do more. If a worker stops responding its files are put back in the queue
  for the others. Compiler errors are reported and not retried.

Linking (pkg/linker)
  Remembers a hash of the objects it last linked. If nothing changed and the
  executable exists, linking is skipped.


TESTS
-----
       go test ./...

Covers include parsing, transitive and cyclic includes, GCC search order,
fingerprint sensitivity to every input, atomic and concurrent cache writes,
unsafe path rejection, worker compile success and failure, cold and warm
builds, header-driven invalidation, flag changes, worker failure mid-build,
stopped workers, no workers at all, compile errors, sequential mode, mixed
toolchains, and a full run over real gRPC on loopback. Tests that need gcc
are skipped automatically if it is not installed.


BENCHMARK
---------
       powershell -ExecutionPolicy Bypass -File scripts\run_benchmark.ps1 -Modules 200

Generates a 201-file project, starts two workers (6 jobs each), and runs
each scenario 3 times: plain local GCC, engine sequential, engine parallel
with one and two workers, warm cache, relink only, one file edited, and a
shared header edited. Every executable's output is compared with the plain
GCC build. Results are written to results\bench_<modules>.txt and .json.


KNOWN LIMITATIONS
-----------------
- Workers are trusted: traffic is not encrypted and compiler flags are
  passed through as given. Run it on a private network only.
- Headers must be inside the project root. Headers chosen by macros
  (#include MACRO) are not followed.
- The cache is local to the coordinator and has no size limit yet; delete
  cache_data\ to clear it.
- When the coordinator and the workers share one machine, as in our
  benchmark, they share its CPU cores.
