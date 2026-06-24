package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel/pb"
)

// Client dials out to the public TunnelServer, registers local capabilities, and
// processes inbound REQUISITION tasks until the stream ends.
type Client struct {
	addr     string
	token    string
	caps     map[string]capability.Capability
	log      *slog.Logger
	dialOpts []grpc.DialOption
}

// clientSession serializes outbound stream writes for one ConnectTunnel call.
type clientSession struct {
	stream   pb.TunnelService_ConnectTunnelClient
	outbound chan *pb.Message
	alive    atomic.Bool
	once     sync.Once
}

func newClientSession(stream pb.TunnelService_ConnectTunnelClient) *clientSession {
	s := &clientSession{
		stream:   stream,
		outbound: make(chan *pb.Message, 32),
	}
	s.alive.Store(true)
	go s.sendLoop()
	return s
}

func (s *clientSession) sendLoop() {
	for msg := range s.outbound {
		if err := s.stream.Send(msg); err != nil {
			s.close()
			return
		}
	}
}

func (s *clientSession) send(msg *pb.Message) bool {
	if !s.alive.Load() {
		return false
	}
	select {
	case s.outbound <- msg:
		return true
	default:
		select {
		case s.outbound <- msg:
			return true
		default:
			return false
		}
	}
}

func (s *clientSession) close() {
	s.once.Do(func() {
		s.alive.Store(false)
		close(s.outbound)
	})
}

// ClientOption configures the tunnel client.
type ClientOption func(*Client)

// WithClientLogger attaches a logger.
func WithClientLogger(l *slog.Logger) ClientOption {
	return func(c *Client) {
		if l != nil {
			c.log = l
		}
	}
}

// WithToken sets the Bearer JWT presented in gRPC metadata on ConnectTunnel.
func WithToken(token string) ClientOption {
	return func(c *Client) { c.token = strings.TrimSpace(token) }
}

// WithDialOptions appends gRPC dial options (TLS, authority, etc.).
func WithDialOptions(opts ...grpc.DialOption) ClientOption {
	return func(c *Client) { c.dialOpts = append(c.dialOpts, opts...) }
}

// NewClient targets addr (host:port) on the public server.
func NewClient(addr string, opts ...ClientOption) *Client {
	c := &Client{
		addr:     addr,
		caps:     make(map[string]capability.Capability),
		log:      slog.Default().With("component", "tunnel.client"),
		dialOpts: []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// RegisterCapability adds a local capability to expose over the tunnel. Must be
// called before Run. One REGISTER frame is sent per capability on connect.
func (c *Client) RegisterCapability(cap capability.Capability) error {
	if cap == nil {
		return fmt.Errorf("tunnel client: capability must not be nil")
	}
	meta := cap.Meta()
	if meta.Name == "" {
		return fmt.Errorf("tunnel client: capability name required")
	}
	c.caps[meta.Name] = cap
	return nil
}

// Run dials the server, opens the bidirectional stream, sends REGISTER frames,
// and blocks serving REQUISITION tasks until ctx is cancelled or the stream ends.
func (c *Client) Run(ctx context.Context) error {
	if len(c.caps) == 0 {
		return fmt.Errorf("tunnel client: no capabilities registered")
	}

	if c.token == "" {
		return fmt.Errorf("tunnel client: bearer token required")
	}

	conn, err := grpc.NewClient(c.addr, c.dialOpts...)
	if err != nil {
		return fmt.Errorf("tunnel client dial: %w", err)
	}
	defer conn.Close()

	tunnel := pb.NewTunnelServiceClient(conn)
	streamCtx := metadata.NewOutgoingContext(ctx, BearerMetadata(c.token))
	stream, err := tunnel.ConnectTunnel(streamCtx)
	if err != nil {
		return fmt.Errorf("tunnel client connect: %w", err)
	}

	sess := newClientSession(stream)
	defer sess.close()

	for name, cap := range c.caps {
		meta := cap.Meta()
		payload, err := json.Marshal(registerPayload{
			Name:          meta.Name,
			Description:   meta.Description,
			Params:        meta.Params,
			RequiredRoles: meta.RequiredRoles,
			SkipConfirm:   meta.SkipConfirm,
		})
		if err != nil {
			return err
		}
		sess.send(&pb.Message{
			MsgId:   name,
			Type:    pb.MessageType_REGISTER,
			Payload: payload,
		})
		c.log.Info("capability registered on tunnel", "name", name)
	}

	for {
		msg, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if msg.GetType() != pb.MessageType_REQUISITION {
			continue
		}

		go c.handleRequisition(ctx, sess, msg)
	}
}

func (c *Client) handleRequisition(ctx context.Context, sess *clientSession, msg *pb.Message) {
	var req requisitionPayload
	if len(msg.GetPayload()) > 0 {
		if err := json.Unmarshal(msg.GetPayload(), &req); err != nil {
			c.sendResponse(sess, msg.GetMsgId(), capability.Result{
				IsError:  true,
				ErrorMsg: "invalid requisition payload: " + err.Error(),
			})
			return
		}
	}

	cap, ok := c.caps[req.Capability]
	if !ok {
		c.sendResponse(sess, msg.GetMsgId(), capability.Result{
			IsError:  true,
			ErrorMsg: "unknown capability: " + req.Capability,
		})
		return
	}

	result, err := cap.Execute(ctx, req.Params)
	if err != nil {
		c.sendResponse(sess, msg.GetMsgId(), capability.Result{
			IsError:  true,
			ErrorMsg: err.Error(),
		})
		return
	}
	c.sendResponse(sess, msg.GetMsgId(), result)
}

func (c *Client) sendResponse(sess *clientSession, msgID string, result capability.Result) {
	body, err := json.Marshal(responsePayload{
		Data:     result.Data,
		IsError:  result.IsError,
		ErrorMsg: result.ErrorMsg,
	})
	if err != nil {
		c.log.Warn("marshal response failed", "err", err, "msg_id", msgID)
		return
	}
	sess.send(&pb.Message{
		MsgId:   msgID,
		Type:    pb.MessageType_RESPONSE,
		Payload: body,
	})
}
