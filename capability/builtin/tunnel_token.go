package builtin

import (
	"context"
	"fmt"
	"time"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/security"
)

// TunnelTokenCreate issues a capability-tunnel JWT for the invoking user so they
// can authenticate an internal-network client (Authorization: Bearer <token>).
type TunnelTokenCreate struct {
	Issuer *security.CapabilityTokenIssuer
}

func (c *TunnelTokenCreate) Meta() capability.Meta {
	return capability.Meta{
		Name: "tunnel.token.create",
		Description: "生成内网穿透隧道鉴权 Token。当用户需要在本地 PC 上运行 tunnel-client、" +
			"连接公网 agent 并注册本地能力时使用。Token 仅对当前用户本人有效。",
		SkipConfirm: true,
	}
}

func (c *TunnelTokenCreate) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	userID, _ := params["__user_id"].(string)
	if userID == "" {
		return capability.Result{IsError: true, ErrorMsg: "无法识别当前用户"}, nil
	}
	if c.Issuer == nil {
		return capability.Result{IsError: true, ErrorMsg: "隧道鉴权未配置（需设置 Auth.JWTSecret）"}, nil
	}

	token, err := c.Issuer.Issue(userID)
	if err != nil {
		return capability.Result{IsError: true, ErrorMsg: err.Error()}, nil
	}

	ttl := security.DefaultCapabilityTokenTTL
	days := int(ttl / (24 * time.Hour))
	return capability.Result{Data: fmt.Sprintf(
		"隧道鉴权 Token 已生成（有效期 %d 天，仅本人可用）：\n\n%s\n\n"+
			"请在内网 PC 上执行：\ngo run ./examples/tunnel-client --addr <server> --token <上述 Token>",
		days, token,
	)}, nil
}
