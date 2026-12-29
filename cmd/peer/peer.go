package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"github.com/YacineMK/gates/internal/peer"
	"github.com/YacineMK/gates/internal/server"
	pb "github.com/YacineMK/gates/proto"
)

// refreshInterval must stay well below the one minute a node stays listed.
const refreshInterval = 20 * time.Second

const usage = `usage: peer [flags] <command>

commands:
  share <dir>          share the files in a directory
  list                 list files shared by all peers
  get <sha256> <file>  download a file

flags:
`

func main() {
	hostname, _ := os.Hostname()
	bootstrap := flag.String("bootstrap", "localhost:50051", "bootstrap server address")
	addr := flag.String("addr", "127.0.0.1:9000", "share: address to listen on, must be reachable by other peers")
	id := flag.String("id", hostname, "share: name shown to other peers")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch args := flag.Args(); {
	case len(args) == 2 && args[0] == "share":
		err = share(ctx, *bootstrap, *addr, *id, args[1])
	case len(args) == 1 && args[0] == "list":
		err = peer.List(ctx, *bootstrap, os.Stdout)
	case len(args) == 3 && args[0] == "get":
		err = peer.Get(ctx, *bootstrap, args[1], args[2])
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func share(ctx context.Context, bootstrap, addr, id, dir string) error {
	files, err := peer.NewServer(dir)
	if err != nil {
		return err
	}
	if err := files.Scan(); err != nil {
		return err
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if lis.Addr().(*net.TCPAddr).IP.IsUnspecified() {
		return errors.New("-addr needs the IP other peers can reach, like 192.168.1.5:9000")
	}
	host, port, err := net.SplitHostPort(lis.Addr().String())
	if err != nil {
		return err
	}

	go every(ctx, "scan", files.Scan)
	go every(ctx, "register", func() error {
		return peer.Register(ctx, bootstrap, &pb.RegisterRequest{NodeId: id, Address: host, Port: port})
	})

	srv := grpc.NewServer()
	pb.RegisterFileServiceServer(srv, files)
	return server.Serve(ctx, srv, lis)
}

// every runs f now and then every refreshInterval until ctx is done.
func every(ctx context.Context, name string, f func() error) {
	for {
		if err := f(); err != nil && ctx.Err() == nil {
			log.Printf("%s: %v", name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(refreshInterval):
		}
	}
}
