package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"compilerDesignProject/pkg/cache"
	"compilerDesignProject/pkg/dag"
	"compilerDesignProject/pkg/linker"
	"compilerDesignProject/pkg/rpc"
	"compilerDesignProject/pkg/worker"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Config describes one build.
type Config struct {
	// Root is the project directory. Source and header paths sent to
	// workers and used in cache keys are relative to it.
	Root string
	// Sources lists the files to compile. When empty, every C/C++ source
	// under Root is used.
	Sources []string
	// IncludeDirs are -I directories, relative to Root.
	IncludeDirs   []string
	CompilerFlags []string
	LinkFlags     []string

	// Workers are worker addresses such as "localhost:50051".
	Workers []string
	// SlotsPerWorker is how many compile requests may be in flight on
	// each worker at once.
	SlotsPerWorker int
	// MaxInFlight caps concurrent requests across all workers.
	// 0 means no extra cap; 1 gives a strictly sequential build.
	MaxInFlight int
	// MaxAttempts is how many times a task is tried before it fails.
	MaxAttempts int
	RPCTimeout  time.Duration

	CacheDir string
	Output   string

	Verbose bool
	Log     io.Writer

	// Dial connects to a worker; DialGRPC when nil. Tests replace it.
	Dial func(addr string) (Client, error)
}

// WorkerStats summarises what one worker did during the build.
type WorkerStats struct {
	Address   string `json:"address"`
	ID        string `json:"id"`
	Healthy   bool   `json:"healthy"`
	Tasks     int    `json:"tasks"`
	CompileMs int64  `json:"compile_ms"`
	Note      string `json:"note,omitempty"`
}

// Report is the outcome of a build.
type Report struct {
	Success     bool           `json:"success"`
	Sources     int            `json:"sources"`
	CacheHits   int            `json:"cache_hits"`
	CacheMisses int            `json:"cache_misses"`
	Failed      int            `json:"failed"`
	Retries     int            `json:"retries"`
	Toolchain   string         `json:"toolchain"`
	LinkSkipped bool           `json:"link_skipped"`
	ScanMs      float64        `json:"scan_ms"`
	CompileMs   float64        `json:"compile_ms"`
	LinkMs      float64        `json:"link_ms"`
	TotalMs     float64        `json:"total_ms"`
	Workers     []*WorkerStats `json:"workers"`
	Errors      []string       `json:"errors,omitempty"`
}

// HitRatio is the share of sources served from the cache.
func (r *Report) HitRatio() float64 {
	if r.Sources == 0 {
		return 0
	}

	return float64(r.CacheHits) / float64(r.Sources)
}

type unit struct {
	path    string // path on disk
	rel     string // slash-separated path relative to Root
	hash    string
	object  []byte
	request *rpc.CompileRequest
	err     error
}

type engine struct {
	cfg    Config
	store  *cache.Store
	graph  *dag.Graph
	report *Report

	logMu sync.Mutex
}

func (e *engine) logf(format string, args ...any) {
	e.logMu.Lock()
	defer e.logMu.Unlock()
	fmt.Fprintf(e.cfg.Log, format, args...)
}

func (e *engine) vlogf(format string, args ...any) {
	if e.cfg.Verbose {
		e.logf(format, args...)
	}
}

func (e *engine) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)

	e.logMu.Lock()
	e.report.Errors = append(e.report.Errors, msg)
	e.logMu.Unlock()

	e.logf("%s\n", msg)
}

func ms(d time.Duration) float64 {
	return float64(d.Microseconds()) / 1000
}

var sourceExtensions = map[string]bool{
	".c": true, ".cc": true, ".cpp": true, ".cxx": true, ".c++": true,
}

// DiscoverSources returns every C/C++ source under root, sorted so the
// link order is stable between runs.
func DiscoverSources(root string) ([]string, error) {
	var sources []string

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if !d.IsDir() && sourceExtensions[strings.ToLower(filepath.Ext(path))] {
			sources = append(sources, path)
		}

		return nil
	})

	sort.Strings(sources)

	return sources, err
}

