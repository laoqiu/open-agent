package agent

import (
	"github.com/laoqiu/open-agent/flow"
	"github.com/laoqiu/open-agent/messager"
)

// interruptCard maps a flow interrupt (ask / confirm) into a semantic Card the
// messager renders natively. For ask, collected slots show their values and
// missing slots become inputs. For confirm, collected params are shown read-only
// with 确认 / 取消 action buttons. Card.Text carries the prompt and remains the
// plain-text fallback (typing /confirm | /cancel still works).
func interruptCard(it *flow.Interrupt) messager.Card {
	c := messager.Card{
		Kind:  it.Kind,
		Title: it.Title,
		Text:  it.Prompt,
	}
	for _, f := range it.Collected {
		c.Fields = append(c.Fields, messager.CardField{Key: f.Key, Label: f.Label, Value: f.Value})
	}
	for _, f := range it.Missing {
		field := messager.CardField{Key: f.Key, Label: f.Label, Input: true, InputType: f.InputType}
		for _, o := range f.Options {
			field.Options = append(field.Options, messager.CardOption{Label: o.Label, Value: o.Value})
		}
		c.Fields = append(c.Fields, field)
	}
	if it.Kind == flow.KindConfirm {
		c.Actions = []messager.CardAction{
			{Label: "确认执行", Value: "confirm", Style: "primary"},
			{Label: "取消", Value: "cancel", Style: "default"},
		}
	}
	return c
}
