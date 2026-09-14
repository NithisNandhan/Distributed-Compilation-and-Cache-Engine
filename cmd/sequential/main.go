package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"compilerDesignProject/pkg/cache"
	"compilerDesignProject/pkg/dag"
	"compilerDesignProject/pkg/linker"
	"compilerDesignProject/pkg/rpc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type Worker struct {
	Name string
	Addr string
}

func compileSource(
	sourceFile string,
	worker Worker,
	compilerFlags []string,
) ([]byte, error) {

	fmt.Println()
	fmt.Println("====================================")
	fmt.Printf("[Sequential] Processing: %s\n", sourceFile)
	fmt.Printf("[Sequential] Assigned to: %s\n", worker.Name)
	fmt.Println("====================================")

	node, err := dag.BuildNode(sourceFile)
	if err != nil {
		return nil, err
	}

	fmt.Printf(
		"[DAG Parser] Dependencies: %v\n",
		node.Dependencies,
	)

	hash, err := cache.ComputeHash(
		sourceFile,
		node.Dependencies,
		compilerFlags,
	)
	if err != nil {
		return nil, err
	}

	fmt.Printf(
		"[Cache Engine] SHA-256 Hash: %s\n",
		hash,
	)

	cachedObject, found, err := cache.Get(hash)
	if err != nil {
		return nil, err
	}

	if found {
		fmt.Printf(
			"[Cache Engine] CACHE HIT for %s\n",
			sourceFile,
		)

		fmt.Printf(
			"[Cache Engine] Retrieved object size: %d bytes\n",
			len(cachedObject),
		)

		return cachedObject, nil
	}

	fmt.Printf(
		"[Cache Engine] CACHE MISS for %s\n",
		sourceFile,
	)

	sourceContent, err := os.ReadFile(sourceFile)
	if err != nil {
		return nil, err
	}

	var dependencies []*rpc.SourceFile

	for _, dependencyPath := range node.Dependencies {

		content, err := os.ReadFile(dependencyPath)
		if err != nil {
			return nil, err
		}

		dependencies = append(
			dependencies,
			&rpc.SourceFile{
				Filename: dependencyPath,
				Content:  content,
			},
		)

		fmt.Printf(
			"[RPC Dispatcher] Added dependency: %s\n",
			dependencyPath,
		)
	}

	fmt.Printf(
		"[RPC Dispatcher] Connecting to %s at %s...\n",
		worker.Name,
		worker.Addr,
	)

	conn, err := grpc.NewClient(
		worker.Addr,
		grpc.WithTransportCredentials(
			insecure.NewCredentials(),
		),
	)
	if err != nil {
		return nil, err
	}

	defer conn.Close()

	client := rpc.NewBuildWorkerClient(conn)

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	fmt.Printf(
		"[RPC Dispatcher] Sending %s to %s...\n",
		sourceFile,
		worker.Name,
	)

	rpcStart := time.Now()

	res, err := client.CompileTask(
		ctx,
		&rpc.CompileRequest{
			TaskId:         sourceFile,
			SourceFilename: sourceFile,
			SourceContent:  sourceContent,
			CompilerFlags:  compilerFlags,
			Dependencies:   dependencies,
		},
	)

	rpcDuration := time.Since(rpcStart)

	fmt.Printf(
		"[Performance] %s RPC duration: %v\n",
		worker.Name,
		rpcDuration,
	)

	if err != nil {
		return nil, err
	}

	fmt.Printf(
		"[RPC Dispatcher] %s compilation success: %t\n",
		worker.Name,
		res.Success,
	)

	if !res.Success {
		return nil, fmt.Errorf(
			"worker compilation failed: %s",
			res.Stderr,
		)
	}

	fmt.Printf(
		"[RPC Dispatcher] Object Data Size: %d bytes\n",
		len(res.ObjectData),
	)

	err = cache.Put(
		hash,
		res.ObjectData,
	)
	if err != nil {
		return nil, err
	}

	fmt.Printf(
		"[Cache Engine] Stored %s object in cache\n",
		sourceFile,
	)

	return res.ObjectData, nil
}

func main() {

	startTime := time.Now()

	sourceFiles := []string{
		"test_files/main.c",
		"test_files/helper.c",
	}

	workers := []Worker{
		{
			Name: "Worker 1",
			Addr: "localhost:50051",
		},
		{
			Name: "Worker 2",
			Addr: "localhost:50052",
		},
	}

	compilerFlags := []string{
		"-O2",
	}

	outputFile := "build_output_sequential"

	var objectFiles [][]byte

	fmt.Println()
	fmt.Println("====================================")
	fmt.Println("   SEQUENTIAL BUILD ENGINE")
	fmt.Println("====================================")

	for i, sourceFile := range sourceFiles {

		worker := workers[i%len(workers)]

		objectData, err := compileSource(
			sourceFile,
			worker,
			compilerFlags,
		)

		if err != nil {
			fmt.Printf(
				"[Sequential] Build failed: %v\n",
				err,
			)
			return
		}

		objectFiles = append(
			objectFiles,
			objectData,
		)
	}

	fmt.Println()
	fmt.Println("====================================")
	fmt.Println("[Linker] Linking object files...")
	fmt.Println("====================================")

	linkStart := time.Now()

	err := linker.Link(
		objectFiles,
		outputFile,
	)

	linkDuration := time.Since(linkStart)

	if err != nil {
		fmt.Printf(
			"[Linker] Linking failed: %v\n",
			err,
		)
		return
	}

	totalDuration := time.Since(startTime)

	fmt.Printf(
		"[Linker] Linking time: %v\n",
		linkDuration,
	)

	fmt.Printf(
		"[Linker] Executable created: %s\n",
		outputFile,
	)

	fmt.Println()
	fmt.Println("====================================")
	fmt.Println("[Performance] SEQUENTIAL BUILD COMPLETE")
	fmt.Println("====================================")

	fmt.Printf(
		"[Performance] Total build time: %v\n",
		totalDuration,
	)
}
