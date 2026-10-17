package build

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func splitList(s string) []string {
	var out []string

	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}

	return out
}

// CLI holds the command-line options shared by the coordinator and the
// sequential baseline.
type CLI struct {
	Config     Config
	ReportPath string

	workers  *string
	includes *string
	flags    *string
	ldflags  *string
	timeout  *time.Duration
}

// RegisterFlags declares the build flags. defaultOutput differs between the
// parallel and the sequential binaries so their executables do not clash.
func RegisterFlags(fs *flag.FlagSet, defaultOutput string) *CLI {
	c := &CLI{}

	fs.StringVar(&c.Config.Root, "src", "test_files", "project root to build (all .c/.cpp files under it are compiled)")
	fs.StringVar(&c.Config.Output, "out", defaultOutput, "output executable")
	fs.StringVar(&c.Config.CacheDir, "cache", "cache_data", "object cache directory")
	fs.IntVar(&c.Config.SlotsPerWorker, "slots", 4, "concurrent requests per worker")
	fs.IntVar(&c.Config.MaxAttempts, "attempts", 3, "attempts per file before giving up")
	fs.BoolVar(&c.Config.Verbose, "v", false, "log every file (dependencies, hashes, hits, misses, RPC timings)")
	fs.StringVar(&c.ReportPath, "report", "", "write a JSON build report to this file")

	c.workers = fs.String("workers", "localhost:50051,localhost:50052", "comma-separated worker addresses")
	c.includes = fs.String("I", "", "comma-separated include directories, relative to -src")
	c.flags = fs.String("flags", "-O2", "compiler flags, space-separated")
	c.ldflags = fs.String("ldflags", "", "linker flags, space-separated")
	c.timeout = fs.Duration("timeout", 2*time.Minute, "timeout for one compile request")

	return c
}

// Finish copies the parsed list flags into Config.
func (c *CLI) Finish() {
	c.Config.Workers = splitList(*c.workers)
	c.Config.IncludeDirs = splitList(*c.includes)
	c.Config.CompilerFlags = strings.Fields(*c.flags)
	c.Config.LinkFlags = strings.Fields(*c.ldflags)
	c.Config.RPCTimeout = *c.timeout
}

// PrintSummary writes the end-of-build summary in the engine's log style.
func PrintSummary(w io.Writer, title string, r *Report) {
	line := "===================================="

	fmt.Fprintln(w)
	fmt.Fprintln(w, line)
	fmt.Fprintf(w, "[Performance] %s\n", title)
	fmt.Fprintln(w, line)

	fmt.Fprintf(w, "[Performance] Sources: %d  (hits %d, misses %d, failed %d)\n",
		r.Sources, r.CacheHits, r.CacheMisses, r.Failed)
	fmt.Fprintf(w, "[Performance] Cache-hit ratio: %.1f%%\n", r.HitRatio()*100)

	if r.Retries > 0 {
		fmt.Fprintf(w, "[Performance] Tasks retried on another worker: %d\n", r.Retries)
	}

	for _, ws := range r.Workers {
		state := "up"
		if !ws.Healthy {
			state = "down"
		}

		fmt.Fprintf(w, "[Performance] %-18s %-5s tasks %4d  gcc time %6d ms\n",
			ws.Address, state, ws.Tasks, ws.CompileMs)
	}

	fmt.Fprintf(w, "[Performance] Scan + hash:  %9.1f ms\n", r.ScanMs)
	fmt.Fprintf(w, "[Performance] Compilation:  %9.1f ms\n", r.CompileMs)

	if r.LinkSkipped {
		fmt.Fprintf(w, "[Performance] Linking:      %9.1f ms (up to date, skipped)\n", r.LinkMs)
	} else {
		fmt.Fprintf(w, "[Performance] Linking:      %9.1f ms\n", r.LinkMs)
	}

	fmt.Fprintf(w, "[Performance] Total build time: %.1f ms\n", r.TotalMs)

	if r.Success {
		fmt.Fprintln(w, "[Performance] BUILD SUCCEEDED")
	} else {
		fmt.Fprintln(w, "[Performance] BUILD FAILED")
	}
}

// WriteReport saves the report as indented JSON.
func WriteReport(path string, r *Report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0644)
}

// Main runs a build from command-line arguments and returns the exit code.
func Main(name, title, defaultOutput string, args []string, configure func(*Config)) int {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	cli := RegisterFlags(fs, defaultOutput)
	fs.Parse(args)
	cli.Finish()

	if configure != nil {
		configure(&cli.Config)
	}

	line := "===================================="

	fmt.Println()
	fmt.Println(line)
	fmt.Printf("   %s\n", title)
	fmt.Println(line)

	report, err := Run(cli.Config)

	PrintSummary(os.Stdout, title+" COMPLETE", report)

	if cli.ReportPath != "" {
		if werr := WriteReport(cli.ReportPath, report); werr != nil {
			fmt.Fprintf(os.Stderr, "writing report: %v\n", werr)
		}
	}

	if err != nil {
		fmt.Printf("[Coordinator] %v\n", err)
		return 1
	}

	return 0
}
