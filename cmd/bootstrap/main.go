package main

import (
	"context"
	"flag"
	"log"
	"net"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"

	"github.com/YacineMK/gates/internal/bootstrap"
	"github.com/YacineMK/gates/pkg/db"
	pb "github.com/YacineMK/gates/proto"
)

func main() {
	addr := flag.String("addr", ":50051", "gRPC listen address")
	dbPath := flag.String("db", "db/db", "SQLite database file")
	flag.Parse()

	if err := run(*addr, *dbPath); err != nil {
		log.Fatal(err)
	}
}

func run(addr, dbPath string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	conn, err := db.ConnectToDB(ctx, dbPath)
	if err != nil {
		return err
	}
	defer db.CloseDB(conn)
	log.Printf("connected to database %s", dbPath)

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	srv := grpc.NewServer()
	pb.RegisterRegisterServiceServer(srv, bootstrap.NewRegistry(conn))
	reflection.Register(srv) 

	go func() {
		<-ctx.Done()
		log.Print("shutting down")
		srv.GracefulStop()
	}()

	log.Printf("bootstrap server listening on %s", lis.Addr())
	return srv.Serve(lis)
}
