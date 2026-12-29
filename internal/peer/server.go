package peer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/YacineMK/gates/proto"
)

// Server shares the files directly inside one directory.
type Server struct {
	pb.UnimplementedFileServiceServer
	root *os.Root

	mu    sync.Mutex
	files map[string]file // by name, replaced as a whole by Scan
}

type file struct {
	size    int64
	modTime time.Time
	sha256  string
}

func NewServer(dir string) (*Server, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Server{root: root}, nil
}

func (s *Server) snapshot() map[string]file {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files
}

// Scan refreshes the shared files, hashing only new or changed ones.
// Subdirectories, symlinks and dotfiles are not shared.
func (s *Server) Scan() error {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return err
	}
	old, files := s.snapshot(), map[string]file{}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			log.Printf("skip %q: %v", name, err)
			continue
		}
		f, ok := old[name]
		if !ok || f.size != info.Size() || !f.modTime.Equal(info.ModTime()) {
			f = file{size: info.Size(), modTime: info.ModTime()}
			if f.sha256, err = s.hash(name); err != nil {
				log.Printf("skip %q: %v", name, err)
				continue
			}
		}
		files[name] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files = files
	return nil
}

func (s *Server) hash(name string) (string, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) ListFiles(_ *pb.ListFilesRequest, stream grpc.ServerStreamingServer[pb.File]) error {
	files := s.snapshot()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f := files[name]
		if err := stream.Send(&pb.File{Name: name, Size: f.size, Sha256: f.sha256}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) Download(req *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	for name, f := range s.snapshot() {
		if f.sha256 == req.GetSha256() {
			return s.send(name, stream)
		}
	}
	return status.Error(codes.NotFound, "file not found")
}

func (s *Server) send(name string, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	f, err := s.root.Open(name)
	if err != nil {
		log.Printf("open %q: %v", name, err)
		return status.Error(codes.NotFound, "file not found")
	}
	defer f.Close()
	for {
		buf := make([]byte, 64<<10) // gRPC may still read a sent buffer, so do not reuse it
		n, err := f.Read(buf)
		if n > 0 {
			if err := stream.Send(&pb.Chunk{Data: buf[:n]}); err != nil {
				return err
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			log.Printf("read %q: %v", name, err)
			return status.Error(codes.Internal, "failed to read file")
		}
	}
}
