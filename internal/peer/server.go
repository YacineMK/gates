package peer

import (
	"context"
	"crypto/sha256"
	"errors"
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

type Server struct {
	pb.UnimplementedFileServiceServer
	root *os.Root

	mu    sync.Mutex
	files map[string]file
}

type file struct {
	size    int64
	modTime time.Time
	id      string
	hashes  []byte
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
		if info.Size() > maxFileSize {
			log.Printf("skip %q: larger than 500 GB", name)
			continue
		}
		f, ok := old[name]
		if !ok || f.size != info.Size() || !f.modTime.Equal(info.ModTime()) {
			f = file{size: info.Size(), modTime: info.ModTime()}
			if f.hashes, err = s.hash(name, f.size); err != nil {
				log.Printf("skip %q: %v", name, err)
				continue
			}
			f.id = fileID(f.size, f.hashes)
		}
		files[name] = f
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files = files
	return nil
}

func (s *Server) hash(name string, want int64) ([]byte, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	size, hashes, err := hashPieces(f)
	if err == nil && size != want {
		err = errors.New("changed while hashing")
	}
	return hashes, err
}

func (s *Server) ListFiles(_ *pb.ListFilesRequest, stream grpc.ServerStreamingServer[pb.File]) error {
	files := s.snapshot()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f := files[name]
		if err := stream.Send(&pb.File{Name: name, Size: f.size, Id: f.id}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) find(id string) (string, file, error) {
	for name, f := range s.snapshot() {
		if f.id == id {
			return name, f, nil
		}
	}
	return "", file{}, status.Error(codes.NotFound, "file not found")
}

func (s *Server) GetPieces(_ context.Context, req *pb.GetPiecesRequest) (*pb.GetPiecesResponse, error) {
	_, f, err := s.find(req.GetId())
	if err != nil {
		return nil, err
	}
	return &pb.GetPiecesResponse{Size: f.size, Hashes: f.hashes}, nil
}

func (s *Server) Download(req *pb.DownloadRequest, stream grpc.ServerStreamingServer[pb.Chunk]) error {
	name, info, err := s.find(req.GetId())
	if err != nil {
		return err
	}
	if req.GetPiece() < 0 || req.GetPiece() >= int64(len(info.hashes)/sha256.Size) {
		return status.Error(codes.InvalidArgument, "no such piece")
	}
	f, err := s.root.Open(name)
	if err != nil {
		log.Printf("open %q: %v", name, err)
		return status.Error(codes.NotFound, "file not found")
	}
	defer f.Close()
	r := io.NewSectionReader(f, req.GetPiece()*pieceSize, pieceSize)
	for {
		buf := make([]byte, 64<<10)
		n, err := r.Read(buf)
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
