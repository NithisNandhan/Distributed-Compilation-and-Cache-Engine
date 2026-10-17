package build

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"compilerDesignProject/pkg/rpc"
	"compilerDesignProject/pkg/worker"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func requireGCC(t *testing.T) {
	t.Helper()

	if _, err := exec.LookPath("gcc"); err != nil {
		t.Skip("gcc not installed")
	}
}

// project is a small multi-directory C program:
// main.c -> a.c, b.c, c.c; a and b share common/shared.h through
// include/ab.h, so editing shared.h must invalidate exactly a.c and b.c.
var project = map[string]string{
	"common/shared.h": "#define SHARED_BASE 40\n",
	"include/ab.h":    "#include \"common/shared.h\"\nint fa(void);\nint fb(void);\n",
	"include/c.h":     "int fc(void);\n",
	"src/a.c":         "#include \"ab.h\"\nint fa(void) { return SHARED_BASE + 1; }\n",
	"src/b.c":         "#include \"ab.h\"\nint fb(void) { return SHARED_BASE + 2; }\n",
	"src/c.c":         "#include \"c.h\"\nint fc(void) { return 3; }\n",
	"src/main.c": "#include <stdio.h>\n#include \"ab.h\"\n#include \"c.h\"\n" +
		"int main(void) { printf(\"result=%d\\n\", fa() + fb() + fc()); return 0; }\n",
}

func writeProject(t *testing.T) string {
	t.Helper()

	root := t.TempDir()

	for name, content := range project {
		path := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

// tracker records how many compile calls run at the same time across all
// fake workers.
type tracker struct {
	current atomic.Int32
	peak    atomic.Int32
}

func (tr *tracker) enter() {
	n := tr.current.Add(1)

	for {
		p := tr.peak.Load()
		if n <= p || tr.peak.CompareAndSwap(p, n) {
			return
		}
	}
}

func (tr *tracker) leave() { tr.current.Add(-1) }

// localClient calls a worker.Server in-process and can inject failures.
type localClient struct {
	srv       *worker.Server
	down      bool  // Health fails, as for a stopped worker
	failAfter int32 // Compile returns Unavailable after this many calls; <0 never
	toolchain string
	calls     atomic.Int32
	tr        *tracker
}

func (c *localClient) Health(ctx context.Context) (*rpc.HealthResponse, error) {
	if c.down {
		return nil, status.Error(codes.Unavailable, "connection refused")
	}

	res, err := c.srv.Health(ctx, &rpc.HealthRequest{})
	if err == nil && c.toolchain != "" {
		res.Toolchain = c.toolchain
	}

	return res, err
}

func (c *localClient) Compile(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error) {
	n := c.calls.Add(1)

	if c.failAfter >= 0 && n > c.failAfter {
		return nil, status.Error(codes.Unavailable, "worker stopped")
	}

	if c.tr != nil {
		c.tr.enter()
		defer c.tr.leave()
	}

	return c.srv.CompileTask(ctx, req)
}

func (c *localClient) Close() error { return nil }

func newLocal(id string) *localClient {
	return &localClient{srv: worker.NewServer(id, 4), failAfter: -1}
}

func testConfig(t *testing.T, root string, clients map[string]*localClient) Config {
	t.Helper()

	var addrs []string
	for addr := range clients {
		addrs = append(addrs, addr)
	}

	// Map iteration order is random; keep worker order stable.
	if len(addrs) == 2 && addrs[0] > addrs[1] {
		addrs[0], addrs[1] = addrs[1], addrs[0]
	}

	return Config{
		Root:          root,
		IncludeDirs:   []string{"include", "."},
		CompilerFlags: []string{"-O2"},
		Workers:       addrs,
		CacheDir:      filepath.Join(t.TempDir(), "cache"),
		Output:        filepath.Join(t.TempDir(), "app"),
		Log:           io.Discard,
		Dial: func(addr string) (Client, error) {
			return clients[addr], nil
		},
	}
}

func runOutput(t *testing.T, exe string) string {
	t.Helper()

	out, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatalf("running %s: %v", exe, err)
	}

	return strings.TrimSpace(string(out))
}

func mustRun(t *testing.T, cfg Config) *Report {
	t.Helper()

	r, err := Run(cfg)
	if err != nil {
		t.Fatalf("build failed: %v (errors: %v)", err, r.Errors)
	}

	return r
}

func TestColdThenWarmBuild(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)
	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1"), "w2": newLocal("w2")})

	cold := mustRun(t, cfg)

	if cold.Sources != 4 || cold.CacheMisses != 4 || cold.CacheHits != 0 {
		t.Fatalf("cold build: %+v", cold)
	}

	if got := runOutput(t, cfg.Output); got != "result=86" {
		t.Fatalf("executable printed %q, want result=86", got)
	}

	warm := mustRun(t, cfg)

	if warm.CacheHits != 4 || warm.CacheMisses != 0 || !warm.LinkSkipped {
		t.Fatalf("warm build should be all hits with the link skipped: %+v", warm)
	}

	if warm.HitRatio() != 1 {
		t.Fatalf("hit ratio %.2f, want 1", warm.HitRatio())
	}
}

