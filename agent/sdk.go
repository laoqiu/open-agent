package agent

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/redis/go-redis/v9"
	"github.com/smallnest/langgraphgo/graph"

	"github.com/laoqiu/open-agent/audit"
	"github.com/laoqiu/open-agent/capability"
	"github.com/laoqiu/open-agent/capability/builtin"
	"github.com/laoqiu/open-agent/capability/tunnel"
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/llm"
	"github.com/laoqiu/open-agent/memory"
	"github.com/laoqiu/open-agent/messager"
	"github.com/laoqiu/open-agent/planner"
	"github.com/laoqiu/open-agent/security"
)

// SDK is the single object business code assembles and the agent runtime itself:
// it owns the registries, planner, flow engine, session store and security, and
// it is the inbound message handler (SDK.Process). One turn either resumes a
// paused flow or plans -> compiles a runtime graph -> runs it.
type SDK struct {
	cfg Config

	caps      *capability.Registry
	workflows *flow.Workflows
	engine    *flow.Engine
	planner   *planner.Planner
	sessions  messager.SessionStore
	roles     *security.MemoryRoleStore
	guard     *security.PermissionGuard
	audit     audit.AuditLogger
	memory    memory.LongTermMemory
	messager  messager.Messager
	pool      *Pool
	rdb       *redis.Client
	log       *slog.Logger
	tokens    *security.CapabilityTokenIssuer
	jwtAuth   *security.JWTVerifier
}

// NewSDK builds an SDK from config: LLM client, capability + workflow
// registries, an LLM planner, the flow engine (with a file-backed checkpoint
// store for interrupt/resume), session store, memory, audit and security.
func NewSDK(cfg Config) (*SDK, error) {
	cfg = cfg.withDefaults()

	llmClient, err := llm.NewGoAIClient(llm.GoAIConfig{
		Provider: cfg.LLM.Provider,
		Model:    cfg.LLM.Model,
		APIKey:   cfg.LLM.APIKey,
		BaseURL:  cfg.LLM.BaseURL,
	})
	if err != nil {
		return nil, err
	}

	var sessions messager.SessionStore
	var rdb *redis.Client
	if cfg.Redis.Addr != "" {
		rdb = redis.NewClient(&redis.Options{
			Addr:     cfg.Redis.Addr,
			Password: cfg.Redis.Password,
			DB:       cfg.Redis.DB,
		})
		sessions = messager.NewRedisSessionStore(rdb)
	} else {
		sessions = messager.NewMemorySessionStore()
	}

	auditLogger, err := audit.NewFileLogger(filepath.Join("data", "audit", "audit.jsonl"))
	if err != nil {
		return nil, err
	}

	roleStore := security.NewMemoryRoleStore()
	caps := capability.NewRegistry()
	plan := planner.New(llmClient)

	cpStore, err := graph.NewFileCheckpointStore(filepath.Join("data", "flow", "checkpoints"))
	if err != nil {
		return nil, err
	}

	lg := cfg.Logger
	if lg == nil {
		lg = slog.Default()
	}

	engine := flow.NewEngine(flow.NewCompiler(caps, plan), cpStore)
	engine.SetLogger(lg.With("component", "flow"))

	sdk := &SDK{
		cfg:       cfg,
		caps:      caps,
		workflows: flow.NewWorkflows(),
		engine:    engine,
		planner:   plan,
		sessions:  sessions,
		roles:     roleStore,
		guard:     security.NewPermissionGuard(roleStore),
		audit:     auditLogger,
		memory:    memory.NewMarkdownFileMemory(cfg.Memory.DataDir),
		rdb:       rdb,
		log:       lg.With("component", "agent"),
	}
	if cfg.Auth.JWTSecret != "" {
		sdk.tokens = security.NewCapabilityTokenIssuer(cfg.Auth.JWTSecret, 0)
		sdk.jwtAuth = security.NewJWTVerifier(cfg.Auth.JWTSecret)
		if err := sdk.caps.Register(&builtin.TunnelTokenCreate{Issuer: sdk.tokens}); err != nil {
			return nil, err
		}
	}
	// The per-user actor pool wraps the turn handler: inbound messages are
	// routed by user and serialized per user, with per-actor session/memory
	// caches over the shared backends.
	sdk.pool = newPool(sdk.Process, sdk.sessions, sdk.memory, cfg.Pool.IdleTTL, cfg.Pool.QueueSize)
	sdk.pool.log = lg.With("component", "pool")
	return sdk, nil
}

// RegisterCapability adds a capability the planner can select.
func (s *SDK) RegisterCapability(c capability.Capability) error { return s.caps.Register(c) }

// GenerateCapabilityToken issues a JWT for userID so an internal-network client
// can authenticate when opening a tunnel (Authorization: Bearer <token>).
// End users can also obtain a token via the tunnel.token.create capability.
func (s *SDK) GenerateCapabilityToken(userID string) (string, error) {
	if s.tokens == nil {
		return "", fmt.Errorf("agent: Auth.JWTSecret is not configured")
	}
	return s.tokens.Issue(userID)
}

// RegisterWorkflow adds a named workflow Spec the planner can trigger.
func (s *SDK) RegisterWorkflow(meta flow.WorkflowMeta, spec flow.Spec) error {
	return s.workflows.Register(meta, spec)
}

// AttachMessager wires a messager: inbound messages are routed through the
// per-user actor pool (which serializes each user's turns) into SDK.Process, and
// the SDK uses this messager to send replies.
func (s *SDK) AttachMessager(m messager.Messager) {
	s.messager = m
	m.OnMessage(s.pool.Route)
}

// Roles returns the in-memory role store for configuring user roles.
func (s *SDK) Roles() *security.MemoryRoleStore { return s.roles }

// Capabilities returns the capability registry (for advanced wiring).
func (s *SDK) Capabilities() *capability.Registry { return s.caps }

// ServeTunnel listens on addr for internal-network clients and dynamically
// registers remote capabilities into the existing registry (reverse RPC).
// It blocks until ctx is cancelled, then gracefully stops the gRPC server.
func (s *SDK) ServeTunnel(ctx context.Context, addr string, opts ...tunnel.ServerOption) error {
	if s.jwtAuth == nil {
		return fmt.Errorf("agent: Auth.JWTSecret is required for ServeTunnel")
	}
	all := append([]tunnel.ServerOption{
		tunnel.WithLogger(s.log.With("component", "tunnel")),
		tunnel.WithAuth(s.jwtAuth),
	}, opts...)
	ts := tunnel.NewServer(s.caps, all...)
	errCh := make(chan error, 1)
	go func() { errCh <- ts.Listen(addr) }()
	select {
	case <-ctx.Done():
		ts.Stop()
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

// Redis returns the Redis client, or nil when running in-memory.
func (s *SDK) Redis() *redis.Client { return s.rdb }

// Pool returns the per-user actor pool (observability / advanced control).
func (s *SDK) Pool() *Pool { return s.pool }

// Run starts the SDK and reclaims the actor pool on exit. When a messager is
// attached it runs its EventHandler (blocking); otherwise it blocks until the
// context is cancelled.
func (s *SDK) Run(ctx context.Context) error {
	defer s.pool.Shutdown()
	if s.messager != nil {
		return s.messager.EventHandler(ctx)
	}
	<-ctx.Done()
	return ctx.Err()
}