func relPath(root, path string) (string, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return "", err
	}

	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s is outside the project root %s", path, root)
	}

	return filepath.ToSlash(rel), nil
}

func (cfg *Config) setDefaults() {
	if cfg.Root == "" {
		cfg.Root = "."
	}

	if cfg.SlotsPerWorker < 1 {
		cfg.SlotsPerWorker = 4
	}

	if cfg.MaxAttempts < 1 {
		cfg.MaxAttempts = 3
	}

	if cfg.RPCTimeout <= 0 {
		cfg.RPCTimeout = 2 * time.Minute
	}

	if cfg.CacheDir == "" {
		cfg.CacheDir = cache.CacheDir
	}

	if cfg.Output == "" {
		cfg.Output = "build_output"
	}

	if cfg.Log == nil {
		cfg.Log = os.Stdout
	}

	if cfg.Dial == nil {
		cfg.Dial = DialGRPC
	}
}

// Run executes a complete build: dependency scan, fingerprinting, cache
// lookup, distributed compilation of the misses and the final link.
func Run(cfg Config) (*Report, error) {
	cfg.setDefaults()

	start := time.Now()

	includeDirs := make([]string, len(cfg.IncludeDirs))
	for i, dir := range cfg.IncludeDirs {
		includeDirs[i] = filepath.Join(cfg.Root, dir)
	}

	e := &engine{
		cfg:    cfg,
		store:  cache.New(cfg.CacheDir),
		graph:  dag.NewGraph(includeDirs),
		report: &Report{},
	}

	report, err := e.run()

	report.TotalMs = ms(time.Since(start))

	return report, err
}

func (e *engine) run() (*Report, error) {
	cfg := e.cfg

	sources := cfg.Sources
	if len(sources) == 0 {
		var err error

		sources, err = DiscoverSources(cfg.Root)
		if err != nil {
			return e.report, err
		}
	}

	if len(sources) == 0 {
		return e.report, fmt.Errorf("no source files found under %s", cfg.Root)
	}

	e.report.Sources = len(sources)

	e.logf("[Coordinator] Source files: %d\n", len(sources))
	e.logf("[Coordinator] Workers configured: %d\n", len(cfg.Workers))

	clients, toolchain := e.connect()
	defer func() {
		for _, c := range clients {
			if c != nil {
				c.Close()
			}
		}
	}()

	e.report.Toolchain = toolchain
	e.logf("[Coordinator] Toolchain: %s\n", toolchain)

	// Flags sent to workers. -I paths are relative to the project root,
	// which the worker recreates as its working directory.
	flags := append([]string{}, cfg.CompilerFlags...)
	for _, dir := range cfg.IncludeDirs {
		flags = append(flags, "-I"+filepath.ToSlash(dir))
	}

	scanStart := time.Now()
	units := e.scan(sources, flags, toolchain)
	e.report.ScanMs = ms(time.Since(scanStart))

	var misses []int
	for i, u := range units {
		switch {
		case u.err != nil:
			e.report.Failed++
		case u.object != nil:
			e.report.CacheHits++
		default:
			e.report.CacheMisses++
			misses = append(misses, i)
		}
	}

	e.logf(
		"[Cache Engine] %d hits, %d misses (scan %.1f ms)\n",
		e.report.CacheHits,
		e.report.CacheMisses,
		e.report.ScanMs,
	)

	compileStart := time.Now()
	if len(misses) > 0 {
		e.dispatch(units, misses, clients)
	}
	e.report.CompileMs = ms(time.Since(compileStart))

	e.report.Failed = 0
	for _, u := range units {
		if u.err != nil {
			e.report.Failed++
		}
	}

	if e.report.Failed > 0 {
		e.logf("[Coordinator] Build failed: %d of %d files did not compile\n", e.report.Failed, len(units))
		return e.report, fmt.Errorf("%d files failed to compile", e.report.Failed)
	}

	return e.report, e.link(units, toolchain)
}

