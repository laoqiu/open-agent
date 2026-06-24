package tunnel

import (
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel/pb"
)

// tunnelConn owns one bidirectional gRPC stream from an internal-network client.
// Outbound frames are serialized through outbound; inbound RESPONSE frames are
// matched to pending Execute calls by msg_id.
type tunnelConn struct {
	server   *TunnelServer
	stream   pb.TunnelService_ConnectTunnelServer
	userID   string
	outbound chan *pb.Message
	pending  sync.Map // msgID string -> chan capability.Result
	caps     []string
	log      *slog.Logger

	alive atomic.Bool
	once  sync.Once
}

func newTunnelConn(s *TunnelServer, stream pb.TunnelService_ConnectTunnelServer, userID string) *tunnelConn {
	c := &tunnelConn{
		server:   s,
		stream:   stream,
		userID:   userID,
		outbound: make(chan *pb.Message, 32),
		log:      s.log.With("component", "tunnel.conn", "user", userID),
	}
	c.alive.Store(true)
	go c.sendLoop()
	return c
}

func (c *tunnelConn) sendLoop() {
	for msg := range c.outbound {
		if err := c.stream.Send(msg); err != nil {
			c.log.Debug("tunnel send failed", "err", err, "msg_id", msg.GetMsgId())
			c.close()
			return
		}
	}
}

func (c *tunnelConn) send(msg *pb.Message) bool {
	if !c.alive.Load() {
		return false
	}
	select {
	case c.outbound <- msg:
		return true
	default:
		// Back-pressure: block briefly rather than drop requisitions.
		c.outbound <- msg
		return true
	}
}

func (c *tunnelConn) registerPending(msgID string, ch chan capability.Result) {
	c.pending.Store(msgID, ch)
}

func (c *tunnelConn) unregisterPending(msgID string) {
	c.pending.Delete(msgID)
}

func (c *tunnelConn) deliverResponse(msg *pb.Message) {
	raw, ok := c.pending.Load(msg.GetMsgId())
	if !ok {
		c.log.Debug("orphan tunnel response", "msg_id", msg.GetMsgId())
		return
	}
	ch := raw.(chan capability.Result)
	var body responsePayload
	if err := json.Unmarshal(msg.GetPayload(), &body); err != nil {
		ch <- capability.Result{IsError: true, ErrorMsg: "invalid response payload: " + err.Error()}
		return
	}
	ch <- body.toResult()
}

func (c *tunnelConn) close() {
	c.once.Do(func() {
		c.alive.Store(false)
		close(c.outbound)
		c.pending.Range(func(key, value any) bool {
			ch := value.(chan capability.Result)
			ch <- capability.Result{IsError: true, ErrorMsg: "tunnel disconnected"}
			c.pending.Delete(key)
			return true
		})
		if len(c.caps) > 0 {
			c.log.Info("tunnel disconnected", "capabilities", c.caps)
		}
	})
}
