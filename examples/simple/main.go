// Command simple wires the SDK with a real LLM and the Feishu messager, then
// serves inbound Feishu messages over a WebSocket long connection. It registers
// the leave.create capability and the expense_approval workflow so you can
// exercise multi-turn slot filling and the confirm / approve human-in-the-loop
// interrupts from a real chat.
//
// Fill in the LLM and Feishu credentials below, then:
//
//	go run ./examples/simple
package main

import (
	"context"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/laoqiu/open-agent/agent"
	"github.com/laoqiu/open-agent/capability/builtin"
	"github.com/laoqiu/open-agent/messager/feishu"
)

func main() {
	// Debug 级别的结构化日志：打印关键节点（收到消息/规划结果/流程
	// 启动·中断·完成/能力执行/actor 生命周期），便于调通 MVP。
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))

	sdk, err := agent.NewSDK(agent.Config{
		LLM: agent.LLMConfig{
			Provider: "ollama",
			Model:    "qwen3:32b",
			BaseURL:  "http://127.0.0.1:11434",
		},
		Auth: agent.AuthConfig{
			JWTSecret: "simple-test-authkey",
		},
		Logger: logger,
	})
	if err != nil {
		log.Fatalf("NewSDK: %v", err)
	}

	if err := sdk.RegisterCapability(&builtin.LeaveCreate{}); err != nil {
		log.Fatal(err)
	}
	if err := sdk.RegisterCapability(&builtin.ExpenseSubmit{}); err != nil {
		log.Fatal(err)
	}
	if err := sdk.RegisterCapability(&builtin.VolcDeployTrigger{
		WebhookURL: "https://cp.volces.com/v2/webhook/onaQ-icniXi3BsGzWZXSImQNxNMZWSLjPs-FRF-X_vMJZ_TCiI6rLw-BJjA?workspaceId=7246382db9984e04b61fc0f381613b3a&pipelineId=be4bb39457904d0688cbf769d05d5c72",
	}); err != nil {
		log.Fatal(err)
	}
	if err := sdk.RegisterWorkflow(builtin.ExpenseApprovalWorkflow()); err != nil {
		log.Fatal(err)
	}

	// 填入飞书自建应用凭证（开发者后台 -> 凭证与基础信息）。
	m := feishu.New(feishu.Config{
		AppID:     "cli_aaa3ad80737adcd6", // cli_xxxxxxxx
		AppSecret: "OWE1pZJGEHHI6gTjXMlGnbXODUPqLz6Y",
	})
	m.SetLogger(logger.With("component", "feishu"))
	sdk.AttachMessager(m)

	// Graceful shutdown on Ctrl+C / SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Println("agent 已启动，正在通过飞书长连接接收消息… (Ctrl+C 退出)")
	if err := sdk.Run(ctx); err != nil && err != context.Canceled {
		log.Fatalf("run: %v", err)
	}
}
