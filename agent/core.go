package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/laoqiu/open-agent/audit"
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/llm"
	"github.com/laoqiu/open-agent/messager"
	"github.com/laoqiu/open-agent/planner"
)

const (
	historyWindow       = 8 // recent turns fed to the planner
	memoryRetrievalTopK = 3
)

// Process handles one inbound message end-to-end:
//
//	resume a paused flow  OR  plan -> compile a runtime graph -> run it
//
// Every human pause (ask / confirm) is a flow interrupt persisted as a
// checkpoint keyed by sessionID; the next message resumes it. The session is the
// single user-visible unit and is reset by /new.
func (s *SDK) Process(ctx context.Context, msg messager.InMessage) error {
	content := strings.TrimSpace(msg.Content)
	s.log.Info("turn.recv", "session", msg.SessionID, "user", msg.SenderID, "len", len(content))

	if content == "/new" {
		return s.handleNewSession(ctx, msg)
	}

	session, err := s.sessionStore(ctx).Get(ctx, msg.SessionID)
	if err != nil {
		return fmt.Errorf("load session: %w", err)
	}
	if session == nil {
		session = messager.NewSession(msg.SessionID, msg.SenderID)
	}
	rememberTarget(session, msg)

	// Structured card interaction (e.g. form submission): resume the paused flow
	// directly from the submitted slot values, no planning or LLM extraction.
	if msg.Action != nil {
		return s.handleAction(ctx, msg, session)
	}

	// Resume path: a paused flow takes precedence over new planning. The user's
	// message is the resume input (free text for ask, a decision for confirm).
	if s.engine.HasPending(ctx, msg.SessionID) {
		s.log.Info("turn.resume", "session", msg.SessionID)
		out, found, err := s.engine.Resume(ctx, msg.SessionID, content)
		if err != nil {
			return s.fail(ctx, msg, session, content, "恢复流程失败："+err.Error())
		}
		if found {
			s.auditOutcome(ctx, msg, "resume", out, time.Now())
			return s.finishOutcome(ctx, msg, session, content, out)
		}
		// Nothing actually pending (race / cleared): fall through to planning.
		s.log.Debug("turn.resume.miss", "session", msg.SessionID)
	}

	roles := s.guard.UserRoles(ctx, msg.SenderID)

	plan, err := s.planner.Plan(ctx, planner.Input{
		Message:      content,
		History:      s.recentTurns(session),
		Memory:       s.memoryFacts(ctx, session, content),
		Capabilities: s.caps.Visible(msg.SenderID, roles),
		Workflows:    s.workflows.Visible(roles),
	})
	if err != nil {
		s.log.Error("turn.plan.error", "session", msg.SessionID, "err", err)
		return s.fail(ctx, msg, session, content, "抱歉，我暂时无法处理这个请求。")
	}
	s.log.Info("turn.plan", "session", msg.SessionID, "action", plan.Action, "name", plan.Name, "args", len(plan.Args))

	switch plan.Action {
	case planner.ActionRespond:
		reply := strings.TrimSpace(plan.Reply)
		if reply == "" {
			reply = "请问还有什么可以帮你的？"
		}
		return s.finishTurn(ctx, msg, session, content, reply)

	case planner.ActionCapability:
		meta, ok := s.caps.GetForUser(plan.Name, msg.SenderID)
		if !ok {
			return s.finishTurn(ctx, msg, session, content, "暂不支持该操作。")
		}
		if !meta.Meta().AccessibleBy(msg.SenderID, roles) {
			s.logAudit(ctx, msg, audit.TypePermissionDenied, plan.Name, plan.Args, "denied", "role or owner mismatch", time.Now())
			return s.finishTurn(ctx, msg, session, content, "权限不足：你没有执行该操作的权限。")
		}
		return s.startFlow(ctx, msg, session, content, roles, flow.BuildCapabilitySpec(meta.Meta()), plan.Args)

	case planner.ActionWorkflow:
		spec, ok := s.workflows.Get(plan.Name)
		if !ok {
			return s.finishTurn(ctx, msg, session, content, "暂不支持该流程。")
		}
		return s.startFlow(ctx, msg, session, content, roles, spec, plan.Args)

	default:
		return s.finishTurn(ctx, msg, session, content, "请问还有什么可以帮你的？")
	}
}

