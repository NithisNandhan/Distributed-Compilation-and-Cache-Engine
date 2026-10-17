// Command genworkload writes a synthetic multi-file C project used for
// large-scale testing and benchmarking. The output is deterministic, so the
// same flags always give byte-identical files.
//
// Layout (N = -modules):
//
//	<out>/common/types.h        shared types
//	<out>/common/util.h         includes "types.h" (transitive dependency)
//	<out>/include/mod_XXX.h     one header per module, includes "common/types.h"
//	<out>/src/mod_XXX.c         includes its own header, its neighbour's header
//	                            and "../common/util.h"
//	<out>/src/main.c            calls every module and prints a checksum
//
// Build it with include directories "include" and ".", e.g.
//
//	coordinator -src <out> -I include,.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const typesH = `#ifndef COMMON_TYPES_H
#define COMMON_TYPES_H

typedef unsigned int u32;

typedef struct {
    u32 key;
    u32 value;
} pair_t;

#define MATRIX_N 24
#define TABLE_N 512

#endif
`

const utilH = `#ifndef COMMON_UTIL_H
#define COMMON_UTIL_H

#include "types.h"

static inline u32 rotl32(u32 x, u32 r) {
    return (x << (r & 31u)) | (x >> ((32u - (r & 31u)) & 31u));
}

static inline u32 mix32(u32 h) {
    h ^= h >> 16;
    h *= 0x7feb352du;
    h ^= h >> 15;
    h *= 0x846ca68bu;
    h ^= h >> 16;
    return h;
}

#endif
`

func moduleHeader(i int) string {
	return fmt.Sprintf(`#ifndef MOD_%03[1]d_H
#define MOD_%03[1]d_H

#include "common/types.h"

u32 mod_%03[1]d_run(u32 seed);

static inline u32 mod_%03[1]d_salt(u32 x) {
    return x * 2654435761u + %[1]du;
}

#endif
`, i)
}

// moduleSource emits several independent kernels per module so each file
// takes a realistic amount of optimiser time at -O2.
func moduleSource(i, n, kernels int) string {
	next := (i + 1) % n

	var b strings.Builder

	fmt.Fprintf(&b, `#include "mod_%03d.h"
#include "mod_%03d.h"
#include "../common/util.h"

`, i, next)

	for k := 0; k < kernels; k++ {
		fmt.Fprintf(&b, `static u32 m%03[1]d_k%[2]d_matrix(u32 seed) {
    u32 a[MATRIX_N][MATRIX_N], c[MATRIX_N][MATRIX_N];
    u32 r, s, t, acc = 0;
    for (r = 0; r < MATRIX_N; r++)
        for (s = 0; s < MATRIX_N; s++)
            a[r][s] = mix32(seed + r * MATRIX_N + s + %[2]du);
    for (r = 0; r < MATRIX_N; r++)
        for (s = 0; s < MATRIX_N; s++) {
            u32 sum = 0;
            for (t = 0; t < MATRIX_N; t++)
                sum += a[r][t] * a[t][s];
            c[r][s] = sum;
        }
    for (r = 0; r < MATRIX_N; r++)
        acc = rotl32(acc ^ c[r][(r * 7u + %[2]du) %% MATRIX_N], r + 1u);
    return acc;
}

static void m%03[1]d_k%[2]d_sort(pair_t *items, int count) {
    int x, y;
    for (x = 1; x < count; x++) {
        pair_t cur = items[x];
        y = x - 1;
        while (y >= 0 && items[y].key > cur.key) {
            items[y + 1] = items[y];
            y--;
        }
        items[y + 1] = cur;
    }
}

static u32 m%03[1]d_k%[2]d_table(u32 seed) {
    pair_t items[64];
    u32 table[TABLE_N];
    u32 h = seed, acc = 0;
    int x;
    for (x = 0; x < 64; x++) {
        h = mix32(h + (u32)x * %[2]du + 1u);
        items[x].key = h %% 1000u;
        items[x].value = h;
    }
    m%03[1]d_k%[2]d_sort(items, 64);
    for (x = 0; x < TABLE_N; x++)
        table[x] = rotl32(items[x %% 64].value, (u32)x) ^ (u32)x;
    for (x = 0; x < TABLE_N; x++) {
        switch (table[x] %% 5u) {
        case 0: acc += table[x]; break;
        case 1: acc ^= table[x] << 3; break;
        case 2: acc = rotl32(acc, table[x]); break;
        case 3: acc -= table[x] >> 2; break;
        default: acc = mix32(acc + table[x]); break;
        }
    }
    return acc;
}

static u32 m%03[1]d_k%[2]d_primes(u32 limit) {
    unsigned char sieve[2048];
    u32 p, q, count = 0, last = 0;
    if (limit > 2048u) limit = 2048u;
    for (p = 0; p < limit; p++) sieve[p] = 1;
    for (p = 2; p * p < limit; p++)
        if (sieve[p])
            for (q = p * p; q < limit; q += p) sieve[q] = 0;
    for (p = 2; p < limit; p++)
        if (sieve[p]) { count++; last = p; }
    return count * 31u + last;
}

`, i, k)
	}

	fmt.Fprintf(&b, "u32 mod_%03d_run(u32 seed) {\n    u32 acc = mod_%03d_salt(seed);\n", i, i)

	for k := 0; k < kernels; k++ {
		fmt.Fprintf(&b, "    acc = mix32(acc ^ m%03[1]d_k%[2]d_matrix(acc));\n", i, k)
		fmt.Fprintf(&b, "    acc = mix32(acc + m%03[1]d_k%[2]d_table(acc));\n", i, k)
		fmt.Fprintf(&b, "    acc ^= m%03[1]d_k%[2]d_primes(1000u + (acc & 1023u));\n", i, k)
	}

	fmt.Fprintf(&b, "    return mod_%03d_salt(acc);\n}\n", next)

	return b.String()
}

func mainSource(n int) string {
	var b strings.Builder

	b.WriteString("#include <stdio.h>\n")

	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "#include \"mod_%03d.h\"\n", i)
	}

	b.WriteString("\nint main(void) {\n    u32 acc = 2166136261u;\n")

	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "    acc = mod_%03d_run(acc);\n", i)
	}

	fmt.Fprintf(&b, "    printf(\"modules=%d checksum=%%08x\\n\", acc);\n    return 0;\n}\n", n)

	return b.String()
}

func write(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	return os.WriteFile(path, []byte(content), 0644)
}

func main() {
	out := flag.String("out", "workloads/large", "output directory")
	modules := flag.Int("modules", 200, "number of modules (source files besides main.c)")
	kernels := flag.Int("kernels", 4, "kernel groups per module (controls compile cost)")
	flag.Parse()

	if *modules < 1 || *modules > 999 {
		fmt.Fprintln(os.Stderr, "-modules must be between 1 and 999")
		os.Exit(2)
	}

	// Start from a clean tree so a smaller run leaves no stale modules.
	if err := os.RemoveAll(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	files := map[string]string{
		"common/types.h": typesH,
		"common/util.h":  utilH,
		"src/main.c":     mainSource(*modules),
	}

	for i := 0; i < *modules; i++ {
		files[fmt.Sprintf("include/mod_%03d.h", i)] = moduleHeader(i)
		files[fmt.Sprintf("src/mod_%03d.c", i)] = moduleSource(i, *modules, *kernels)
	}

	for name, content := range files {
		if err := write(filepath.Join(*out, filepath.FromSlash(name)), content); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	fmt.Printf(
		"Generated %d source files and %d headers in %s (build with -I include,.)\n",
		*modules+1,
		*modules+2,
		*out,
	)
}
