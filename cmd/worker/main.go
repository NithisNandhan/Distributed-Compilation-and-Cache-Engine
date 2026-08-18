package main

import (
	"context"
	"fmt"
	"net"
	"os/exec"

	"compilerDesignProject/pkg/rpc"
	"google.golang.org/grpc"
)

type WorkerServer struct {
	rpc.UnimplementedBuildWorkerServer
}

func (s *WorkerServer) CompileTask(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error) {
	fmt.Printf("Received compilation task for file: %s\n", req.SourceFilename)

	cmd := exec.Command("gcc", "-c", "-x", "c", "-", "-o", "output.o")
	
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return &rpc.CompileResponse{Success: false, Stderr: err.Error()}, nil
	}

	go func() {
		defer stdin.Close()
		stdin.Write(req.SourceContent)
	}()

	out, err := cmd.CombinedOutput()
	if err != nil {
		return &rpc.CompileResponse{Success: false, Stderr: string(out)}, nil
	}

	return &rpc.CompileResponse{
		Success: true,
		Stdout:  string(out),
	}, nil
}

func main() {
	listener, err := net.Listen("tcp", ":50051")
	if err != nil {
		panic(err)
	}

	grpcServer := grpc.NewServer()
	rpc.RegisterBuildWorkerServer(grpcServer, &WorkerServer{})

	fmt.Println("Worker server running on port :50051...")
	if err := grpcServer.Serve(listener); err != nil {
		panic(err)
	}
}