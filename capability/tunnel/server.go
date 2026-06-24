package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel/pb"
	"github.com/laoqiu/open-agent/security"
)

const defaultCallTimeout = 15 * time.Second

// TunnelServer accepts outbound gRPC connections from internal-network clients
// and dynamically registers TunnelProxy capabilities into an existing Registry.
type TunnelServer struct {
	pb.UnimplementedTunnelServiceServer

	registry *capability.Registry
	log      *slog.Logger
	timeout  time.Duration
	auth     *security.JWTVerifier
	grpc     *grpc.Server
}

// ServerOption configures a TunnelServer.
type ServerOption func(*TunnelServer)

// WithCallTimeout sets the REQUISITION round-trip timeout used by proxies.
func WithCallTimeout(d time.Duration) ServerOption {
	return func(s *TunnelServer) { s.timeout = d }
}

// WithLogger attaches a structured logger.
func WithLogger(l *slog.Logger) ServerOption {
	return func(s *TunnelServer) {
		if l != nil {
			s.log = l
		}
	}
}

// NewServer builds a TunnelServer that registers remote capabilities into reg.
// The existing Registry API is used unchanged (Register only).
func NewServer(reg *capability.Registry, opts ...ServerOption) *TunnelServer {
	s := &TunnelServer{
		registry: reg,
		log:      slog.Default().With("component", "tunnel.server"),
		timeout:  defaultCallTimeout,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// GRPCServer returns the underlying grpc.Server after Listen, or nil before.
func (s *TunnelServer) GRPCServer() *grpc.Server { return s.grpc }

// Listen starts a gRPC listener on addr and serves TunnelService.
func (s *TunnelServer) Listen(addr string, grpcOpts ...grpc.ServerOption) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("tunnel: listen %s: %w", addr, err)
	}
	s.grpc = grpc.NewServer(grpcOpts...)
	pb.RegisterTunnelServiceServer(s.grpc, s)
	s.log.Info("tunnel server listening", "addr", addr)
	return s.grpc.Serve(ln)
}

// Serve registers TunnelService on an existing grpc.Server (for co-hosting).
func (s *TunnelServer) Serve(gs *grpc.Server) {
	s.grpc = gs
	pb.RegisterTunnelServiceServer(gs, s)
}

// Stop gracefully stops the gRPC server when Listen was used.
func (s *TunnelServer) Stop() {
	if s.grpc != nil {
		s.grpc.GracefulStop()
	}
}

// ConnectTunnel implements the bidirectional reverse-RPC stream.
func (s *TunnelServer) ConnectTunnel(stream pb.TunnelService_ConnectTunnelServer) error {
	userID, err := s.authenticateStream(stream.Context())
	if err != nil {
		s.log.Warn("tunnel auth rejected", "err", err)
		return err
	}

	conn := newTunnelConn(s, stream, userID)
	defer conn.close()

	s.log.Info("tunnel client connected", "user", userID)
	for {
		msg, err := stream.Recv()
		if err != nil {
			if err != io.EOF {
				s.log.Debug("tunnel recv ended", "err", err)
			}
			return err
		}
		switch msg.GetType() {
		case pb.MessageType_REGISTER:
			if err := s.handleRegister(conn, msg); err != nil {
				s.log.Warn("tunnel register failed", "err", err, "msg_id", msg.GetMsgId())
			}
		case pb.MessageType_RESPONSE:
			conn.deliverResponse(msg)
		default:
			s.log.Debug("tunnel ignored frame", "type", msg.GetType(), "msg_id", msg.GetMsgId())
		}
	}
}

func (s *TunnelServer) handleRegister(conn *tunnelConn, msg *pb.Message) error {
	var reg registerPayload
	if err := json.Unmarshal(msg.GetPayload(), &reg); err != nil {
		return fmt.Errorf("decode register payload: %w", err)
	}
	if reg.Name == "" {
		return fmt.Errorf("register payload missing name")
	}

	meta := capability.Meta{
		Name:          reg.Name,
		Description:   reg.Description,
		Params:        reg.Params,
		RequiredRoles: reg.RequiredRoles,
		SkipConfirm:   reg.SkipConfirm,
		OwnerID:       conn.userID,
	}
	proxy := &TunnelProxy{
		meta:    meta,
		conn:    conn,
		timeout: s.timeout,
	}
	if err := s.registry.Register(proxy); err != nil {
		return err
	}
	conn.caps = append(conn.caps, reg.Name)
	s.log.Info("tunnel capability registered", "name", reg.Name, "user", conn.userID)
	return nil
}

// ServeOnListener is a test helper: serve on an existing net.Listener.
func (s *TunnelServer) ServeOnListener(ctx context.Context, ln net.Listener, grpcOpts ...grpc.ServerOption) error {
	s.grpc = grpc.NewServer(grpcOpts...)
	pb.RegisterTunnelServiceServer(s.grpc, s)
	errCh := make(chan error, 1)
	go func() { errCh <- s.grpc.Serve(ln) }()
	select {
	case <-ctx.Done():
		s.grpc.GracefulStop()
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}
