package peer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"log"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Server shares the files directly inside one directory.
type Server struct {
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
