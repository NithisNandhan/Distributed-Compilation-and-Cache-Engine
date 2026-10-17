package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"runtime"

	"compilerDesignProject/pkg/rpc"
	"compilerDesignProject/pkg/worker"

	"google.golang.org/grpc"
)

// Objects for large translation units can exceed gRPC's 4 MB default.
const maxMessageSize = 256 << 20

func main() {
	port := flag.String("port", "50051", "worker port")
	jobs := flag.Int("jobs", runtime.NumCPU(), "maximum concurrent compilations")
	id := flag.String("id", "", "worker name reported to the coordinator (default: worker-<port>)")
	verbose := flag.Bool("v", false, "log every task")
	flag.Parse()

	if *id == "" {
		*id = "worker-" + *port
	}

	listener, err := net.Listen("tcp", ":"+*port)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Cannot listen on port %s: %v\n", *port, err)
		fmt.Fprintf(os.Stderr, "Another program (often a worker that is still running) is using this port.\n")
		fmt.Fprintf(os.Stderr, "Stop it, or start this worker with a different -port.\n")
		os.Exit(1)
	}

	server := worker.NewServer(*id, *jobs)
	server.Verbose = *verbose

	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(maxMessageSize),
		grpc.MaxSendMsgSize(maxMessageSize),
	)

	rpc.RegisterBuildWorkerServer(grpcServer, server)

	fmt.Printf(
		"Worker %s running on port :%s (toolchain: %s, max jobs: %d)...\n",
		*id,
		*port,
		server.Toolchain,
		*jobs,
	)

	if err := grpcServer.Serve(listener); err != nil {
		panic(err)
	}
}