func TestHeaderChangeInvalidatesOnlyDependents(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)
	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1")})

	mustRun(t, cfg)

	// shared.h reaches a.c, b.c and main.c through include/ab.h, but not c.c.
	shared := filepath.Join(root, "common", "shared.h")
	if err := os.WriteFile(shared, []byte("#define SHARED_BASE 100\n"), 0644); err != nil {
		t.Fatal(err)
	}

	r := mustRun(t, cfg)

	if r.CacheMisses != 3 || r.CacheHits != 1 {
		t.Fatalf("expected 3 misses (a, b, main) and 1 hit (c): %+v", r)
	}

	if r.LinkSkipped {
		t.Fatal("link must run after objects changed")
	}

	if got := runOutput(t, cfg.Output); got != "result=206" {
		t.Fatalf("executable printed %q, want result=206", got)
	}
}

func TestCompilerFlagChangeInvalidates(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)
	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1")})

	mustRun(t, cfg)

	cfg.CompilerFlags = []string{"-O0"}

	if r := mustRun(t, cfg); r.CacheMisses != 4 {
		t.Fatalf("changing flags should miss every file: %+v", r)
	}
}

func TestFailoverWhenWorkerDiesMidBuild(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	dying := newLocal("w1")
	dying.failAfter = 1

	cfg := testConfig(t, root, map[string]*localClient{"w1": dying, "w2": newLocal("w2")})
	cfg.SlotsPerWorker = 1

	r := mustRun(t, cfg)

	if r.Retries == 0 {
		t.Fatalf("expected at least one task to be retried: %+v", r)
	}

	if r.Workers[0].Healthy || !r.Workers[1].Healthy {
		t.Fatalf("expected w1 down and w2 up: %+v %+v", r.Workers[0], r.Workers[1])
	}

	if got := runOutput(t, cfg.Output); got != "result=86" {
		t.Fatalf("executable printed %q", got)
	}
}

func TestStoppedWorkerIsSkippedAtStart(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	stopped := newLocal("w2")
	stopped.down = true

	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1"), "w2": stopped})

	r := mustRun(t, cfg)

	if r.Workers[1].Healthy || r.Workers[1].Tasks != 0 || r.Workers[0].Tasks != 4 {
		t.Fatalf("all work should go to w1: %+v %+v", r.Workers[0], r.Workers[1])
	}
}

func TestAllWorkersDown(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	down := newLocal("w1")
	down.down = true

	cfg := testConfig(t, root, map[string]*localClient{"w1": down})

	r, err := Run(cfg)
	if err == nil || r.Success || r.Failed != 4 {
		t.Fatalf("cold build without workers must fail: err=%v report=%+v", err, r)
	}

	// Once the cache is warm the build needs no workers at all.
	cfg.Dial = func(string) (Client, error) { return newLocal("w1"), nil }
	mustRun(t, cfg)

	cfg.Dial = func(string) (Client, error) { return down, nil }

	if r := mustRun(t, cfg); r.CacheHits != 4 {
		t.Fatalf("warm build without workers should be all hits: %+v", r)
	}
}

