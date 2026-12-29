package peer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	pb "github.com/YacineMK/gates/proto"
)

var (
	callTimeout  = 5 * time.Second
	pieceTimeout = 10 * time.Minute
)

func dial(addr string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
}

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

func List(ctx context.Context, bootstrap string, w io.Writer) error {
	nodes, err := getNodes(ctx, bootstrap)
	if err != nil {
		return err
	}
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
		if !validID(f.GetId()) {
			return errors.New("peer sent an invalid id")
		}
		if _, err := fmt.Fprintf(w, "%s  %12d  %q  %q\n", f.GetId(), f.GetSize(), f.GetName(), n.GetNodeId()); err != nil {
			return err
		}
	}
}

func validID(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == sha256.Size
}

type source struct {
	name   string
	conn   *grpc.ClientConn
	client pb.FileServiceClient
}

func Get(ctx context.Context, bootstrap, id, out string) error {
	id = strings.ToLower(id)
	if !validID(id) {
		return errors.New("not a file id, copy one from the list command")
	}
	if err := checkFree(out); err != nil {
		return err
	}
	nodes, err := getNodes(ctx, bootstrap)
	if err != nil {
		return err
	}
	sources, pieces := findSources(ctx, nodes, id)
	if len(sources) == 0 {
		return errors.New("no live peer has this file")
	}
	defer func() {
		for _, s := range sources {
			s.conn.Close()
		}
	}()

	part := filepath.Join(filepath.Dir(out), ".gates-"+id+".part")
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := download(ctx, sources, id, pieces, f); err != nil {
		return fmt.Errorf("download stopped, run the same command to continue: %w", err)
	}
	if err := f.Truncate(pieces.GetSize()); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := checkFree(out); err != nil {
		return err
	}
	return os.Rename(part, out)
}

func checkFree(path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: already exists or cannot be checked", path)
	}
	return nil
}

func findSources(ctx context.Context, nodes []*pb.Node, id string) (sources []*source, pieces *pb.GetPiecesResponse) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Go(func() {
			conn, err := dial(net.JoinHostPort(n.GetAddress(), n.GetPort()))
			if err != nil {
				log.Printf("skip %q: %v", n.GetNodeId(), err)
				return
			}
			client := pb.NewFileServiceClient(conn)
			resp, err := client.GetPieces(ctx, &pb.GetPiecesRequest{Id: id})
			if err == nil && !validPieces(resp.GetSize(), resp.GetHashes(), id) {
				err = errors.New("peer sent an invalid piece list")
			}
			if err != nil {
				conn.Close()
				if status.Code(err) != codes.NotFound {
					log.Printf("skip %q: %v", n.GetNodeId(), err)
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			sources = append(sources, &source{n.GetNodeId(), conn, client})
			pieces = resp
		})
	}
	wg.Wait()
	return sources, pieces
}

func download(ctx context.Context, sources []*source, id string, pieces *pb.GetPiecesResponse, f *os.File) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sources = slices.Clone(sources)
	var mu sync.Mutex
	pick := func(piece int64) *source {
		mu.Lock()
		defer mu.Unlock()
		if len(sources) == 0 {
			return nil
		}
		return sources[piece%int64(len(sources))]
	}
	drop := func(s *source, err error) {
		mu.Lock()
		defer mu.Unlock()
		if i := slices.Index(sources, s); i >= 0 {
			log.Printf("drop %q: %v", s.name, err)
			sources = slices.Delete(sources, i, i+1)
		}
	}
	get := func(piece int64) error {
		offset := piece * pieceSize
		size := min(pieceSize, pieces.GetSize()-offset)
		hash := pieces.GetHashes()[piece*sha256.Size:][:sha256.Size]
		old := make([]byte, size)
		if n, _ := f.ReadAt(old, offset); int64(n) == size {
			if sum := sha256.Sum256(old); bytes.Equal(sum[:], hash) {
				return nil
			}
		}
		for ctx.Err() == nil {
			s := pick(piece)
			if s == nil {
				return errors.New("no peer left to download from")
			}
			data, err := s.fetch(ctx, id, piece, size, hash)
			if err == nil {
				_, err = f.WriteAt(data, offset)
				return err
			}
			if ctx.Err() == nil {
				drop(s, err)
			}
		}
		return ctx.Err()
	}

	var next atomic.Int64
	var wg sync.WaitGroup
	count := int64(len(pieces.GetHashes()) / sha256.Size)
	for range 4 {
		wg.Go(func() {
			for ctx.Err() == nil {
				piece := next.Add(1) - 1
				if piece >= count {
					return
				}
				if err := get(piece); err != nil {
					cancel(err)
				}
			}
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func (s *source) fetch(ctx context.Context, id string, piece, size int64, hash []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, pieceTimeout)
	defer cancel()
	stalled := time.AfterFunc(callTimeout, cancel)
	defer stalled.Stop()
	stream, err := s.client.Download(ctx, &pb.DownloadRequest{Id: id, Piece: piece})
	if err != nil {
		return nil, err
	}
	data := make([]byte, 0, size)
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			if !stalled.Stop() {
				err = errors.New("peer stopped sending")
			}
			return nil, err
		}
		stalled.Reset(callTimeout)
		if int64(len(data)+len(chunk.GetData())) > size {
			return nil, errors.New("piece is too long")
		}
		data = append(data, chunk.GetData()...)
	}
	if sum := sha256.Sum256(data); !bytes.Equal(sum[:], hash) {
		return nil, errors.New("piece does not match its hash")
	}
	return data, nil
}
