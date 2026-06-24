// Command tunnel-client demonstrates how an internal-network PC dials out to the
// public agent server, registers local capabilities over a gRPC bidirectional
// stream, and executes REQUISITION tasks pushed by the server (reverse RPC).
//
// Obtain a capability token from the SDK (GenerateCapabilityToken) for the
// owning user, then pass it when starting this client.
//
// Usage:
//
//	# On the public server host (or in-process with the agent):
//	#   sdk.ServeTunnel(ctx, ":50051") with Auth.JWTSecret configured
//	#   token, _ := sdk.GenerateCapabilityToken("user-123")
//	#
//	# On the internal PC:
//	go run ./examples/tunnel-client --addr public.example.com:50051 --token <jwt>
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/tunnel"
)

var (
	addr, token string
)

// pcFileRead is a demo local capability exposed over the tunnel.
type pcFileRead struct{}

func (c *pcFileRead) Meta() capability.Meta {
	return capability.Meta{
		Name:        "file.read",
		Description: "从用户的本地机器读取文件内容",
		Params: []capability.ParamSpec{
			{Name: "path", Description: "文件路径", Type: "string", Required: true},
		},
		SkipConfirm: true,
	}
}

func (c *pcFileRead) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	path, _ := params["path"].(string)
	if path == "" {
		return capability.Result{IsError: true, ErrorMsg: "path is required"}, nil
	}
	return capability.Result{Data: fmt.Sprintf("[demo] would read %q on local PC", path)}, nil
}

func main() {
	flag.StringVar(&addr, "addr", "127.0.0.1:50051", "public tunnel server address (host:port)")
	flag.StringVar(&token, "token", "", "capability JWT from SDK.GenerateCapabilityToken (required)")
	flag.Parse()
	if token == "" {
		log.Fatal("--token is required (issue via SDK.GenerateCapabilityToken)")
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	client := tunnel.NewClient(addr,
		tunnel.WithToken(token),
		tunnel.WithClientLogger(logger),
	)

	if err := client.RegisterCapability(&pcFileRead{}); err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Printf("connecting to tunnel server %s …", addr)
	if err := client.Run(ctx); err != nil && err != context.Canceled {
		log.Fatalf("tunnel client: %v", err)
	}
}