// connect checks every worker's health concurrently. Workers that do not
// answer, or that run a different toolchain from the first healthy worker,
// are left out so one build never mixes objects from different compilers.
func (e *engine) connect() ([]Client, string) {
	cfg := e.cfg

	clients := make([]Client, len(cfg.Workers))
	health := make([]*rpc.HealthResponse, len(cfg.Workers))
	stats := make([]*WorkerStats, len(cfg.Workers))

	var wg sync.WaitGroup

	for i, addr := range cfg.Workers {
		stats[i] = &WorkerStats{Address: addr}

		wg.Add(1)

		go func(i int, addr string) {
			defer wg.Done()

			client, err := cfg.Dial(addr)
			if err != nil {
				stats[i].Note = err.Error()
				return
			}

			clients[i] = client

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			res, err := client.Health(ctx)
			if err != nil {
				stats[i].Note = status.Convert(err).Message()
				return
			}

			health[i] = res
		}(i, addr)
	}

	wg.Wait()

	toolchain := ""

	for i, res := range health {
		if res == nil {
			continue
		}

		stats[i].ID = res.WorkerId

		if toolchain == "" {
			toolchain = res.Toolchain
		}

		if res.Toolchain != toolchain {
			stats[i].Note = fmt.Sprintf("toolchain %q differs from %q", res.Toolchain, toolchain)
			continue
		}

		stats[i].Healthy = true
	}

	for i, s := range stats {
		if s.Healthy {
			e.logf("[RPC Dispatcher] %s (%s) is healthy\n", s.Address, s.ID)
			continue
		}

		e.logf("[RPC Dispatcher] %s unavailable: %s\n", s.Address, s.Note)

		if clients[i] != nil {
			clients[i].Close()
			clients[i] = nil
		}
	}

	if toolchain == "" {
		// No worker answered. Cached objects can still be linked, so use the
		// local compiler identity, which matches a homogeneous LAN setup.
		toolchain = worker.DetectToolchain("gcc")
	}

	e.report.Workers = stats

	return clients, toolchain
}

// scan resolves dependencies, fingerprints every source and checks the
// cache. It runs on all CPU cores; headers are read once and shared.
func (e *engine) scan(sources []string, flags []string, toolchain string) []*unit {
	units := make([]*unit, len(sources))

	next := make(chan int)

	var wg sync.WaitGroup

	for w := 0; w < runtime.NumCPU(); w++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := range next {
				units[i] = e.scanOne(sources[i], flags, toolchain)
			}
		}()
	}

	for i := range sources {
		next <- i
	}

	close(next)
	wg.Wait()

	return units
}

func (e *engine) scanOne(path string, flags []string, toolchain string) *unit {
	u := &unit{path: path}

	rel, err := relPath(e.cfg.Root, path)
	if err != nil {
		u.err = err
		e.fail("[Coordinator] %v", err)
		return u
	}

	u.rel = rel

	deps, err := e.graph.Dependencies(path)
	if err != nil {
		u.err = err
		e.fail("[DAG Parser] Error processing %s: %v", rel, err)
		return u
	}

	content, err := e.graph.Content(path)
	if err != nil {
		u.err = err
		e.fail("[Coordinator] Error reading %s: %v", rel, err)
		return u
	}

	input := cache.Input{
		Source:        cache.File{Name: rel, Content: content},
		CompilerFlags: flags,
		Toolchain:     toolchain,
	}

	var wireDeps []*rpc.SourceFile
	var depNames []string

	for _, dep := range deps {
		depRel, err := relPath(e.cfg.Root, dep)
		if err != nil {
			u.err = err
			e.fail("[DAG Parser] %s: %v", rel, err)
			return u
		}

		data, err := e.graph.Content(dep)
		if err != nil {
			u.err = err
			e.fail("[Coordinator] Error reading dependency %s: %v", depRel, err)
			return u
		}

		input.Dependencies = append(input.Dependencies, cache.File{Name: depRel, Content: data})
		wireDeps = append(wireDeps, &rpc.SourceFile{Filename: depRel, Content: data})
		depNames = append(depNames, depRel)
	}

	u.hash = cache.Fingerprint(input)

	e.vlogf("[DAG Parser] %s dependencies: %v\n", rel, depNames)
	e.vlogf("[Cache Engine] %s SHA-256: %s\n", rel, u.hash)

	object, found, err := e.store.Get(u.hash)
	if err != nil {
		u.err = err
		e.fail("[Cache Engine] Error reading cache for %s: %v", rel, err)
		return u
	}

	if found {
		u.object = object
		e.vlogf("[Cache Engine] CACHE HIT  %s (%d bytes)\n", rel, len(object))
		return u
	}

	e.vlogf("[Cache Engine] CACHE MISS %s\n", rel)

	u.request = &rpc.CompileRequest{
		TaskId:         rel,
		SourceFilename: rel,
		SourceContent:  content,
		CompilerFlags:  flags,
		Dependencies:   wireDeps,
	}

	return u
}