// handleAction resumes a paused flow from a structured card interaction:
//   - "form_submit": the submitted form values fill the pending collect node's
//     slots directly (no LLM extraction);
//   - "confirm" / "cancel": the button decision resumes the confirm node.
//
// The flow then proceeds (further asks, a confirm gate, or execution).
func (s *SDK) handleAction(ctx context.Context, msg messager.InMessage, session *messager.Session) error {
	act := msg.Action
	s.log.Info("turn.action", "session", msg.SessionID, "type", act.Type, "fields", len(act.FormValue))
	if !s.engine.HasPending(ctx, msg.SessionID) {
		return s.reply(ctx, msg, "该操作已失效，请重新发起。")
	}

	var (
		out       flow.Outcome
		found     bool
		err       error
		userInput string
	)
	switch act.Type {
	case "confirm", "cancel":
		userInput = "（已" + map[string]string{"confirm": "确认", "cancel": "取消"}[act.Type] + "）"
		out, found, err = s.engine.Resume(ctx, msg.SessionID, "/"+act.Type)
	default: // form_submit
		userInput = "（表单提交）"
		out, found, err = s.engine.ResumeForm(ctx, msg.SessionID, act.FormValue)
	}
	if err != nil {
		return s.fail(ctx, msg, session, userInput, "恢复流程失败："+err.Error())
	}
	if !found {
		return s.reply(ctx, msg, "该操作已失效，请重新发起。")
	}
	s.auditOutcome(ctx, msg, "action:"+act.Type, out, time.Now())
	return s.finishOutcome(ctx, msg, session, userInput, out)
}

// startFlow compiles and runs a spec, then surfaces the outcome to the user.
func (s *SDK) startFlow(ctx context.Context, msg messager.InMessage, session *messager.Session, content string, roles []string, spec flow.Spec, args map[string]any) error {
	start := time.Now()
	out, err := s.engine.Start(ctx, spec, msg.SessionID, msg.SenderID, roles, args)
	if err != nil {
		return s.fail(ctx, msg, session, content, "执行失败："+err.Error())
	}
	s.auditOutcome(ctx, msg, spec.Name, out, start)
	return s.finishOutcome(ctx, msg, session, content, out)
}

// finishOutcome persists the turn and replies, choosing a card for human
// interrupts (ask / confirm) and plain text for final replies
// (results, cancellations, errors, text-only channels are handled by the
// messager itself).
func (s *SDK) finishOutcome(ctx context.Context, msg messager.InMessage, session *messager.Session, userInput string, out flow.Outcome) error {
	s.persistTurn(ctx, session, userInput, out.Reply)
	if out.Pending != nil {
		return s.replyCard(ctx, msg, interruptCard(out.Pending))
	}
	return s.reply(ctx, msg, out.Reply)
}

func (s *SDK) handleNewSession(ctx context.Context, msg messager.InMessage) error {
	s.log.Info("turn.new", "session", msg.SessionID, "user", msg.SenderID)
	s.engine.Clear(ctx, msg.SessionID)
	session := messager.NewSession(msg.SessionID, msg.SenderID)
	rememberTarget(session, msg)
	if err := s.sessionStore(ctx).Save(ctx, session); err != nil {
		return err
	}
	return s.reply(ctx, msg, "已开启新对话，历史上下文已清空。")
}

// recentTurns returns the recent conversation as structured messages for the
// planner (most recent historyWindow turns), so prior turns are sent as real
// user/assistant messages rather than concatenated into one prompt.
func (s *SDK) recentTurns(session *messager.Session) []llm.Message {
	msgs := session.Messages
	if len(msgs) > historyWindow {
		msgs = msgs[len(msgs)-historyWindow:]
	}
	out := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		role := llm.RoleUser
		if m.Role == "assistant" {
			role = llm.RoleAssistant
		}
		out = append(out, llm.Message{Role: role, Content: m.Content})
	}
	return out
}

// memoryFacts returns long-term memory hits about the user (top-K), which the
// planner places in its system prompt as background context.
func (s *SDK) memoryFacts(ctx context.Context, session *messager.Session, userInput string) []string {
	mem := s.mem(ctx)
	if mem == nil {
		return nil
	}
	mems, err := mem.Search(ctx, session.UserID, userInput, memoryRetrievalTopK)
	if err != nil || len(mems) == 0 {
		return nil
	}
	out := make([]string, 0, len(mems))
	for _, m := range mems {
		out = append(out, m.Content)
	}
	return out
}

