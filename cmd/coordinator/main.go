package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"compilerDesignProject/pkg/cache"
	"compilerDesignProject/pkg/dag"
	"compilerDesignProject/pkg/rpc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func main() {
	targetFile := "test_files/main.c"

	includes, err := dag.ParseIncludes(targetFile)
	if err != nil {
		panic(err)
	}

	hash, err := cache.ComputeHash(targetFile)
	if err != nil {
		panic(err)
	}

	fileContent, err := os.ReadFile(targetFile)
	if err != nil {
		panic(err)
	}

	fmt.Printf("[DAG Parser] Detected Includes: %v\n", includes)
	fmt.Printf("[Cache Engine] SHA-256 Hash: %s\n", hash)

	conn, err := grpc.NewClient("localhost:50051", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		panic(err)
	}
	defer conn.Close()

	client := rpc.NewBuildWorkerClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	fmt.Println("[RPC Dispatcher] Dispatching task to worker...")
	res, err := client.CompileTask(ctx, &rpc.CompileRequest{
		TaskId:         "task-1",
		SourceFilename: targetFile,
		SourceContent:  fileContent,
		CompilerFlags:  []string{"-O2"},
	})

	if err != nil {
		panic(err)
	}

	fmt.Printf("[RPC Dispatcher] Compilation Result Success: %t\n", res.Success)
	if res.Stderr != "" {
		fmt.Printf("[Worker Output Log]: %s\n", res.Stderr)
	}
}