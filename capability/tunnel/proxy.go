package tunnel

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel/pb"
)

// TunnelProxy implements capability.Capability by forwarding Execute calls over
// a long-lived reverse-RPC tunnel to an internal-network client.
type TunnelProxy struct {
	meta    capability.Meta
	conn    *tunnelConn
	timeout time.Duration
}

// Meta returns the capability metadata supplied at REGISTER time.
func (p *TunnelProxy) Meta() capability.Meta { return p.meta }

// Execute serializes params to JSON, dispatches a REQUISITION frame on the
// tunnel stream, and blocks until the client returns a matching RESPONSE or
// the call times out.
func (p *TunnelProxy) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	if p.conn == nil || !p.conn.alive.Load() {
		return capability.Result{IsError: true, ErrorMsg: "tunnel disconnected"}, nil
	}

	payload, err := json.Marshal(requisitionPayload{
		Capability: p.meta.Name,
		Params:     params,
	})
	if err != nil {
		return capability.Result{}, err
	}

	msgID := uuid.NewString()
	respCh := make(chan capability.Result, 1)
	p.conn.registerPending(msgID, respCh)
	defer p.conn.unregisterPending(msgID)

	msg := &pb.Message{
		MsgId:   msgID,
		Type:    pb.MessageType_REQUISITION,
		Payload: payload,
	}
	if !p.conn.send(msg) {
		return capability.Result{IsError: true, ErrorMsg: "tunnel disconnected"}, nil
	}

	timeout := p.timeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case result := <-respCh:
		return result, nil
	case <-timer.C:
		return capability.Result{IsError: true, ErrorMsg: "tunnel call timed out"}, nil
	case <-ctx.Done():
		return capability.Result{}, ctx.Err()
	}
}