type task struct {
	index    int
	attempts int
}

var errNoWorkers = errors.New("no healthy workers left")

// retryable reports whether an RPC error is worth trying on another worker.
// Compiler errors are not RPC errors; they come back as Success=false.
func retryable(err error) (retry bool, workerDown bool) {
	st, ok := status.FromError(err)
	if !ok {
		// Not an RPC failure: a compiler error or a local cache problem.
		return false, false
	}

	switch st.Code() {
	case codes.Unavailable:
		return true, true
	case codes.DeadlineExceeded, codes.ResourceExhausted, codes.Aborted, codes.Internal, codes.Unknown:
		return true, false
	default:
		return false, false
	}
}

// dispatch sends the cache misses to the workers. Every worker gets
// SlotsPerWorker goroutines that pull from one shared queue, so a faster
// worker naturally takes more tasks (work sharing instead of fixed
// round-robin). If a worker goes down its in-flight tasks are put back on
// the queue and finished by the remaining workers.
func (e *engine) dispatch(units []*unit, misses []int, clients []Client) {
	cfg := e.cfg

	queue := make(chan *task, len(misses))

	var (
		mu      sync.Mutex
		alive   int
		pending sync.WaitGroup
	)

	for _, c := range clients {
		if c != nil {
			alive++
		}
	}

	finish := func(t *task, err error) {
		if err != nil {
			units[t.index].err = err
		}

		pending.Done()
	}

	// requeue puts a task back unless no worker is left to take it.
	requeue := func(t *task, cause error) {
		mu.Lock()
		defer mu.Unlock()

		if alive == 0 || t.attempts >= cfg.MaxAttempts {
			finish(t, cause)
			return
		}

		e.report.Retries++
		queue <- t
	}

	markDown := func(stats *WorkerStats, cause error) {
		mu.Lock()
		defer mu.Unlock()

		if !stats.Healthy {
			return
		}

		stats.Healthy = false
		stats.Note = status.Convert(cause).Message()
		alive--

		e.logf("[RPC Dispatcher] %s went down: %s\n", stats.Address, stats.Note)

		if alive > 0 {
			return
		}

		// Nobody is left to drain the queue: fail what is still waiting.
		for {
			select {
			case t := <-queue:
				finish(t, fmt.Errorf("%w (last error: %v)", errNoWorkers, cause))
			default:
				return
			}
		}
	}

	var inFlight chan struct{}
	if cfg.MaxInFlight > 0 {
		inFlight = make(chan struct{}, cfg.MaxInFlight)
	}

	pending.Add(len(misses))

	if alive == 0 {
		for _, i := range misses {
			e.fail("[RPC Dispatcher] Cannot compile %s: %v", units[i].rel, errNoWorkers)
			finish(&task{index: i}, errNoWorkers)
		}

		return
	}

	for _, i := range misses {
		queue <- &task{index: i}
	}

	var loops sync.WaitGroup

	for w, client := range clients {
		if client == nil {
			continue
		}

		stats := e.report.Workers[w]

		for s := 0; s < cfg.SlotsPerWorker; s++ {
			loops.Add(1)

			go func(client Client, stats *WorkerStats) {
				defer loops.Done()

				for t := range queue {
					mu.Lock()
					healthy := stats.Healthy
					mu.Unlock()

					if !healthy {
						requeue(t, errNoWorkers)
						return
					}

					if inFlight != nil {
						inFlight <- struct{}{}
					}

					t.attempts++
					err := e.compileOne(client, stats, units[t.index])

					if inFlight != nil {
						<-inFlight
					}

					if err == nil {
						finish(t, nil)
						continue
					}

					retry, down := retryable(err)

					if down {
						markDown(stats, err)
					}

					if retry {
						e.logf(
							"[RPC Dispatcher] %s failed on %s, retrying: %s\n",
							units[t.index].rel,
							stats.Address,
							status.Convert(err).Message(),
						)
						requeue(t, err)
					} else {
						finish(t, err)
					}

					if down {
						return
					}
				}
			}(client, stats)
		}
	}

	pending.Wait()
	close(queue)
	loops.Wait()

	for _, i := range misses {
		if err := units[i].err; err != nil && !isCompileError(err) {
			e.fail("[Coordinator] Build failed for %s: %v", units[i].rel, err)
		}
	}
}

