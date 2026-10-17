package build

import (
	"context"

	"compilerDesignProject/pkg/rpc"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Objects for large translation units can exceed gRPC's 4 MB default.
const maxMessageSize = 256 << 20

// Client is the coordinator's view of one worker.
type Client interface {
	Health(ctx context.Context) (*rpc.HealthResponse, error)
	Compile(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error)
	Close() error
}

// grpcClient keeps one HTTP/2 connection per worker for the whole build.
// Concurrent compile calls are multiplexed over it as separate streams,
// instead of paying a new TCP + HTTP/2 handshake for every source file.
type grpcClient struct {
	conn   *grpc.ClientConn
	client rpc.BuildWorkerClient
}

func DialGRPC(addr string) (Client, error) {
	conn, err := grpc.NewClient(
		addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(maxMessageSize),
			grpc.MaxCallSendMsgSize(maxMessageSize),
		),
	)
	if err != nil {
		return nil, err
	}

	return &grpcClient{
		conn:   conn,
		client: rpc.NewBuildWorkerClient(conn),
	}, nil
}

func (c *grpcClient) Health(ctx context.Context) (*rpc.HealthResponse, error) {
	return c.client.Health(ctx, &rpc.HealthRequest{})
}

func (c *grpcClient) Compile(ctx context.Context, req *rpc.CompileRequest) (*rpc.CompileResponse, error) {
	return c.client.CompileTask(ctx, req)
}

func (c *grpcClient) Close() error {
	return c.conn.Close()
}
