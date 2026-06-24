// Package feishu implements the Messager interface as a thin wrapper over the
// larksuite oapi-sdk-go v3 high-level channel module, which handles dedup,
// policy, media upload, and streaming reply throttling for us.
package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	"github.com/larksuite/oapi-sdk-go/v3/channel"
	chtypes "github.com/larksuite/oapi-sdk-go/v3/channel/types"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkcardkit "github.com/larksuite/oapi-sdk-go/v3/service/cardkit/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/laoqiu/open-agent/messager"
)

// Config holds the Feishu app credentials.
type Config struct {
	AppID     string
	AppSecret string
}

// Messager is the Feishu implementation of messager.Messager.
type Messager struct {
	cli     *lark.Client
	ch      chtypes.Channel
	handler messager.InboundHandler
	log     *slog.Logger
}

// New creates a Feishu messager backed by the channel module.
//
// The ws client MUST be built with an event dispatcher: the channel module
// registers its inbound handlers onto wsClient.EventHandler(), and the ws client
// dereferences that dispatcher on every incoming frame. Without it, the first
// message panics with a nil-pointer dereference inside dispatcher.Do.
func New(cfg Config) *Messager {
	client := lark.NewClient(cfg.AppID, cfg.AppSecret)
	handler := dispatcher.NewEventDispatcher("", "")
	wsClient := larkws.NewClient(cfg.AppID, cfg.AppSecret, larkws.WithEventHandler(handler))
	return &Messager{cli: client, ch: channel.NewChannel(client, wsClient), log: slog.Default()}
}

// SetLogger sets the logger for this messager (default: slog.Default).
func (m *Messager) SetLogger(l *slog.Logger) { m.log = l }

func (m *Messager) OnMessage(handler messager.InboundHandler) {
	m.handler = handler
	m.ch.OnMessage(func(ctx context.Context, msg *chtypes.NormalizedMessage) error {
		if m.handler == nil {
			return nil
		}
		return m.handler(ctx, toInMessage(msg))
	})
	// Card interactions (e.g. form submissions, confirm/cancel buttons) flow
	// through the same handler as a structured InMessage, so they share per-user
	// serialization and resume.
	//
	// They are processed ASYNCHRONOUSLY: a card.action.trigger callback must be
	// answered quickly or the button stays in a loading state, but a turn may run
	// an LLM and a capability. We return immediately (clearing the button) and
	// deliver the result as a separate message. The callback's ctx is cancelled
	// once we return, so the background turn uses a detached context.
	m.ch.OnCardAction(func(ctx context.Context, ev *chtypes.CardActionEvent) error {
		if m.handler == nil {
			return nil
		}
		msg := toCardActionInMessage(ev)
		go func() {
			bg, cancel := context.WithTimeout(context.Background(), cardActionTimeout)
			defer cancel()
			if err := m.handler(bg, msg); err == nil {
				m.disableCardButtons(ctx, ev)
			}
		}()
		return nil
	})
}

// cardActionTimeout bounds the detached background processing of a card action.
const cardActionTimeout = 2 * time.Minute

// HTTPHandler is unused: the Feishu channel uses WebSocket long connection.
func (m *Messager) HTTPHandler() http.Handler { return nil }

// EventHandler starts the WebSocket long connection and blocks until ctx is
// cancelled or the connection fails fatally.
//
// The underlying ws client's Start ends in `select{}` and never observes
// ctx.Done(), so we run it in a goroutine and close the channel (which closes
// the ws connection) when ctx is cancelled — otherwise Ctrl+C / SIGTERM could
// not stop the process.
func (m *Messager) EventHandler(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() { errCh <- m.ch.Start(ctx) }()
	select {
	case <-ctx.Done():
		_ = m.ch.Stop(context.Background())
		return ctx.Err()
	case err := <-errCh:
		return err
	}
}

func (m *Messager) SendTextMessage(ctx context.Context, t messager.OutTarget, text string) error {
	_, err := m.ch.Send(ctx, &chtypes.SendInput{
		ChatID:         t.ReceiverID,
		Markdown:       text,
		ReplyMessageID: t.ReplyMessageID,
	})
	return err
}

// SendCardMessage creates a Cardkit card entity (JSON 2.0) and sends it by
// card_id so the message can later be resolved via IdConvert for partial updates.
func (m *Messager) SendCardMessage(ctx context.Context, t messager.OutTarget, card messager.Card) error {
	req := larkcardkit.NewCreateCardReqBuilder().
		Body(larkcardkit.NewCreateCardReqBodyBuilder().
			Type("card_json").
			Data(buildLarkCard(card)).
			Build()).
		Build()
	resp, err := m.cli.Cardkit.V1.Card.Create(ctx, req)
	if err != nil {
		return fmt.Errorf("create card entity: %w", err)
	}
	if resp == nil || !resp.Success() || resp.Data == nil || resp.Data.CardId == nil {
		code, msg := 0, ""
		if resp != nil {
			code, msg = resp.Code, resp.Msg
		}
		return fmt.Errorf("create card entity failed: code=%d msg=%s", code, msg)
	}
	cardBytes, err := json.Marshal(map[string]any{
		"type": "card",
		"data": map[string]any{
			"card_id": *resp.Data.CardId,
		},
	})
	if err != nil {
		return fmt.Errorf("marshal card message: %w", err)
	}
	_, err = m.ch.Send(ctx, &chtypes.SendInput{
		ChatID:         t.ReceiverID,
		Card:           string(cardBytes),
		ReplyMessageID: t.ReplyMessageID,
	})
	return err
}

