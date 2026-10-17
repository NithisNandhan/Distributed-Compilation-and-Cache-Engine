package dag

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Node struct {
	FilePath     string
	Dependencies []string
}

// Include is a single #include directive found in a file.
type Include struct {
	Path   string
	Quoted bool // true for "x.h", false for <x.h>
}

// ParseIncludes returns the include targets of a file, in source order.
func ParseIncludes(filePath string) ([]string, error) {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}

	var includes []string
	for _, inc := range parseDirectives(content) {
		includes = append(includes, inc.Path)
	}

	return includes, nil
}

// parseDirectives scans source text for #include lines. It accepts
// whitespace between '#' and 'include' and ignores trailing comments.
func parseDirectives(content []byte) []Include {
	var includes []Include

	scanner := bufio.NewScanner(bytes.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if !strings.HasPrefix(line, "#") {
			continue
		}

		line = strings.TrimSpace(line[1:])
		if !strings.HasPrefix(line, "include") {
			continue
		}

		line = strings.TrimSpace(line[len("include"):])
		if len(line) < 2 {
			continue
		}

		var closing byte
		switch line[0] {
		case '"':
			closing = '"'
		case '<':
			closing = '>'
		default:
			continue
		}

		end := strings.IndexByte(line[1:], closing)
		if end <= 0 {
			continue
		}

		includes = append(includes, Include{
			Path:   line[1 : 1+end],
			Quoted: closing == '"',
		})
	}

	return includes
}

// Graph resolves the transitive local header dependencies of source files.
// Headers are read and parsed once and shared between all lookups, so a
// Graph is safe and cheap to use from many goroutines at the same time.
type Graph struct {
	includeDirs []string

	mu       sync.Mutex
	contents map[string][]byte
	direct   map[string][]string
}

func NewGraph(includeDirs []string) *Graph {
	return &Graph{
		includeDirs: includeDirs,
		contents:    make(map[string][]byte),
		direct:      make(map[string][]string),
	}
}

// Content returns the bytes of a file, reading it from disk only once.
func (g *Graph) Content(path string) ([]byte, error) {
	g.mu.Lock()
	data, ok := g.contents[path]
	g.mu.Unlock()

	if ok {
		return data, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	g.mu.Lock()
	g.contents[path] = data
	g.mu.Unlock()

	return data, nil
}

// directDeps returns the local files a single file includes. Includes that
// cannot be found locally (system headers such as <stdio.h>) are skipped.
func (g *Graph) directDeps(path string) ([]string, error) {
	g.mu.Lock()
	deps, ok := g.direct[path]
	g.mu.Unlock()

	if ok {
		return deps, nil
	}

	content, err := g.Content(path)
	if err != nil {
		return nil, err
	}

	deps = []string{}

	for _, inc := range parseDirectives(content) {
		if resolved, ok := g.resolve(path, inc); ok {
			deps = append(deps, resolved)
		}
	}

	g.mu.Lock()
	g.direct[path] = deps
	g.mu.Unlock()

	return deps, nil
}

// resolve follows the GCC search order: the including file's directory
// first for quoted includes, then each -I directory in order.
func (g *Graph) resolve(from string, inc Include) (string, bool) {
	var candidates []string

	if inc.Quoted {
		candidates = append(candidates, filepath.Join(filepath.Dir(from), inc.Path))
	}

	for _, dir := range g.includeDirs {
		candidates = append(candidates, filepath.Join(dir, inc.Path))
	}

	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return filepath.Clean(candidate), true
		}
	}

	return "", false
}

// Dependencies returns every local header reachable from filePath, sorted
// and without duplicates. Include cycles are handled.
func (g *Graph) Dependencies(filePath string) ([]string, error) {
	seen := map[string]bool{filepath.Clean(filePath): true}
	stack := []string{filePath}
	var result []string

	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		deps, err := g.directDeps(current)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", current, err)
		}

		for _, dep := range deps {
			if seen[dep] {
				continue
			}

			seen[dep] = true
			result = append(result, dep)
			stack = append(stack, dep)
		}
	}

	sort.Strings(result)

	return result, nil
}

// BuildNode resolves the transitive local dependencies of a file using only
// the file's own directory as the search path.
func BuildNode(filePath string) (Node, error) {
	return NewGraph(nil).Node(filePath)
}

func (g *Graph) Node(filePath string) (Node, error) {
	deps, err := g.Dependencies(filePath)
	if err != nil {
		return Node{}, err
	}

	return Node{
		FilePath:     filePath,
		Dependencies: deps,
	}, nil
}
