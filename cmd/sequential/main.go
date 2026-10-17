// Command sequential is the benchmark baseline. It runs the same pipeline
// as the coordinator (same DAG scan, cache, workers and linker) but keeps
// exactly one compile request in flight at a time.
package main

import (
	"os"

	"compilerDesignProject/pkg/build"
)

func main() {
	os.Exit(build.Main(
		"sequential",
		"SEQUENTIAL BUILD ENGINE",
		"build_output_sequential",
		os.Args[1:],
		func(cfg *build.Config) {
			cfg.MaxInFlight = 1
		},
	))
}
