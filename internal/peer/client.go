package peer

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/YacineMK/gates/proto"
)

const callTimeout = 5 * time.Second

// dial treats addr as a plain host:port, never as a gRPC target URL.
func dial(addr string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
}

// Register announces this peer to the bootstrap server.
func Register(ctx context.Context, bootstrap string, req *pb.RegisterRequest) error {
	conn, err := dial(bootstrap)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	_, err = pb.NewRegisterServiceClient(conn).Register(ctx, req)
	return err
}
