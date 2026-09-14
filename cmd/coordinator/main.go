package main

import (
	"context"
	"fmt"
	"os"
	"sync"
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

type BuildResult struct {
	Index      int
	SourceFile string
	ObjectData []byte
	Success    bool
}

func compileSource(
	sourceFile string,
	worker Worker,
	compilerFlags []string,
	index int,
	resultChan chan BuildResult,
	wg *sync.WaitGroup,
) {
	defer wg.Done()

	fmt.Println()
	fmt.Println("====================================")
	fmt.Printf("[Coordinator] Processing: %s\n", sourceFile)
	fmt.Printf("[Coordinator] Assigned to: %s\n", worker.Name)
	fmt.Println("====================================")

	node, err := dag.BuildNode(sourceFile)
	if err != nil {
		fmt.Printf(
			"[DAG Parser] Error processing %s: %v\n",
			sourceFile,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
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
		fmt.Printf(
			"[Cache Engine] Hash error for %s: %v\n",
			sourceFile,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
	}

	fmt.Printf(
		"[Cache Engine] SHA-256 Hash: %s\n",
		hash,
	)

	cachedObject, found, err := cache.Get(hash)
	if err != nil {
		fmt.Printf(
			"[Cache Engine] Error reading cache: %v\n",
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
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

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			ObjectData: cachedObject,
			Success:    true,
		}

		return
	}

	fmt.Printf(
		"[Cache Engine] CACHE MISS for %s\n",
		sourceFile,
	)

	sourceContent, err := os.ReadFile(sourceFile)
	if err != nil {
		fmt.Printf(
			"[Coordinator] Error reading %s: %v\n",
			sourceFile,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
	}

	var dependencies []*rpc.SourceFile

	for _, dependencyPath := range node.Dependencies {
		content, err := os.ReadFile(dependencyPath)
		if err != nil {
			fmt.Printf(
				"[Coordinator] Error reading dependency %s: %v\n",
				dependencyPath,
				err,
			)

			resultChan <- BuildResult{
				Index:      index,
				SourceFile: sourceFile,
				Success:    false,
			}

			return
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
		fmt.Printf(
			"[RPC Dispatcher] Connection error to %s: %v\n",
			worker.Name,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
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
		fmt.Printf(
			"[RPC Dispatcher] RPC error from %s: %v\n",
			worker.Name,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
	}

	fmt.Printf(
		"[RPC Dispatcher] %s compilation success: %t\n",
		worker.Name,
		res.Success,
	)

	if !res.Success {
		fmt.Printf(
			"[Worker Stderr]: %s\n",
			res.Stderr,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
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
		fmt.Printf(
			"[Cache Engine] Error storing %s: %v\n",
			sourceFile,
			err,
		)

		resultChan <- BuildResult{
			Index:      index,
			SourceFile: sourceFile,
			Success:    false,
		}

		return
	}

	fmt.Printf(
		"[Cache Engine] Stored %s object in cache\n",
		sourceFile,
	)

	resultChan <- BuildResult{
		Index:      index,
		SourceFile: sourceFile,
		ObjectData: res.ObjectData,
		Success:    true,
	}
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

	outputFile := "build_output"

	compilerFlags := []string{
		"-O2",
	}

	resultChan := make(chan BuildResult, len(sourceFiles))

	var wg sync.WaitGroup

	fmt.Println()
	fmt.Println("====================================")
	fmt.Println("   DISTRIBUTED BUILD ENGINE")
	fmt.Println("====================================")

	fmt.Printf(
		"[Coordinator] Source files: %d\n",
		len(sourceFiles),
	)

	fmt.Printf(
		"[Coordinator] Workers: %d\n",
		len(workers),
	)

	fmt.Println()

	for i, sourceFile := range sourceFiles {

		worker := workers[i%len(workers)]

		wg.Add(1)

		go compileSource(
			sourceFile,
			worker,
			compilerFlags,
			i,
			resultChan,
			&wg,
		)
	}

	wg.Wait()

	close(resultChan)

	objectFiles := make([][]byte, len(sourceFiles))

	success := true

	for result := range resultChan {

		if !result.Success {
			success = false

			fmt.Printf(
				"[Coordinator] Build failed for %s\n",
				result.SourceFile,
			)

			continue
		}

		objectFiles[result.Index] = result.ObjectData
	}

	if !success {
		fmt.Println()
		fmt.Println("[Coordinator] Build failed.")

		return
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

	fmt.Printf(
		"[Linker] Linking time: %v\n",
		linkDuration,
	)

	totalDuration := time.Since(startTime)

	fmt.Printf(
		"[Linker] Executable created: %s\n",
		outputFile,
	)

	fmt.Println()
	fmt.Println("====================================")
	fmt.Println("[Performance] BUILD COMPLETE")
	fmt.Println("====================================")

	fmt.Printf(
		"[Performance] Total build time: %v\n",
		totalDuration,
	)
}