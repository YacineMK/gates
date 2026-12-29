package bootstrap

import (
	"context"
	"net"
	"path/filepath"
	"slices"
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
		{NodeId: "c", Address: "10.0.0.1", Port: "9000"}, // same address: renamed
		{NodeId: "b", Address: "10.0.0.3", Port: "9002"}, // same id: must not replace b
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
	var got []string
	for _, n := range resp.GetNodes() {
		got = append(got, n.GetNodeId()+" "+n.GetAddress()+":"+n.GetPort())
	}
	slices.Sort(got)
	want := []string{"b 10.0.0.2:9001", "b 10.0.0.3:9002", "c 10.0.0.1:9000"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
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

func TestExpiredNodes(t *testing.T) {
	ctx := context.Background()
	conn, err := db.ConnectToDB(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := NewRegistry(conn)
	if _, err := r.Register(ctx, &pb.RegisterRequest{NodeId: "old", Address: "10.0.0.1", Port: "9000"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE nodes SET last_seen = last_seen - 61`); err != nil {
		t.Fatal(err)
	}
	resp, err := r.GetNodes(ctx, &pb.GetNodesRequest{})
	if err != nil || len(resp.GetNodes()) != 0 {
		t.Errorf("GetNodes = %v, %v, want no nodes", resp, err)
	}

	if _, err := r.Register(ctx, &pb.RegisterRequest{NodeId: "new", Address: "10.0.0.2", Port: "9000"}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM nodes`).Scan(&count); err != nil || count != 1 {
		t.Errorf("%d rows left, err %v, want only the new node", count, err)
	}
}
