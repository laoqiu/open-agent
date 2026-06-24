// Package messager decouples external communication protocols from the Agent
// Core. It defines the normalized inbound/outbound message format, the Messager
// interface (Webhook and WebSocket entry points plus send methods), and session
// management.
package messager

import (
	"context"
	"net/http"
	"time"
)

// ReceiverType distinguishes a direct message from a group message.
type ReceiverType string

const (
	ReceiverTypeUser  ReceiverType = "user"
	ReceiverTypeGroup ReceiverType = "group"
)

// Mention is an @-mention of a user (excluding the bot itself).
type Mention struct {
	UserID string
	Name   string
}

// Attachment is a non-text resource attached to a message.
type Attachment struct {
	Type     string // "image" | "file" | "audio" | "video"
	Name     string
	Key      string // provider file key
	MimeType string
}

// InMessage is the normalized inbound message handed to the Agent Core.
type InMessage struct {
	SessionID    string
	MessageID    string // original message ID, used to reply
	SenderID     string // used for permission checks
	ReceiverID   string // delivery target (group ID or the bot's own ID)
	ReceiverType ReceiverType
	Content      string
	MentionedBot bool // whether the bot was @-mentioned (needed in groups)
	Mentions     []Mention
	Attachments  []Attachment
	Channel      string // "feishu" | "dingtalk" | "mock"
	Metadata     map[string]any
	Timestamp    time.Time

	// Action is set when the message is a structured card interaction (e.g. a
	// form submission) rather than free text; Content is then typically empty.
	Action *InboundAction
}

// OutTarget describes where an outbound message should go.
type OutTarget struct {
	ReceiverID     string
	ReceiverType   ReceiverType
	SessionID      string
	ReplyMessageID string // reply to a specific message; empty for a plain send
}

// Input widget types for a form CardField. Channels map these to their native
// components; unknown/empty types fall back to a plain text input.
const (
	InputText        = ""             // single-line text input
	InputDate        = "date"         // date picker
	InputTime        = "time"         // time picker
	InputDateTime    = "datetime"     // date + time picker
	InputSelect      = "select"       // dropdown, single choice (needs Options)
	InputMultiSelect = "multi_select" // dropdown, multiple choice (needs Options)
)

// CardOption is one selectable choice for a select / multi_select field.
type CardOption struct {
	Label string
	Value string
}

// CardField is one labelled row on a card. Key is the machine name of the
// underlying slot (used as the form input name). When Input is true the channel
// renders an editable control of InputType (a slot still being requested);
// otherwise the field is read-only display (an already-collected value or
// summary line). Options supply choices for select / multi_select.
type CardField struct {
	Key       string
	Label     string
	Value     string
	Input     bool
	InputType string
	Options   []CardOption
}

// CardAction is an interactive button. Reserved for the interactive HITL phase
// (card callback -> flow resume); channels may ignore it for now.
type CardAction struct {
	Label string
	Value string // value sent back on click (e.g. "/confirm")
	Style string // "primary" | "danger" | "default"
}

// Card is a channel-agnostic, semantic description of a rich message. Each
// Messager renders it into its own native card format. Kind lets a channel theme
// the card ("ask" | "confirm" | "approve"); Text is the main instruction and is
// also the plain-text fallback.
type Card struct {
	Kind    string
	Title   string
	Text    string
	Fields  []CardField
	Actions []CardAction
}

// InboundAction is a structured interaction carried by an inbound message,
// produced when a user interacts with a card (e.g. submits a form) rather than
// sending free text. The agent resumes the paused flow directly from this
// structured data instead of LLM extraction.
type InboundAction struct {
	Type      string         // "form_submit"
	Name      string         // form / button name
	Value     map[string]any // custom callback value attached to the control
	FormValue map[string]any // submitted form fields, keyed by slot name
}

// InboundHandler processes a normalized inbound message.
type InboundHandler func(ctx context.Context, msg InMessage) error

// Messager is the pluggable communication layer. A single implementation may
// support Webhook (HTTPHandler) and/or WebSocket (EventHandler) inbound paths.
type Messager interface {
	OnMessage(handler InboundHandler)

	HTTPHandler() http.Handler              // Webhook: expose a route to the third party
	EventHandler(ctx context.Context) error // WebSocket: dial out, blocks until ctx is done

	SendTextMessage(ctx context.Context, target OutTarget, text string) error
	// SendCardMessage renders a semantic Card into the channel's native card format.
	SendCardMessage(ctx context.Context, target OutTarget, card Card) error
	SendStreamMessage(ctx context.Context, target OutTarget, ch <-chan string) error
}

// OutTargetFromInMessage builds a reply target from an inbound message.
func OutTargetFromInMessage(msg InMessage) OutTarget {
	return OutTarget{
		ReceiverID:     msg.ReceiverID,
		ReceiverType:   msg.ReceiverType,
		SessionID:      msg.SessionID,
		ReplyMessageID: msg.MessageID,
	}
}

// OutTargetFromSession builds a server-initiated delivery target from a session's
// persisted target snapshot. ReplyMessageID is left empty: a proactive push is a
// new message, not a reply to a (possibly stale) inbound one.
func OutTargetFromSession(s *Session) OutTarget {
	return OutTarget{
		ReceiverID:   s.ReceiverID,
		ReceiverType: s.ReceiverType,
		SessionID:    s.ID,
	}
}
