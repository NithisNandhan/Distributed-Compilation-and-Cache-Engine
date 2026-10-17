package worker

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"compilerDesignProject/pkg/rpc"
)

// Server compiles CompileTask requests with the local GCC toolchain.
type Server struct {
	rpc.UnimplementedBuildWorkerServer

	ID        string
	Toolchain string
	Verbose   bool

	slots  chan struct{}
	active atomic.Int32
}

// NewServer creates a worker that runs at most maxJobs compilers at once.
func NewServer(id string, maxJobs int) *Server {
	if maxJobs < 1 {
		maxJobs = 1
	}

	return &Server{
		ID:        id,
		Toolchain: DetectToolchain("gcc"),
		slots:     make(chan struct{}, maxJobs),
	}
}

// DetectToolchain returns a short compiler identity such as
// "gcc 6.3.0 mingw32", or "unknown" when the compiler cannot be run.
func DetectToolchain(compiler string) string {
	version, err := exec.Command(compiler, "-dumpversion").Output()
	if err != nil {
		return "unknown"
	}

	machine, err := exec.Command(compiler, "-dumpmachine").Output()
	if err != nil {
		return "unknown"
	}

	return fmt.Sprintf(
		"%s %s %s",
		compiler,
		strings.TrimSpace(string(version)),
		strings.TrimSpace(string(machine)),
	)
}

func (s *Server) Health(ctx context.Context, req *rpc.HealthRequest) (*rpc.HealthResponse, error) {
	return &rpc.HealthResponse{
		WorkerId:   s.ID,
		Toolchain:  s.Toolchain,
		MaxJobs:    int32(cap(s.slots)),
		ActiveJobs: s.active.Load(),
	}, nil
}

func (s *Server) failure(msg string) *rpc.CompileResponse {
	return &rpc.CompileResponse{
		Success:  false,
		Stderr:   msg,
		WorkerId: s.ID,
	}
}

// safePath maps a slash-separated project path onto dir and rejects
// absolute paths or paths that would escape the workspace.
func safePath(dir, name string) (string, error) {
	local := filepath.FromSlash(name)

	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("rejected unsafe path %q", name)
	}

	return filepath.Join(dir, local), nil
}

// CompilerFor picks g++ for C++ sources and gcc for everything else.
func CompilerFor(filename string) string {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".cpp", ".cc", ".cxx", ".c++":
		return "g++"
	default:
		return "gcc"
	}
}

func (s *Server) CompileTask(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error) {
	// Wait for a free compiler slot so the machine is never oversubscribed.
	select {
	case s.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-s.slots }()

	s.active.Add(1)
	defer s.active.Add(-1)

	start := time.Now()

	if s.Verbose {
		fmt.Printf(
			"[Worker %s] Task %s (%d dependencies, flags %v)\n",
			s.ID,
			req.TaskId,
			len(req.Dependencies),
			req.CompilerFlags,
		)
	}

	tempDir, err := os.MkdirTemp("", "build-worker-*")
	if err != nil {
		return s.failure(err.Error()), nil
	}
	defer os.RemoveAll(tempDir)

	files := append(
		[]*rpc.SourceFile{{Filename: req.SourceFilename, Content: req.SourceContent}},
		req.Dependencies...,
	)

	// Rebuild the project tree so relative includes and -I paths behave
	// exactly as they do on the coordinator.
	for _, file := range files {
		target, err := safePath(tempDir, file.Filename)
		if err != nil {
			return s.failure(err.Error()), nil
		}

		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return s.failure(err.Error()), nil
		}

		if err := os.WriteFile(target, file.Content, 0644); err != nil {
			return s.failure(err.Error()), nil
		}
	}

	objectFile := filepath.Join(tempDir, "__output.o")

	args := []string{"-c"}
	args = append(args, req.CompilerFlags...)
	args = append(args, filepath.FromSlash(req.SourceFilename), "-o", objectFile)

	cmd := exec.CommandContext(ctx, CompilerFor(req.SourceFilename), args...)
	cmd.Dir = tempDir

	var stdout bytes.Buffer
	var stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if stderr.Len() == 0 {
			stderr.WriteString(err.Error())
		}

		fmt.Printf("[Worker %s] Compilation failed: %s\n", s.ID, req.SourceFilename)

		return &rpc.CompileResponse{
			Success:   false,
			Stdout:    stdout.String(),
			Stderr:    stderr.String(),
			WorkerId:  s.ID,
			CompileMs: time.Since(start).Milliseconds(),
		}, nil
	}

	objectData, err := os.ReadFile(objectFile)
	if err != nil {
		return s.failure(err.Error()), nil
	}

	if s.Verbose {
		fmt.Printf(
			"[Worker %s] Compiled %s (%d bytes, %v)\n",
			s.ID,
			req.SourceFilename,
			len(objectData),
			time.Since(start),
		)
	}

	return &rpc.CompileResponse{
		Success:    true,
		ObjectData: objectData,
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
		WorkerId:   s.ID,
		CompileMs:  time.Since(start).Milliseconds(),
	}, nil
}
