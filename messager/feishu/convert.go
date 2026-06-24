package feishu

import (
	"encoding/json"
	"time"

	chtypes "github.com/larksuite/oapi-sdk-go/v3/channel/types"

	"github.com/laoqiu/open-agent/messager"
)

// headerTemplate maps a card kind to a Feishu header color theme.
func headerTemplate(kind string) string {
	switch kind {
	case "confirm":
		return "orange"
	case "ask":
		return "blue"
	default:
		return "grey"
	}
}

// buttonType maps a semantic action style to a Feishu button type.
func buttonType(style string) string {
	switch style {
	case "primary":
		return "primary"
	case "danger":
		return "danger"
	default:
		return "default"
	}
}

// formCallbackValue is the callback payload attached to a form's submit button.
// The flow is resumed from the persisted checkpoint (keyed by session), so the
// form_value carries everything needed; this value just tags the interaction.
var formCallbackValue = map[string]any{"action": "form_submit"}

// buildLarkCard renders a semantic messager.Card into a Feishu interactive card
// JSON string. An "ask" card with editable fields becomes a JSON 2.0 form
// container (inputs + submit), so the user fills everything and submits once;
// everything else is a read-only display card.
func buildLarkCard(card messager.Card) string {
	if card.Kind == "ask" && hasInput(card.Fields) {
		return buildFormCard(card)
	}
	return buildDisplayCard(card)
}

func hasInput(fields []messager.CardField) bool {
	for _, f := range fields {
		if f.Input {
			return true
		}
	}
	return false
}

// buildDisplayCard renders a read-only / confirm card (JSON 2.0): header ->
// instruction markdown -> field summaries -> optional action buttons.
func buildDisplayCard(card messager.Card) string {
	var body []map[string]any
	if card.Text != "" {
		body = append(body, map[string]any{"tag": "markdown", "content": card.Text})
	}
	for _, f := range card.Fields {
		val := f.Value
		if val == "" {
			val = "—"
		}
		body = append(body, map[string]any{
			"tag":     "markdown",
			"content": "**" + f.Label + "**：" + val,
		})
	}
	if len(card.Actions) > 0 {
		body = append(body, displayButtonRow(card.Actions))
	}

	title := card.Title
	if title == "" {
		title = "提示"
	}
	payload := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"template": headerTemplate(card.Kind),
		},
		"body": map[string]any{"elements": body},
	}
	return marshalCard(payload)
}

// displayButtonRow builds a column_set of callback buttons for confirm/cancel
// gates. Each button carries element_id for later partial_update_element.
func displayButtonRow(actions []messager.CardAction) map[string]any {
	cols := make([]map[string]any, 0, len(actions))
	for _, a := range actions {
		btn := map[string]any{
			"tag":        "button",
			"element_id": "btn_" + a.Value,
			"type":       buttonType(a.Style),
			"text":       plainText(a.Label),
			"behaviors":  []map[string]any{{"type": "callback", "value": map[string]any{"action": a.Value}}},
		}
		cols = append(cols, map[string]any{
			"tag":      "column",
			"width":    "auto",
			"elements": []map[string]any{btn},
		})
	}
	return map[string]any{"tag": "column_set", "columns": cols}
}

// buildFormCard renders an interactive JSON 2.0 form card: read-only summary of
// already-collected fields, then a form container with one input per requested
// slot (input name == slot key) and a submit/reset button row. On submit, Feishu
// sends a card.action.trigger callback whose form_value is keyed by slot name.
func buildFormCard(card messager.Card) string {
	var body []map[string]any
	if card.Text != "" {
		body = append(body, map[string]any{"tag": "markdown", "content": card.Text})
	}
	for _, f := range card.Fields {
		if f.Input || f.Value == "" {
			continue
		}
		body = append(body, map[string]any{"tag": "markdown", "content": "**" + f.Label + "**：" + f.Value})
	}

	var formElements []map[string]any
	for _, f := range card.Fields {
		if !f.Input {
			continue
		}
		formElements = append(formElements,
			map[string]any{"tag": "markdown", "content": "**" + f.Label + "**"},
			formInput(f),
		)
	}
	formElements = append(formElements, formButtonRow())

	form := map[string]any{
		"tag":        "form",
		"element_id": "form_collect",
		"name":       "form_collect",
		"elements":   formElements,
	}
	body = append(body, form)

	title := card.Title
	if title == "" {
		title = "请补充信息"
	}
	payload := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"template": headerTemplate(card.Kind),
		},
		"body": map[string]any{"elements": body},
	}
	return marshalCard(payload)
}

// plainText builds a {tag:plain_text} object.
func plainText(s string) map[string]any {
	return map[string]any{"tag": "plain_text", "content": s}
}

