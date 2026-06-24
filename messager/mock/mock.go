// Package mock provides an in-process Messager for local development and tests.
// It lets you inject inbound messages and capture outbound replies without any
// external chat platform.
package mock

import (
	"context"
	"fmt"
	"net/http"
	"sync"

	"github.com/laoqiu/open-agent/messager"
)

// Messager is a test/dev Messager. Inject delivers an inbound message to the
// registered handler; Send* methods print and record outbound messages.
type Messager struct {
	mu      sync.Mutex
	handler messager.InboundHandler
	sent    []string
	Print   bool // when true, Send* also prints to stdout
}

// New creates a mock messager (printing enabled by default).
func New() *Messager {
	return &Messager{Print: true}
}

func (m *Messager) OnMessage(handler messager.InboundHandler) {
	m.handler = handler
}

func (m *Messager) HTTPHandler() http.Handler { return nil }

// EventHandler blocks until the context is cancelled (there is no real
// connection to maintain).
func (m *Messager) EventHandler(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (m *Messager) SendTextMessage(ctx context.Context, target messager.OutTarget, text string) error {
	m.record(fmt.Sprintf("[text -> %s] %s", target.ReceiverID, text))
	return nil
}

// SendCardMessage records a flat text rendering of the semantic card. Including
// the title, text and fields keeps the dev output readable and lets tests assert
// on card content the same way they do for text replies.
func (m *Messager) SendCardMessage(ctx context.Context, target messager.OutTarget, card messager.Card) error {
	parts := []string{card.Title, card.Text}
	for _, f := range card.Fields {
		v := f.Value
		if v == "" {
			if f.Input {
				v = "<input>"
			} else {
				v = "—"
			}
		}
		parts = append(parts, f.Label+": "+v)
	}
	for _, a := range card.Actions {
		parts = append(parts, "["+a.Label+"]")
	}
	body := ""
	for _, p := range parts {
		if p == "" {
			continue
		}
		if body != "" {
			body += " | "
		}
		body += p
	}
	m.record(fmt.Sprintf("[card(%s) -> %s] %s", card.Kind, target.ReceiverID, body))
	return nil
}

func (m *Messager) SendStreamMessage(ctx context.Context, target messager.OutTarget, ch <-chan string) error {
	var full string
	for chunk := range ch {
		full += chunk
	}
	m.record(fmt.Sprintf("[stream -> %s] %s", target.ReceiverID, full))
	return nil
}

// Inject delivers an inbound message to the registered handler.
func (m *Messager) Inject(ctx context.Context, msg messager.InMessage) error {
	if m.handler == nil {
		return fmt.Errorf("mock: no handler registered")
	}
	return m.handler(ctx, msg)
}

// Sent returns a copy of all outbound messages recorded so far.
func (m *Messager) Sent() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.sent...)
}

func (m *Messager) record(s string) {
	m.mu.Lock()
	m.sent = append(m.sent, s)
	m.mu.Unlock()
	if m.Print {
		fmt.Println(s)
	}
}
