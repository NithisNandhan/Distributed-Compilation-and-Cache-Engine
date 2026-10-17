// Command coordinator runs a distributed, cached build.
//
//	go run ./cmd/coordinator -src test_files
//	go run ./cmd/coordinator -src workloads/large -I include,. -slots 6 -v
package main

import (
	"os"

	"compilerDesignProject/pkg/build"
)

func main() {
	os.Exit(build.Main(
		"coordinator",
		"DISTRIBUTED BUILD ENGINE",
		"build_output",
		os.Args[1:],
		nil,
	))
}
