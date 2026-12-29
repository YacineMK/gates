package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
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

func getNodes(ctx context.Context, bootstrap string) ([]*pb.Node, error) {
	conn, err := dial(bootstrap)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := pb.NewRegisterServiceClient(conn).GetNodes(ctx, &pb.GetNodesRequest{})
	return resp.GetNodes(), err
}

// List prints the files of every live peer to w, skipping peers that fail.
func List(ctx context.Context, bootstrap string, w io.Writer) error {
	nodes, err := getNodes(ctx, bootstrap)
	if err != nil {
		return err
	}
	// shortcut: peers are asked one by one, ask in parallel when many are slow.
	for _, n := range nodes {
		if err := listNode(ctx, n, w); err != nil {
			log.Printf("list %q: %v", n.GetNodeId(), err)
		}
	}
	return ctx.Err()
}

func listNode(ctx context.Context, n *pb.Node, w io.Writer) error {
	conn, err := dial(net.JoinHostPort(n.GetAddress(), n.GetPort()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	stream, err := pb.NewFileServiceClient(conn).ListFiles(ctx, &pb.ListFilesRequest{})
	if err != nil {
		return err
	}
	for {
		f, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !validHash(f.GetSha256()) {
			return errors.New("peer sent an invalid hash")
		}
		// %q keeps names from other peers from sending terminal escape codes.
		if _, err := fmt.Fprintf(w, "%s  %12d  %q  %q\n", f.GetSha256(), f.GetSize(), f.GetName(), n.GetNodeId()); err != nil {
			return err
		}
	}
}

func validHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}