func TestCompileErrorFailsBuildWithoutRetry(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	bad := filepath.Join(root, "src", "c.c")
	if err := os.WriteFile(bad, []byte("int fc(void) { return 3 }\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1"), "w2": newLocal("w2")})

	r, err := Run(cfg)
	if err == nil || r.Failed != 1 || r.Retries != 0 {
		t.Fatalf("expected one failed file and no retries: err=%v %+v", err, r)
	}

	if !strings.Contains(strings.Join(r.Errors, "\n"), "src/c.c") {
		t.Fatalf("compiler diagnostics should name src/c.c: %v", r.Errors)
	}
}

func TestSequentialModeKeepsOneRequestInFlight(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	tr := &tracker{}
	w1, w2 := newLocal("w1"), newLocal("w2")
	w1.tr, w2.tr = tr, tr

	cfg := testConfig(t, root, map[string]*localClient{"w1": w1, "w2": w2})
	cfg.MaxInFlight = 1
	cfg.SlotsPerWorker = 4

	mustRun(t, cfg)

	if tr.peak.Load() != 1 {
		t.Fatalf("sequential mode ran %d compiles at once", tr.peak.Load())
	}
}

func TestToolchainMismatchIsExcluded(t *testing.T) {
	requireGCC(t)

	root := writeProject(t)

	other := newLocal("w2")
	other.toolchain = "gcc 99.0.0 other-target"

	cfg := testConfig(t, root, map[string]*localClient{"w1": newLocal("w1"), "w2": other})

	r := mustRun(t, cfg)

	if r.Workers[1].Healthy || r.Workers[1].Tasks != 0 {
		t.Fatalf("worker with a different toolchain must not be used: %+v", r.Workers[1])
	}
}

func TestRetryableClassification(t *testing.T) {
	if retry, down := retryable(status.Error(codes.Unavailable, "")); !retry || !down {
		t.Error("Unavailable should retry and mark the worker down")
	}

	if retry, down := retryable(status.Error(codes.DeadlineExceeded, "")); !retry || down {
		t.Error("DeadlineExceeded should retry without marking the worker down")
	}

	if retry, _ := retryable(status.Error(codes.InvalidArgument, "")); retry {
		t.Error("InvalidArgument should not retry")
	}

	if !isCompileError(&compileError{}) || isCompileError(errors.New("x")) {
		t.Error("compile error detection is wrong")
	}
}

// TestGRPCEndToEnd runs real gRPC workers on loopback ports.
func TestGRPCEndToEnd(t *testing.T) {
	requireGCC(t)

	var addrs []string

	for _, id := range []string{"g1", "g2"} {
		lis, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}

		srv := grpc.NewServer()
		rpc.RegisterBuildWorkerServer(srv, worker.NewServer(id, 4))

		go srv.Serve(lis)
		t.Cleanup(srv.Stop)

		addrs = append(addrs, lis.Addr().String())
	}

	root := writeProject(t)

	cfg := Config{
		Root:          root,
		IncludeDirs:   []string{"include", "."},
		CompilerFlags: []string{"-O2"},
		Workers:       addrs,
		CacheDir:      filepath.Join(t.TempDir(), "cache"),
		Output:        filepath.Join(t.TempDir(), "app"),
		Log:           io.Discard,
	}

	r := mustRun(t, cfg)

	if r.Workers[0].Tasks+r.Workers[1].Tasks != 4 {
		t.Fatalf("expected 4 remote compilations: %+v %+v", r.Workers[0], r.Workers[1])
	}

	if got := runOutput(t, cfg.Output); got != "result=86" {
		t.Fatalf("executable printed %q", got)
	}
}
