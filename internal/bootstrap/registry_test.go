package bootstrap

import (
	"context"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/YacineMK/gates/pkg/db"
	pb "github.com/YacineMK/gates/proto"
)

// startServer runs a real gRPC server backed by the SQLite file at path.
func startServer(t *testing.T, path string) (pb.RegisterServiceClient, func()) {
	t.Helper()
	conn, err := db.ConnectToDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	pb.RegisterRegisterServiceServer(srv, NewRegistry(conn))
	go srv.Serve(lis)

	cc, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	return pb.NewRegisterServiceClient(cc), func() {
		cc.Close()
		srv.Stop()
		db.CloseDB(conn)
	}
}

func TestRegisterAndGetNodes(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sub", "test.db")
	client, stop := startServer(t, path)

	for _, req := range []*pb.RegisterRequest{
		{NodeId: "a", Address: "10.0.0.1", Port: "9000"},
		{NodeId: "b", Address: "10.0.0.2", Port: "09001"},
		{NodeId: "a", Address: "10.0.0.3", Port: "9002"}, // re-register updates
	} {
		resp, err := client.Register(ctx, req)
		if err != nil || !resp.GetSuccess() {
			t.Fatalf("Register(%v) = %v, %v", req, resp, err)
		}
	}
	stop()

	// Restart on the same file: nodes must have been persisted.
	client, stop = startServer(t, path)
	defer stop()
	resp, err := client.GetNodes(ctx, &pb.GetNodesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	nodes := resp.GetNodes()
	if len(nodes) != 2 {
		t.Fatalf("got %d nodes, want 2: %v", len(nodes), nodes)
	}
	if nodes[0].GetNodeId() != "a" || nodes[0].GetAddress() != "10.0.0.3" || nodes[0].GetPort() != "9002" {
		t.Errorf("node a not updated: %v", nodes[0])
	}
	if nodes[1].GetNodeId() != "b" || nodes[1].GetPort() != "9001" {
		t.Errorf("unexpected second node: %v", nodes[1])
	}
}

func TestRegisterRejectsInvalid(t *testing.T) {
	client, stop := startServer(t, filepath.Join(t.TempDir(), "test.db"))
	defer stop()
	for _, req := range []*pb.RegisterRequest{
		{Address: "10.0.0.1", Port: "9000"},
		{NodeId: "a", Port: "9000"},
		{NodeId: "a", Address: "10.0.0.1", Port: "abc"},
		{NodeId: "a", Address: "10.0.0.1", Port: "0"},
		{NodeId: "a", Address: "10.0.0.1", Port: "70000"},
		{NodeId: strings.Repeat("a", 129), Address: "10.0.0.1", Port: "9000"},
		{NodeId: "a", Address: strings.Repeat("a", 254), Port: "9000"},
	} {
		if _, err := client.Register(context.Background(), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("Register(%v) error = %v, want InvalidArgument", req, err)
		}
	}
}
