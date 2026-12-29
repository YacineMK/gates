package server

import (
	"context"
	"log"
	"net"
	"time"

	"google.golang.org/grpc"
)

var stopTimeout = 5 * time.Second

// Serve runs srv until ctx is done, then gives open calls stopTimeout to finish.
func Serve(ctx context.Context, srv *grpc.Server, lis net.Listener) error {
	go func() {
		<-ctx.Done()
		log.Print("shutting down")
		time.AfterFunc(stopTimeout, srv.Stop)
		srv.GracefulStop()
	}()
	log.Printf("listening on %s", lis.Addr())
	return srv.Serve(lis)
}