type compileError struct {
	stderr string
}

func (c *compileError) Error() string {
	return "compilation failed:\n" + c.stderr
}

func isCompileError(err error) bool {
	var ce *compileError
	return errors.As(err, &ce)
}

func (e *engine) compileOne(client Client, stats *WorkerStats, u *unit) error {
	ctx, cancel := context.WithTimeout(context.Background(), e.cfg.RPCTimeout)
	defer cancel()

	e.vlogf("[RPC Dispatcher] Sending %s to %s\n", u.rel, stats.Address)

	rpcStart := time.Now()
	res, err := client.Compile(ctx, u.request)
	rpcTime := time.Since(rpcStart)

	if err != nil {
		return err
	}

	if !res.Success {
		e.fail("[Worker Stderr] %s on %s:\n%s", u.rel, stats.Address, strings.TrimSpace(res.Stderr))
		return &compileError{stderr: res.Stderr}
	}

	if err := e.store.Put(u.hash, res.ObjectData); err != nil {
		return fmt.Errorf("storing %s in cache: %w", u.rel, err)
	}

	u.object = res.ObjectData

	e.logMu.Lock()
	stats.Tasks++
	stats.CompileMs += res.CompileMs
	e.logMu.Unlock()

	e.vlogf(
		"[Performance] %s compiled on %s in %v (gcc %d ms, %d bytes)\n",
		u.rel,
		stats.Address,
		rpcTime.Round(time.Millisecond),
		res.CompileMs,
		len(res.ObjectData),
	)

	return nil
}

func (e *engine) link(units []*unit, toolchain string) error {
	objects := make([][]byte, len(units))

	compiler := "gcc"

	h := sha256.New()
	fmt.Fprintf(h, "%s\x00", toolchain)

	for i, u := range units {
		objects[i] = u.object
		fmt.Fprintf(h, "%s\x00", u.hash)

		if worker.CompilerFor(u.rel) == "g++" {
			compiler = "g++"
		}
	}

	for _, flag := range e.cfg.LinkFlags {
		fmt.Fprintf(h, "L%s\x00", flag)
	}

	key := hex.EncodeToString(h.Sum(nil))

	linkStart := time.Now()

	skipped, err := linker.LinkWithOptions(objects, e.cfg.Output, linker.Options{
		Compiler: compiler,
		Flags:    e.cfg.LinkFlags,
		Key:      key,
	})

	e.report.LinkMs = ms(time.Since(linkStart))
	e.report.LinkSkipped = skipped

	if err != nil {
		e.fail("[Linker] Linking failed: %v", err)
		return err
	}

	if skipped {
		e.logf("[Linker] %s is up to date, link skipped\n", e.cfg.Output)
	} else {
		e.logf("[Linker] Executable created: %s (%.1f ms)\n", e.cfg.Output, e.report.LinkMs)
	}

	e.report.Success = true

	return nil
}
