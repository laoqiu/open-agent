package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/laoqiu/open-agent/messager"
)

// This file holds the server-initiated (proactive) delivery path: messages the
// agent pushes to a user without an inbound message to reply to — async workflow
// results and external callbacks.
//
// Everything is keyed by sessionID. The session carries the owning user (for
// actor routing) and a delivery-target snapshot (taken on every inbound
// message), so a bare sessionID is enough to both locate and reach the user.
//
// A system callback and a user reply are treated identically: both are just a
// "resume" against the checkpoint keyed by sessionID. The only difference is the
// entry point (messager inbound vs Callback/CallbackHandler).

// Notify pushes a server-initiated text message to a session and records it in
// history. Use it to deliver an asynchronous result once it is ready.
func (s *SDK) Notify(ctx context.Context, sessionID, text string) error {
	return s.push(ctx, sessionID, func(ctx context.Context, session *messager.Session, target messager.OutTarget) error {
		if err := s.sendText(ctx, target, text); err != nil {
			return err
		}
		s.persistAssistant(ctx, session, text)
		return nil
	})
}

// NotifyCard pushes a server-initiated card to a session and records its text in
// history.
func (s *SDK) NotifyCard(ctx context.Context, sessionID string, card messager.Card) error {
	return s.push(ctx, sessionID, func(ctx context.Context, session *messager.Session, target messager.OutTarget) error {
		if err := s.sendCard(ctx, target, card); err != nil {
			return err
		}
		s.persistAssistant(ctx, session, fallbackText(card))
		return nil
	})
}

// Callback is the webhook entry for asynchronous external results (e.g. an
// approval backend calling back). sessionID is required and locates the paused
// flow; slots carry the result and resume it — handled exactly like a user
// reply. It errors when no flow is paused for the session (use Notify/NotifyCard
// for a plain push).
func (s *SDK) Callback(ctx context.Context, sessionID string, slots map[string]any) error {
	return s.push(ctx, sessionID, func(ctx context.Context, session *messager.Session, target messager.OutTarget) error {
		if !s.engine.HasPending(ctx, sessionID) {
			return fmt.Errorf("agent: no paused flow for session %s", sessionID)
		}
		s.log.Info("callback.resume", "session", sessionID, "fields", len(slots))
		out, found, err := s.engine.ResumeForm(ctx, sessionID, slots)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("agent: no paused flow for session %s", sessionID)
		}
		s.persistTurn(ctx, session, "（系统回调）", out.Reply)
		if out.Pending != nil {
			return s.sendCard(ctx, target, interruptCard(out.Pending))
		}
		return s.sendText(ctx, target, out.Reply)
	})
}

// CallbackHandler exposes the async result webhook over HTTP. It accepts POST
// JSON; session_id is always required:
//
//	{"session_id":"...","slots":{...}}  -> resume a paused flow (callback ≡ reply)
//	{"session_id":"...","text":"..."}   -> push a text notification
func (s *SDK) CallbackHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			SessionID string         `json:"session_id"`
			Slots     map[string]any `json:"slots"`
			Text      string         `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if body.SessionID == "" {
			http.Error(w, "session_id required", http.StatusBadRequest)
			return
		}
		var err error
		switch {
		case len(body.Slots) > 0:
			err = s.Callback(r.Context(), body.SessionID, body.Slots)
		case body.Text != "":
			err = s.Notify(r.Context(), body.SessionID, body.Text)
		default:
			http.Error(w, "slots or text required", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

// push resolves a session's owning user and delivery target, then runs fn on
// that user's actor so it is serialized with the user's turns (no interleaving
// with an in-flight reply). It fails if the session is unknown or has never been
// messaged (no recorded delivery target).
func (s *SDK) push(ctx context.Context, sessionID string, fn func(ctx context.Context, session *messager.Session, target messager.OutTarget) error) error {
	session, err := s.sessions.Get(ctx, sessionID)
	if err != nil {
		return err
	}
	if session == nil {
		return fmt.Errorf("agent: unknown session %s", sessionID)
	}
	if session.ReceiverID == "" {
		return fmt.Errorf("agent: session %s has no delivery target", sessionID)
	}
	userID := session.UserID
	if userID == "" {
		userID = sessionID
	}
	return s.pool.Submit(ctx, userID, func(ctx context.Context) error {
		// Re-load through the actor's cached store so we read and write the
		// freshest session state under the actor's serialization.
		sess, err := s.sessionStore(ctx).Get(ctx, sessionID)
		if err != nil {
			return err
		}
		if sess == nil {
			sess = session
		}
		return fn(ctx, sess, messager.OutTargetFromSession(sess))
	})
}

func fallbackText(card messager.Card) string {
	if card.Text != "" {
		return card.Text
	}
	return card.Title
}