// finishTurn persists the turn and replies.
func (s *SDK) finishTurn(ctx context.Context, msg messager.InMessage, session *messager.Session, userInput, assistantText string) error {
	s.persistTurn(ctx, session, userInput, assistantText)
	return s.reply(ctx, msg, assistantText)
}

// fail persists the turn with an error reply and sends it.
func (s *SDK) fail(ctx context.Context, msg messager.InMessage, session *messager.Session, userInput, assistantText string) error {
	return s.finishTurn(ctx, msg, session, userInput, assistantText)
}

// persistAssistant records a server-initiated assistant message (a proactive
// push / async result) in the session history. There is no paired user turn.
func (s *SDK) persistAssistant(ctx context.Context, session *messager.Session, assistantText string) {
	now := time.Now()
	session.Messages = append(session.Messages,
		messager.Message{Role: "assistant", Content: assistantText, Timestamp: now},
	)
	session.MessageCount++
	session.UpdatedAt = now
	_ = s.sessionStore(ctx).Save(ctx, session)
}

func (s *SDK) persistTurn(ctx context.Context, session *messager.Session, userInput, assistantText string) {
	now := time.Now()
	session.Messages = append(session.Messages,
		messager.Message{Role: "user", Content: userInput, Timestamp: now},
		messager.Message{Role: "assistant", Content: assistantText, Timestamp: now},
	)
	session.MessageCount += 2
	session.UpdatedAt = now
	_ = s.sessionStore(ctx).Save(ctx, session)
}

// rememberTarget snapshots the inbound delivery target onto the session so the
// agent can later push server-initiated messages (async results, callbacks) to
// this conversation. Empty inbound targets are ignored to avoid clobbering a
// good snapshot (e.g. for system-built messages).
func rememberTarget(session *messager.Session, msg messager.InMessage) {
	if msg.ReceiverID == "" {
		return
	}
	session.Channel = msg.Channel
	session.ReceiverID = msg.ReceiverID
	session.ReceiverType = msg.ReceiverType
}

func (s *SDK) reply(ctx context.Context, msg messager.InMessage, text string) error {
	return s.sendText(ctx, messager.OutTargetFromInMessage(msg), text)
}

func (s *SDK) replyCard(ctx context.Context, msg messager.InMessage, card messager.Card) error {
	return s.sendCard(ctx, messager.OutTargetFromInMessage(msg), card)
}

func (s *SDK) sendText(ctx context.Context, target messager.OutTarget, text string) error {
	if s.messager == nil {
		return nil
	}
	s.log.Debug("turn.reply", "session", target.SessionID, "len", len(text))
	if err := s.messager.SendTextMessage(ctx, target, text); err != nil {
		s.log.Error("turn.reply.error", "session", target.SessionID, "err", err)
		return err
	}
	return nil
}

func (s *SDK) sendCard(ctx context.Context, target messager.OutTarget, card messager.Card) error {
	if s.messager == nil {
		return nil
	}
	s.log.Debug("turn.reply.card", "session", target.SessionID, "kind", card.Kind, "fields", len(card.Fields))
	if err := s.messager.SendCardMessage(ctx, target, card); err != nil {
		s.log.Error("turn.reply.error", "session", target.SessionID, "err", err)
		return err
	}
	return nil
}

// auditOutcome records a flow outcome (pending or finished).
func (s *SDK) auditOutcome(ctx context.Context, msg messager.InMessage, target string, out flow.Outcome, start time.Time) {
	status := out.Status
	if out.Pending != nil {
		status = "pending"
	}
	s.logAudit(ctx, msg, audit.TypeWorkflowTrigger, target, nil, status, truncate(out.Reply, 200), start)
}

func (s *SDK) logAudit(ctx context.Context, msg messager.InMessage, typ, target string, params map[string]any, status, summary string, start time.Time) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Log(ctx, audit.AuditEvent{
		SessionID:     msg.SessionID,
		UserID:        msg.SenderID,
		Type:          typ,
		TargetName:    target,
		InputParams:   params,
		ResultStatus:  status,
		ResultSummary: summary,
		DurationMs:    time.Since(start).Milliseconds(),
		Timestamp:     time.Now(),
	})
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
