package bootstrap

import (
	"context"
	"database/sql"
	"log"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/YacineMK/gates/proto"
)

// nodeTTL is how long a node stays listed after its last Register call.
const nodeTTL = 60 * time.Second

type Registry struct {
	pb.UnimplementedRegisterServiceServer
	db *sql.DB
}

func NewRegistry(db *sql.DB) *Registry {
	return &Registry{db: db}
}

func (r *Registry) Register(ctx context.Context, req *pb.RegisterRequest) (*pb.RegisterResponse, error) {
	if req.GetNodeId() == "" || req.GetAddress() == "" {
		return nil, status.Error(codes.InvalidArgument, "node_id and address are required")
	}
	if len(req.GetNodeId()) > 128 || len(req.GetAddress()) > 253 {
		return nil, status.Error(codes.InvalidArgument, "node_id or address is too long")
	}
	port, err := strconv.ParseUint(req.GetPort(), 10, 16)
	if err != nil || port == 0 {
		return nil, status.Error(codes.InvalidArgument, "port must be a number between 1 and 65535")
	}

	if _, err := r.db.ExecContext(ctx, `DELETE FROM nodes WHERE last_seen <= ?`, time.Now().Add(-nodeTTL).Unix()); err != nil {
		return nil, internalError("delete expired nodes", err)
	}
	_, err = r.db.ExecContext(ctx, `
		INSERT INTO nodes (node_id, address, port, last_seen) VALUES (?, ?, ?, ?)
		ON CONFLICT(address, port) DO UPDATE SET node_id = excluded.node_id, last_seen = excluded.last_seen`,
		req.GetNodeId(), req.GetAddress(), strconv.FormatUint(port, 10), time.Now().Unix())
	if err != nil {
		return nil, internalError("register node", err)
	}
	log.Printf("registered node %q at %q port %d", req.GetNodeId(), req.GetAddress(), port)
	return &pb.RegisterResponse{Success: true, Message: "node registered"}, nil
}

func (r *Registry) GetNodes(ctx context.Context, _ *pb.GetNodesRequest) (*pb.GetNodesResponse, error) {
	// shortcut: 10000 nodes always fit the 4 MB gRPC limit, add paging beyond that.
	rows, err := r.db.QueryContext(ctx, `SELECT node_id, address, port FROM nodes WHERE last_seen > ? ORDER BY node_id LIMIT 10000`,
		time.Now().Add(-nodeTTL).Unix())
	if err != nil {
		return nil, internalError("get nodes", err)
	}
	defer rows.Close()

	resp := &pb.GetNodesResponse{}
	for rows.Next() {
		n := &pb.Node{}
		if err := rows.Scan(&n.NodeId, &n.Address, &n.Port); err != nil {
			return nil, internalError("get nodes", err)
		}
		resp.Nodes = append(resp.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, internalError("get nodes", err)
	}
	return resp, nil
}

func internalError(op string, err error) error {
	log.Printf("%s: %v", op, err)
	return status.Errorf(codes.Internal, "failed to %s", op)
}
