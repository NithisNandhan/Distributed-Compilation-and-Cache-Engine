package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"

	"compilerDesignProject/pkg/rpc"

	"google.golang.org/grpc"
)

type WorkerServer struct {
	rpc.UnimplementedBuildWorkerServer
}

func (s *WorkerServer) CompileTask(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error) {
	fmt.Printf("[Worker] Received task: %s\n", req.TaskId)
	fmt.Printf("[Worker] Main file: %s\n", req.SourceFilename)
	fmt.Printf("[Worker] Dependencies: %d\n", len(req.Dependencies))
	fmt.Printf("[Worker] Flags: %v\n", req.CompilerFlags)

	tempDir, err := os.MkdirTemp("", "build-worker-*")
	if err != nil {
		return &rpc.CompileResponse{
			Success: false,
			Stderr:  err.Error(),
		}, nil
	}
	defer os.RemoveAll(tempDir)

	sourceName := filepath.Base(req.SourceFilename)
	sourceFile := filepath.Join(tempDir, sourceName)

	objectName := sourceName + ".o"
	objectFile := filepath.Join(tempDir, objectName)

	err = os.WriteFile(
		sourceFile,
		req.SourceContent,
		0644,
	)
	if err != nil {
		return &rpc.CompileResponse{
			Success: false,
			Stderr:  err.Error(),
		}, nil
	}

	for _, dependency := range req.Dependencies {
		dependencyName := filepath.Base(dependency.Filename)

		dependencyPath := filepath.Join(
			tempDir,
			dependencyName,
		)

		err = os.WriteFile(
			dependencyPath,
			dependency.Content,
			0644,
		)
		if err != nil {
			return &rpc.CompileResponse{
				Success: false,
				Stderr:  err.Error(),
			}, nil
		}

		fmt.Printf(
			"[Worker] Added dependency: %s\n",
			dependency.Filename,
		)
	}

	args := []string{"-c"}
	args = append(args, req.CompilerFlags...)
	args = append(args, sourceFile, "-o", objectFile)

	fmt.Printf("[Worker] Running: gcc %v\n", args)

	cmd := exec.CommandContext(
		ctx,
		"gcc",
		args...,
	)

	var stdout bytes.Buffer
	var stderr bytes.Buffer

	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()
	if err != nil {
		fmt.Println("[Worker] Compilation failed")

		return &rpc.CompileResponse{
			Success: false,
			Stdout:  stdout.String(),
			Stderr:  stderr.String(),
		}, nil
	}

	objectData, err := os.ReadFile(objectFile)
	if err != nil {
		return &rpc.CompileResponse{
			Success: false,
			Stderr:  err.Error(),
		}, nil
	}

	fmt.Println("[Worker] Compilation successful")
	fmt.Printf(
		"[Worker] Object size: %d bytes\n",
		len(objectData),
	)

	return &rpc.CompileResponse{
		Success:    true,
		ObjectData: objectData,
		Stdout:     stdout.String(),
		Stderr:     stderr.String(),
	}, nil
}

func main() {
	port := flag.String("port", "50051", "worker port")
	flag.Parse()

	listener, err := net.Listen(
		"tcp",
		":"+*port,
	)
	if err != nil {
		panic(err)
	}

	grpcServer := grpc.NewServer()

	rpc.RegisterBuildWorkerServer(
		grpcServer,
		&WorkerServer{},
	)

	fmt.Printf(
		"Worker server running on port :%s...\n",
		*port,
	)

	if err := grpcServer.Serve(listener); err != nil {
		panic(err)
	}
}