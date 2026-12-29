package peer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"

	"github.com/YacineMK/gates/internal/bootstrap"
	"github.com/YacineMK/gates/pkg/db"
	pb "github.com/YacineMK/gates/proto"
)

func sum(content string) string {
	h := sha256.Sum256([]byte(content))
	return hex.EncodeToString(h[:])
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScan(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "a.txt"), "one")
	write(t, filepath.Join(dir, "gone.txt"), "bye")
	write(t, filepath.Join(dir, ".secret"), "hidden")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	s, err := NewServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Scan(); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(s.files)); !slices.Equal(got, []string{"a.txt", "gone.txt"}) {
		t.Fatalf("shared %q", got)
	}

	write(t, filepath.Join(dir, "a.txt"), "changed")
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	if err := s.Scan(); err != nil {
		t.Fatal(err)
	}
	if len(s.files) != 1 || s.files["a.txt"].sha256 != sum("changed") {
		t.Errorf("after change: %v", s.files)
	}
}

// serve runs a gRPC server for the test and returns its host and port.
func serve(t *testing.T, register func(*grpc.Server)) (host, port string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	register(srv)
	go srv.Serve(lis)
	t.Cleanup(srv.Stop)
	host, port, _ = net.SplitHostPort(lis.Addr().String())
	return host, port
}

func startBootstrap(t *testing.T) string {
	t.Helper()
	conn, err := db.ConnectToDB(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return net.JoinHostPort(serve(t, func(s *grpc.Server) {
		pb.RegisterRegisterServiceServer(s, bootstrap.NewRegistry(conn))
	}))
}

func startPeer(t *testing.T, bootstrapAddr, id string, files pb.FileServiceServer) {
	t.Helper()
	host, port := serve(t, func(s *grpc.Server) { pb.RegisterFileServiceServer(s, files) })
	if err := Register(context.Background(), bootstrapAddr, &pb.RegisterRequest{NodeId: id, Address: host, Port: port}); err != nil {
		t.Fatal(err)
	}
}

func shareDir(t *testing.T, dir string) *Server {
	t.Helper()
	s, err := NewServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Scan(); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestListAndGet(t *testing.T) {
	ctx := context.Background()
	addr := startBootstrap(t)
	dir := t.TempDir()
	big := strings.Repeat("0123456789", 1<<19) // 5 MB: more than one gRPC message can hold
	write(t, filepath.Join(dir, "big.bin"), big)
	write(t, filepath.Join(dir, "empty"), "")
	startPeer(t, addr, "nothing", shareDir(t, t.TempDir()))
	startPeer(t, addr, "sharer", shareDir(t, dir))

	var list strings.Builder
	if err := List(ctx, addr, &list); err != nil {
		t.Fatal(err)
	}
	if strings.Count(list.String(), "\n") != 2 || !strings.Contains(list.String(), sum(big)) {
		t.Errorf("list:\n%s", &list)
	}

	for _, content := range []string{big, ""} {
		out := filepath.Join(t.TempDir(), "out")
		if err := Get(ctx, addr, sum(content), out); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(out); err != nil || string(got) != content {
			t.Errorf("got %d bytes, err %v, want %d bytes", len(got), err, len(content))
		}
		if err := Get(ctx, addr, sum(content), out); err == nil {
			t.Error("Get replaced an existing file")
		}
	}
	if err := Get(ctx, addr, sum("unknown"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("Get of an unknown hash succeeded")
	}
}

type liar struct {
	pb.UnimplementedFileServiceServer
}

func (liar) Download(_ *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	return stream.Send(&pb.Chunk{Data: []byte("fake")})
}

func TestGetRejectsFakeContent(t *testing.T) {
	ctx := context.Background()
	addr := startBootstrap(t)
	startPeer(t, addr, "1-liar", liar{}) // listed first
	dir := t.TempDir()
	if err := Get(ctx, addr, sum("real"), filepath.Join(dir, "out")); err == nil {
		t.Error("accepted fake content")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("left files behind: %v, %v", entries, err)
	}

	share := t.TempDir()
	write(t, filepath.Join(share, "real.txt"), "real")
	startPeer(t, addr, "2-honest", shareDir(t, share))
	if err := Get(ctx, addr, sum("real"), filepath.Join(dir, "out")); err != nil {
		t.Errorf("did not fall back to the honest peer: %v", err)
	}
}
