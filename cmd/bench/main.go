// Command bench measures the build engine on a generated workload.
//
// Workers must already be running (see scripts/run_benchmark.ps1). For each
// scenario the median of -repeat runs is reported. Every cold build uses a
// fresh, empty cache directory.
//
//	go run ./cmd/bench -src workloads/large -workers localhost:50051,localhost:50052
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"compilerDesignProject/pkg/build"
)

type result struct {
	Scenario  string    `json:"scenario"`
	Runs      []float64 `json:"runs_ms"`
	MedianMs  float64   `json:"median_ms"`
	Hits      int       `json:"cache_hits"`
	Misses    int       `json:"cache_misses"`
	Retries   int       `json:"retries"`
	LinkSkip  bool      `json:"link_skipped"`
	Output    string    `json:"program_output"`
	Reduction float64   `json:"reduction_vs_baseline_pct"`
}

func median(values []float64) float64 {
	sorted := append([]float64{}, values...)
	sort.Float64s(sorted)

	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}

	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func runExe(path string) string {
	out, err := exec.Command(path).Output()
	if err != nil {
		return "error: " + err.Error()
	}

	return strings.TrimSpace(string(out))
}

// localBuild is the traditional baseline: gcc -c on one file at a time on
// this machine, then one link. No cache, no workers.
func localBuild(root string, includes, flags []string, output string) (float64, error) {
	start := time.Now()

	sources, err := build.DiscoverSources(root)
	if err != nil {
		return 0, err
	}

	objDir, err := os.MkdirTemp("", "bench-local-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(objDir)

	var objects []string

	for i, src := range sources {
		obj := filepath.Join(objDir, fmt.Sprintf("%d.o", i))

		args := []string{"-c"}
		args = append(args, flags...)

		for _, dir := range includes {
			args = append(args, "-I"+filepath.Join(root, dir))
		}

		args = append(args, src, "-o", obj)

		if out, err := exec.Command("gcc", args...).CombinedOutput(); err != nil {
			return 0, fmt.Errorf("%s: %v\n%s", src, err, out)
		}

		objects = append(objects, obj)
	}

	if out, err := exec.Command("gcc", append(objects, "-o", output)...).CombinedOutput(); err != nil {
		return 0, fmt.Errorf("link: %v\n%s", err, out)
	}

	return float64(time.Since(start).Microseconds()) / 1000, nil
}

func touch(path, line string) (restore func(), err error) {
	original, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if err := os.WriteFile(path, append(append([]byte{}, original...), []byte(line)...), 0644); err != nil {
		return nil, err
	}

	return func() { os.WriteFile(path, original, 0644) }, nil
}

func main() {
	src := flag.String("src", "workloads/large", "generated workload root")
	workers := flag.String("workers", "localhost:50051,localhost:50052", "worker addresses")
	includes := flag.String("I", "include,.", "include directories relative to -src")
	flagsStr := flag.String("flags", "-O2", "compiler flags")
	slots := flag.Int("slots", 6, "concurrent requests per worker")
	repeat := flag.Int("repeat", 3, "runs per scenario (median is reported)")
	outJSON := flag.String("json", "", "write results as JSON")
	work := flag.String("work", "", "scratch directory for caches and executables (default: temp)")
	flag.Parse()

	scratch := *work
	if scratch == "" {
		var err error

		scratch, err = os.MkdirTemp("", "bench-*")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(scratch)
	}

	includeDirs := strings.Split(*includes, ",")
	flags := strings.Fields(*flagsStr)
	workerList := strings.Split(*workers, ",")

	cfgFor := func(name string, ws []string, inFlight int, cacheDir string) build.Config {
		return build.Config{
			Root:           *src,
			IncludeDirs:    includeDirs,
			CompilerFlags:  flags,
			Workers:        ws,
			SlotsPerWorker: *slots,
			MaxInFlight:    inFlight,
			CacheDir:       cacheDir,
			Output:         filepath.Join(scratch, name),
			Log:            io.Discard,
		}
	}

	var results []*result
	runIndex := 0

	freshCache := func() string {
		runIndex++
		return filepath.Join(scratch, fmt.Sprintf("cache-%d", runIndex))
	}

	engineScenario := func(name string, prepare func() (build.Config, func())) *result {
		r := &result{Scenario: name}

		for i := 0; i < *repeat; i++ {
			cfg, cleanup := prepare()

			report, err := build.Run(cfg)
			if cleanup != nil {
				cleanup()
			}

			if err != nil {
				fmt.Fprintf(os.Stderr, "%s failed: %v %v\n", name, err, report.Errors)
				os.Exit(1)
			}

			r.Runs = append(r.Runs, report.TotalMs)
			r.Hits, r.Misses, r.Retries, r.LinkSkip = report.CacheHits, report.CacheMisses, report.Retries, report.LinkSkipped
			r.Output = runExe(cfg.Output)
		}

		r.MedianMs = median(r.Runs)
		fmt.Printf("  %-42s median %9.1f ms  runs %v\n", name, r.MedianMs, r.Runs)

		return r
	}

	sources, err := build.DiscoverSources(*src)
	if err != nil || len(sources) == 0 {
		fmt.Fprintf(os.Stderr, "no sources under %s: %v\n", *src, err)
		os.Exit(1)
	}

	fmt.Printf("Workload: %s (%d source files), %d workers, %d slots each, %d runs per scenario\n",
		*src, len(sources), len(workerList), *slots, *repeat)

	// 1. Traditional local sequential build.
	baseline := &result{Scenario: "Local GCC, sequential (baseline)"}
	baseExe := filepath.Join(scratch, "local_baseline")

	for i := 0; i < *repeat; i++ {
		t, err := localBuild(*src, includeDirs, flags, baseExe)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}

		baseline.Runs = append(baseline.Runs, t)
	}

	baseline.MedianMs = median(baseline.Runs)
	baseline.Misses = len(sources)
	baseline.Output = runExe(baseExe)
	results = append(results, baseline)
	fmt.Printf("  %-42s median %9.1f ms  runs %v\n", baseline.Scenario, baseline.MedianMs, baseline.Runs)

	// 2. Engine, one request in flight (the Review 2 sequential baseline).
	results = append(results, engineScenario("Engine sequential, cold cache", func() (build.Config, func()) {
		return cfgFor("seq", workerList, 1, freshCache()), nil
	}))

	// 3. Engine, one worker, parallel slots.
	results = append(results, engineScenario("Engine parallel, 1 worker, cold cache", func() (build.Config, func()) {
		return cfgFor("par1", workerList[:1], 0, freshCache()), nil
	}))

	// 4. Engine, all workers.
	results = append(results, engineScenario("Engine parallel, all workers, cold cache", func() (build.Config, func()) {
		return cfgFor("par", workerList, 0, freshCache()), nil
	}))

	// Warm a shared cache for the incremental scenarios.
	warmCache := freshCache()
	if _, err := build.Run(cfgFor("warm", workerList, 0, warmCache)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// 5. Nothing changed, executable present: all hits, link skipped.
	results = append(results, engineScenario("Warm cache, no changes", func() (build.Config, func()) {
		return cfgFor("warm", workerList, 0, warmCache), nil
	}))

	// 6. Nothing changed but the executable was deleted: all hits + link.
	results = append(results, engineScenario("Warm cache, executable removed (relink)", func() (build.Config, func()) {
		cfg := cfgFor("relink", workerList, 0, warmCache)
		os.Remove(cfg.Output)
		os.Remove(cfg.Output + ".exe")
		return cfg, nil
	}))

	// 7. One source file edited.
	editCounter := 0
	results = append(results, engineScenario("One source file edited", func() (build.Config, func()) {
		editCounter++
		restore, err := touch(filepath.Join(*src, "src", "mod_000.c"), fmt.Sprintf("\n/* edit %d */\n", editCounter))
		if err != nil {
			panic(err)
		}
		return cfgFor("warm", workerList, 0, warmCache), restore
	}))

	// 8. A widely shared header edited: every module that includes it misses.
	results = append(results, engineScenario("Shared header (common/util.h) edited", func() (build.Config, func()) {
		editCounter++
		restore, err := touch(filepath.Join(*src, "common", "util.h"), fmt.Sprintf("\n/* edit %d */\n", editCounter))
		if err != nil {
			panic(err)
		}
		return cfgFor("warm", workerList, 0, warmCache), restore
	}))

	for _, r := range results {
		r.Reduction = (1 - r.MedianMs/baseline.MedianMs) * 100
	}

	seq := results[1].MedianMs

	fmt.Println()
	fmt.Println("| Scenario | Median (ms) | Hits | Misses | vs local baseline | Speed-up |")
	fmt.Println("|---|---:|---:|---:|---:|---:|")

	for _, r := range results {
		fmt.Printf("| %s | %.1f | %d | %d | %.1f%% | %.2fx |\n",
			r.Scenario, r.MedianMs, r.Hits, r.Misses, r.Reduction, baseline.MedianMs/r.MedianMs)
	}

	par := results[3].MedianMs

	fmt.Println()
	fmt.Printf("Engine parallel vs engine sequential (Review 2 metric): %.1f%% reduction, %.2fx speed-up\n",
		(1-par/seq)*100, seq/par)

	consistent := true
	for _, r := range results {
		if r.Output != baseline.Output {
			consistent = false
			fmt.Printf("OUTPUT MISMATCH in %q: %q vs baseline %q\n", r.Scenario, r.Output, baseline.Output)
		}
	}

	if consistent {
		fmt.Printf("All executables print the same output as the local build: %s\n", baseline.Output)
	}

	if *outJSON != "" {
		data, _ := json.MarshalIndent(map[string]any{
			"workload":                             *src,
			"sources":                              len(sources),
			"workers":                              workerList,
			"slots":                                *slots,
			"repeat":                               *repeat,
			"results":                              results,
			"parallel_vs_sequential_reduction_pct": (1 - par/seq) * 100,
			"outputs_consistent":                   consistent,
		}, "", "  ")

		os.WriteFile(*outJSON, data, 0644)
	}

	if !consistent {
		os.Exit(1)
	}
}
