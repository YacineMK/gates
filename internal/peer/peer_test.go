package peer

import (
	"context"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/YacineMK/gates/internal/bootstrap"
	"github.com/YacineMK/gates/pkg/db"
	pb "github.com/YacineMK/gates/proto"
)

func idOf(t *testing.T, content string) string {
	t.Helper()
	size, hashes, err := hashPieces(strings.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	return fileID(size, hashes)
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
	if len(s.files) != 1 || s.files["a.txt"].id != idOf(t, "changed") {
		t.Errorf("after change: %v", s.files)
	}
}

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
	big := strings.Repeat("0123456789", 1<<20)
	write(t, filepath.Join(dir, "big.bin"), big)
	write(t, filepath.Join(dir, "empty"), "")
	startPeer(t, addr, "nothing", shareDir(t, t.TempDir()))
	startPeer(t, addr, "sharer", shareDir(t, dir))

	var list strings.Builder
	if err := List(ctx, addr, &list); err != nil {
		t.Fatal(err)
	}
	if strings.Count(list.String(), "\n") != 2 || !strings.Contains(list.String(), idOf(t, big)) {
		t.Errorf("list:\n%s", &list)
	}

	for _, content := range []string{big, ""} {
		out := filepath.Join(t.TempDir(), "out")
		if err := Get(ctx, addr, idOf(t, content), out); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(out); err != nil || string(got) != content {
			t.Errorf("got %d bytes, err %v, want %d bytes", len(got), err, len(content))
		}
		if err := Get(ctx, addr, idOf(t, content), out); err == nil {
			t.Error("Get replaced an existing file")
		}
	}
	if err := Get(ctx, addr, idOf(t, "unknown"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Error("Get of an unknown hash succeeded")
	}
}

type liar struct {
	*Server
}

func (liar) Download(_ *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	return stream.Send(&pb.Chunk{Data: []byte("fake")})
}

type forger struct {
	*Server
}

func (forger) GetPieces(context.Context, *pb.GetPiecesRequest) (*pb.GetPiecesResponse, error) {
	return &pb.GetPiecesResponse{Size: 4, Hashes: make([]byte, 32)}, nil
}

type limited struct {
	*Server
	left atomic.Int64
}

func (l *limited) Download(req *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	if l.left.Add(-1) < 0 {
		return status.Error(codes.Unavailable, "gone")
	}
	return l.Server.Download(req, stream)
}

func TestGetSurvivesBadPeers(t *testing.T) {
	ctx := context.Background()
	addr := startBootstrap(t)
	content := strings.Repeat("0123456789", 2<<20)
	share := t.TempDir()
	write(t, filepath.Join(share, "file"), content)
	files := shareDir(t, share)
	dying := &limited{Server: files}
	dying.left.Store(1)
	startPeer(t, addr, "liar", liar{files})
	startPeer(t, addr, "forger", forger{files})
	startPeer(t, addr, "dying", dying)

	out := filepath.Join(t.TempDir(), "out")
	if err := Get(ctx, addr, idOf(t, content), out); err == nil {
		t.Fatal("Get succeeded without a good peer")
	}
	if _, err := os.Lstat(out); err == nil {
		t.Fatal("unfinished download got its final name")
	}

	startPeer(t, addr, "honest", files)
	if err := Get(ctx, addr, idOf(t, content), out); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != content {
		t.Errorf("got %d bytes, err %v, want %d bytes", len(got), err, len(content))
	}
}

func TestGetResumes(t *testing.T) {
	addr := startBootstrap(t)
	content := strings.Repeat("0123456789", 1<<20)
	share, dir := t.TempDir(), t.TempDir()
	write(t, filepath.Join(share, "file"), content)
	peer := &limited{Server: shareDir(t, share)}
	peer.left.Store(2)
	startPeer(t, addr, "peer", peer)

	id := idOf(t, content)
	write(t, filepath.Join(dir, ".gates-"+id+".part"), content[:pieceSize]+strings.Repeat("damaged!", pieceSize/8))
	if err := Get(context.Background(), addr, id, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "out")); err != nil || string(got) != content {
		t.Errorf("got %d bytes, err %v, want %d bytes", len(got), err, len(content))
	}
	if left := peer.left.Load(); left != 0 {
		t.Errorf("%d of the 2 expected pieces were not downloaded", left)
	}
}

type hooked struct {
	*Server
	before func(context.Context)
}

func (h hooked) Download(req *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	h.before(stream.Context())
	return h.Server.Download(req, stream)
}

func TestGetKeepsFileCreatedMeanwhile(t *testing.T) {
	addr := startBootstrap(t)
	share := t.TempDir()
	write(t, filepath.Join(share, "file"), "shared")
	out := filepath.Join(t.TempDir(), "out")
	startPeer(t, addr, "peer", hooked{shareDir(t, share), func(context.Context) {
		os.WriteFile(out, []byte("mine"), 0o644)
	}})
	if err := Get(context.Background(), addr, idOf(t, "shared"), out); err == nil {
		t.Error("Get reported success")
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "mine" {
		t.Errorf("file is now %q, %v", got, err)
	}
}

type dripping struct {
	*Server
}

func (dripping) Download(_ *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	for {
		if err := stream.Send(&pb.Chunk{Data: []byte("x")}); err != nil {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func setTimeout(t *testing.T, timeout *time.Duration) {
	old := *timeout
	*timeout = time.Second
	t.Cleanup(func() { *timeout = old })
}

func getDespite(t *testing.T, bad func(*Server) pb.FileServiceServer) {
	t.Helper()
	addr := startBootstrap(t)
	share := t.TempDir()
	content := strings.Repeat("0123456789", 1<<20)
	write(t, filepath.Join(share, "file"), content)
	files := shareDir(t, share)
	startPeer(t, addr, "bad", bad(files))
	startPeer(t, addr, "good", files)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := Get(ctx, addr, idOf(t, content), filepath.Join(t.TempDir(), "out")); err != nil {
		t.Error(err)
	}
}

func TestGetDropsSlowPeer(t *testing.T) {
	setTimeout(t, &pieceTimeout)
	getDespite(t, func(s *Server) pb.FileServiceServer { return dripping{s} })
}

func TestGetDropsSilentPeer(t *testing.T) {
	setTimeout(t, &callTimeout)
	var logs strings.Builder
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	getDespite(t, func(s *Server) pb.FileServiceServer {
		return hooked{s, func(ctx context.Context) { <-ctx.Done() }}
	})
	if !strings.Contains(logs.String(), "peer stopped sending") {
		t.Errorf("log does not name the reason:\n%s", &logs)
	}
}