func (m *Messager) SendStreamMessage(ctx context.Context, t messager.OutTarget, ch <-chan string) error {
	ctrl, err := m.ch.Stream(ctx, &chtypes.SendInput{
		ChatID:         t.ReceiverID,
		ReplyMessageID: t.ReplyMessageID,
	})
	if err != nil {
		return err
	}
	for chunk := range ch {
		if err := ctrl.Append(ctx, chunk); err != nil {
			return err
		}
	}
	return ctrl.Close(ctx)
}

// disableCardButtons disables all interactive buttons on the card that
// triggered the action, giving the user immediate visual feedback and
// preventing double-clicks. It resolves the cardId via IdConvert and issues a
// BatchUpdate with partial_update_element actions. Errors are swallowed: the
// disable is best-effort cosmetic work that must not block the action handler.
func (m *Messager) disableCardButtons(ctx context.Context, ev *chtypes.CardActionEvent) {
	messageID := ev.MessageID
	if messageID == "" {
		m.log.Debug("card.disable.skip", "reason", "empty messageID")
		return
	}

	actionType, _ := ev.Action.Value["action"].(string)
	m.log.Info("card.disable.start", "messageID", messageID, "actionType", actionType)

	cardID, err := m.resolveCardID(ctx, messageID)
	if err != nil {
		m.log.Error("card.disable.id_convert_error", "messageID", messageID, "err", err)
		return
	}
	if cardID == "" {
		m.log.Warn("card.disable.id_convert_empty", "messageID", messageID)
		return
	}
	m.log.Info("card.disable.id_convert_ok", "messageID", messageID, "cardID", cardID)

	actions := buildDisableActionsForType(actionType)
	actionsJSON, err := json.Marshal(actions)
	if err != nil {
		m.log.Error("card.disable.marshal_error", "err", err)
		return
	}
	m.log.Debug("card.disable.actions", "json", string(actionsJSON))

	seq := int(1) // 固定1
	req := larkcardkit.NewBatchUpdateCardReqBuilder().
		CardId(cardID).
		Body(larkcardkit.NewBatchUpdateCardReqBodyBuilder().
			Uuid(uuid.New().String()).
			Sequence(seq).
			Actions(string(actionsJSON)).
			Build()).
		Build()
	resp, err := m.cli.Cardkit.V1.Card.BatchUpdate(ctx, req)
	if err != nil {
		m.log.Error("card.disable.batch_update_error", "cardID", cardID, "err", err)
		return
	}
	if resp != nil && !resp.Success() {
		m.log.Error("card.disable.batch_update_failed", "cardID", cardID, "code", resp.Code, "msg", resp.Msg)
		return
	}
	m.log.Info("card.disable.ok", "cardID", cardID)
}

// resolveCardID converts a message_id to a card_id via the Feishu Cardkit
// IdConvert API.
func (m *Messager) resolveCardID(ctx context.Context, messageID string) (string, error) {
	req := larkcardkit.NewIdConvertCardReqBuilder().
		Body(larkcardkit.NewIdConvertCardReqBodyBuilder().
			MessageId(messageID).
			Build()).
		Build()
	resp, err := m.cli.Cardkit.V1.Card.IdConvert(ctx, req)
	if err != nil {
		return "", err
	}
	if !resp.Success() {
		return "", fmt.Errorf("IdConvert failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	if resp.Data == nil || resp.Data.CardId == nil {
		return "", nil
	}
	return *resp.Data.CardId, nil
}

// buildDisableActionsForType returns the BatchUpdate actions array that
// disables all interactive elements on the card, keyed by action type.
// All elements use the `element_id` attribute set in convert.go.
func buildDisableActionsForType(actionType string) []map[string]any {
	switch actionType {
	case "confirm", "cancel":
		return []map[string]any{
			disableElement("btn_confirm"),
			disableElement("btn_cancel"),
		}
	default:
		return []map[string]any{
			disableElement("btn_submit"),
			disableElement("btn_reset"),
		}
	}
}

func disableElement(elementID string) map[string]any {
	return map[string]any{
		"action": "partial_update_element",
		"params": map[string]any{
			"element_id":      elementID,
			"partial_element": map[string]any{"disabled": true},
		},
	}
}
