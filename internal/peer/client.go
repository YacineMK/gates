package peer

import (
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
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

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

// Get downloads the file with this hash to out from the first peer that has it.
func Get(ctx context.Context, bootstrap, hash, out string) error {
	hash = strings.ToLower(hash)
	if !validHash(hash) {
		return errors.New("not a SHA-256 hash, copy one from the list command")
	}
	if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: already exists or cannot be checked", out)
	}
	nodes, err := getNodes(ctx, bootstrap)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		err := getFrom(ctx, n, hash, out)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if status.Code(err) != codes.NotFound {
			log.Printf("get from %q: %v", n.GetNodeId(), err)
		}
	}
	return errors.New("no live peer could send this file")
}

func getFrom(ctx context.Context, n *pb.Node, hash, out string) error {
	conn, err := dial(net.JoinHostPort(n.GetAddress(), n.GetPort()))
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stalled := time.AfterFunc(callTimeout, cancel)
	defer stalled.Stop()
	stream, err := pb.NewFileServiceClient(conn).Download(ctx, &pb.DownloadRequest{Sha256: hash})
	if err != nil {
		return err
	}

	// A dotfile, so a peer sharing this directory does not share it half done.
	tmp, err := os.CreateTemp(filepath.Dir(out), ".gates-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // fails harmlessly after the rename
	defer tmp.Close()
	h := sha256.New()
	w := io.MultiWriter(tmp, h)
	// shortcut: size is not limited, so a bad peer can fill the disk until Ctrl+C.
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		stalled.Reset(callTimeout)
		if _, err := w.Write(chunk.GetData()); err != nil {
			return err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != hash {
		return errors.New("content does not match the hash")
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}