// formInput renders one requested slot as the Feishu form component matching its
// InputType (text input / date·time·datetime picker / single·multi select).
func formInput(f messager.CardField) map[string]any {
	switch f.InputType {
	case messager.InputDate:
		return map[string]any{"tag": "date_picker", "name": f.Key, "required": true, "placeholder": plainText("请选择" + f.Label)}
	case messager.InputTime:
		return map[string]any{"tag": "picker_time", "name": f.Key, "required": true, "placeholder": plainText("请选择" + f.Label)}
	case messager.InputDateTime:
		return map[string]any{"tag": "picker_datetime", "name": f.Key, "required": true, "placeholder": plainText("请选择" + f.Label)}
	case messager.InputSelect:
		return map[string]any{"tag": "select_static", "name": f.Key, "required": true, "placeholder": plainText("请选择" + f.Label), "options": selectOptions(f.Options)}
	case messager.InputMultiSelect:
		return map[string]any{"tag": "multi_select_static", "name": f.Key, "required": true, "placeholder": plainText("请选择" + f.Label), "options": selectOptions(f.Options)}
	default:
		return map[string]any{"tag": "input", "name": f.Key, "required": true, "placeholder": plainText("请输入" + f.Label)}
	}
}

// selectOptions maps semantic options to Feishu select option objects.
func selectOptions(opts []messager.CardOption) []map[string]any {
	out := make([]map[string]any, 0, len(opts))
	for _, o := range opts {
		out = append(out, map[string]any{"text": plainText(o.Label), "value": o.Value})
	}
	return out
}

// formButtonRow builds the submit / reset button row for a form container.
func formButtonRow() map[string]any {
	submit := map[string]any{
		"tag":              "button",
		"element_id":       "btn_submit",
		"type":             "primary",
		"text":             map[string]any{"tag": "plain_text", "content": "提交"},
		"form_action_type": "submit",
		"name":             "btn_submit",
		"behaviors":        []map[string]any{{"type": "callback", "value": formCallbackValue}},
	}
	reset := map[string]any{
		"tag":              "button",
		"element_id":       "btn_reset",
		"type":             "default",
		"text":             map[string]any{"tag": "plain_text", "content": "重置"},
		"form_action_type": "reset",
		"name":             "btn_reset",
	}
	return map[string]any{
		"tag": "column_set",
		"columns": []map[string]any{
			{"tag": "column", "width": "auto", "elements": []map[string]any{submit}},
			{"tag": "column", "width": "auto", "elements": []map[string]any{reset}},
		},
	}
}

// toCardActionInMessage converts a Feishu card action callback (e.g. a form
// submission) into a structured InMessage. SessionID maps to the chat id (the
// same key used for inbound messages and flow checkpoints), so the agent resumes
// the right paused flow.
func toCardActionInMessage(ev *chtypes.CardActionEvent) messager.InMessage {
	chatID := ev.ChatID
	if chatID == "" {
		chatID = ev.Context.OpenChatID
	}
	sender := ev.Operator.UserID
	if sender == "" {
		sender = ev.Operator.OpenID
	}
	// The button's callback value carries the action verb ("confirm" | "cancel"
	// | "form_submit"); a form submit also carries form_value.
	actionType, _ := ev.Action.Value["action"].(string)
	if actionType == "" {
		actionType = "form_submit"
	}
	return messager.InMessage{
		SessionID:    chatID,
		MessageID:    ev.MessageID,
		SenderID:     sender,
		ReceiverID:   chatID,
		ReceiverType: messager.ReceiverTypeUser,
		Channel:      "feishu",
		Timestamp:    time.Now(),
		Action: &messager.InboundAction{
			Type:      actionType,
			Name:      ev.Action.Name,
			Value:     ev.Action.Value,
			FormValue: ev.Action.FormValue,
		},
	}
}

func marshalCard(payload map[string]any) string {
	b, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	return string(b)
}

// toInMessage converts a Feishu NormalizedMessage into the SDK's InMessage.
func toInMessage(msg *chtypes.NormalizedMessage) messager.InMessage {
	receiverType := messager.ReceiverTypeUser
	if msg.ChatType == "group" {
		receiverType = messager.ReceiverTypeGroup
	}

	mentions := make([]messager.Mention, 0, len(msg.Mentions))
	for _, m := range msg.Mentions {
		if m.IsBot {
			continue
		}
		id := m.UserID
		if id == "" {
			id = m.OpenID
		}
		mentions = append(mentions, messager.Mention{UserID: id, Name: m.Name})
	}

	attachments := make([]messager.Attachment, 0, len(msg.Resources))
	for _, r := range msg.Resources {
		attachments = append(attachments, messager.Attachment{
			Type: r.Type,
			Name: r.FileName,
			Key:  r.FileKey,
		})
	}

	return messager.InMessage{
		SessionID:    msg.ChatID,
		MessageID:    msg.MessageID,
		SenderID:     msg.UserID,
		ReceiverID:   msg.ChatID,
		ReceiverType: receiverType,
		Content:      msg.Content,
		MentionedBot: msg.MentionedBot,
		Mentions:     mentions,
		Attachments:  attachments,
		Channel:      "feishu",
		Timestamp:    time.UnixMilli(msg.CreateTimeMs),
	}
}
