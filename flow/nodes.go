package flow

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/laoqiu/open-agent/capability"
)

// Extractor maps a user's free-text reply into values for the requested
// parameters. It is implemented by the planner (LLM-backed); tests may supply a
// fake. known carries slots already collected, for disambiguation.
type Extractor interface {
	Extract(ctx context.Context, params []capability.ParamSpec, reply string, known map[string]any) (map[string]any, error)
}

// deps are the runtime dependencies node functions close over.
type deps struct {
	caps      *capability.Registry
	extractor Extractor
	log       *slog.Logger
}

// transient (non-persisted) routing flag a human node sets for its conditional
// edge: "" means it set Pending (route END), "yes"/"no" select OnYes/OnNo.
// Stored on the state struct but excluded from JSON.
func (s *State) setBranch(v string) { s.branch = v }

// --- collect (ask interrupt) ------------------------------------------------

func (d deps) collectNode(n NodeSpec) func(context.Context, State) (State, error) {
	return func(ctx context.Context, s State) (State, error) {
		s.ensureSlots()
		meta, _ := d.caps.GetForUser(n.Capability, s.UserID)

		// On a structured (form) resume, fill slots directly — no extraction.
		if len(s.ResumeSlots) > 0 {
			for k, v := range s.ResumeSlots {
				if v != nil && fmt.Sprint(v) != "" {
					s.Slots[k] = v
				}
			}
			s.ResumeSlots = nil
		}

		// On a free-text resume, fold the user's reply into the slots via extraction.
		if input := strings.TrimSpace(s.ResumeInput); input != "" {
			s.ResumeInput = ""
			missing := s.missingSlots(n.Slots)
			var specs []capability.ParamSpec
			if meta != nil {
				for _, name := range missing {
					if p, ok := meta.Meta().Param(name); ok {
						specs = append(specs, p)
					}
				}
			}
			if d.extractor != nil && len(specs) > 0 {
				if vals, err := d.extractor.Extract(ctx, specs, input, s.Slots); err == nil {
					for k, v := range vals {
						if v != nil && fmt.Sprint(v) != "" {
							s.Slots[k] = v
						}
					}
				}
			}
		}

		missing := s.missingSlots(n.Slots)
		if len(missing) == 0 {
			s.Pending = nil
			s.setBranch("")
			d.log.Debug("flow.collect.complete", "node", n.ID, "capability", n.Capability)
			return s, nil
		}
		s.Pending = &Interrupt{
			Kind:       KindAsk,
			Node:       n.ID,
			Prompt:     askPrompt(n, meta, missing),
			Title:      "请补充信息",
			Capability: n.Capability,
			Collected:  filledFields(n.Slots, meta, s.Slots),
			Missing:    labelFields(missing, meta),
		}
		s.Status = "awaiting"
		s.Reply = s.Pending.Prompt
		s.setBranch("")
		d.log.Debug("flow.collect.ask", "node", n.ID, "capability", n.Capability, "missing", missing)
		return s, nil
	}
}

// filledFields returns the already-collected slots (key + label + value) among names.
func filledFields(names []string, meta capability.Capability, slots map[string]any) []Field {
	var out []Field
	for _, name := range names {
		v, ok := slots[name]
		if !ok || v == nil || fmt.Sprint(v) == "" {
			continue
		}
		out = append(out, Field{Key: name, Label: slotLabel(name, meta), Value: fmt.Sprint(v)})
	}
	return out
}

// labelFields returns one Field per missing slot, carrying the form widget type
// and options from the capability's ParamSpec so the channel can render the
// right control (text / picker / select).
func labelFields(names []string, meta capability.Capability) []Field {
	var out []Field
	for _, name := range names {
		f := Field{Key: name, Label: slotLabel(name, meta)}
		if meta != nil {
			if p, ok := meta.Meta().Param(name); ok {
				f.InputType = p.InputType
				for _, o := range p.Options {
					f.Options = append(f.Options, FieldOption{Label: o.Label, Value: o.Value})
				}
			}
		}
		out = append(out, f)
	}
	return out
}

func slotLabel(name string, meta capability.Capability) string {
	if meta != nil {
		if p, ok := meta.Meta().Param(name); ok && p.Description != "" {
			return p.Description
		}
	}
	return name
}

func (s State) missingSlots(names []string) []string {
	var missing []string
	for _, name := range names {
		v, ok := s.Slots[name]
		if !ok || v == nil || fmt.Sprint(v) == "" {
			missing = append(missing, name)
		}
	}
	return missing
}

func askPrompt(n NodeSpec, meta capability.Capability, missing []string) string {
	if n.Prompt != "" {
		return n.Prompt
	}
	var parts []string
	for _, name := range missing {
		label := name
		if meta != nil {
			if p, ok := meta.Meta().Param(name); ok && p.Description != "" {
				label = p.Description
			}
		}
		parts = append(parts, label)
	}
	return "请提供以下信息：" + strings.Join(parts, "、")
}

// --- confirm (HITL interrupt) -----------------------------------------------

func (d deps) confirmNode(n NodeSpec) func(context.Context, State) (State, error) {
	return func(ctx context.Context, s State) (State, error) {
		if input := strings.TrimSpace(s.ResumeInput); input != "" {
			s.ResumeInput = ""
			yes, decided := parseDecision(input)
			if !decided {
				// Unrecognized reply: re-ask with the same interrupt.
				s.Pending = d.confirmInterrupt(n, s.UserID, s.Slots)
				s.Reply = s.Pending.Prompt
				s.setBranch("")
				return s, nil
			}
			s.Pending = nil
			if yes {
				s.setBranch("yes")
			} else {
				s.setBranch("no")
				s.Status = "cancelled"
				s.Reply = cancelledText()
			}
			d.log.Info("flow.confirm", "node", n.ID, "confirmed", yes)
			return s, nil
		}
		s.Pending = d.confirmInterrupt(n, s.UserID, s.Slots)
		s.Status = "awaiting"
		s.Reply = s.Pending.Prompt
		s.setBranch("")
		d.log.Debug("flow.confirm.await", "node", n.ID)
		return s, nil
	}
}

// confirmInterrupt builds the confirm interrupt, summarizing the operation's
// collected parameters so a channel can render a review card with buttons.
func (d deps) confirmInterrupt(n NodeSpec, userID string, slots map[string]any) *Interrupt {
	var meta capability.Capability
	if n.Capability != "" {
		meta, _ = d.caps.GetForUser(n.Capability, userID)
	}
	var collected []Field
	if meta != nil {
		for _, p := range meta.Meta().Params {
			if v, ok := slots[p.Name]; ok && v != nil && fmt.Sprint(v) != "" {
				collected = append(collected, Field{Key: p.Name, Label: slotLabel(p.Name, meta), Value: fmt.Sprint(v)})
			}
		}
	}
	return &Interrupt{
		Kind:       KindConfirm,
		Node:       n.ID,
		Prompt:     decisionPrompt(n),
		Title:      "请确认操作",
		Capability: n.Capability,
		Collected:  collected,
	}
}

func decisionPrompt(n NodeSpec) string {
	if n.Prompt != "" {
		return n.Prompt
	}
	return "请确认是否执行该操作：点击下方按钮，或回复 /confirm 确认、/cancel 取消。"
}

func cancelledText() string { return "已取消该操作。" }

func parseDecision(input string) (yes bool, decided bool) {
	in := strings.ToLower(strings.TrimSpace(input))
	in = strings.TrimPrefix(in, "/")
	yesSet := map[string]bool{"confirm": true, "yes": true, "y": true, "确认": true, "同意": true, "通过": true, "是": true, "好": true, "好的": true}
	noSet := map[string]bool{"cancel": true, "no": true, "n": true, "取消": true, "拒绝": true, "否": true, "不": true}
	if yesSet[in] {
		return true, true
	}
	if noSet[in] {
		return false, true
	}
	return false, false
}

// --- capability (execution) -------------------------------------------------

func (d deps) capabilityNode(n NodeSpec) func(context.Context, State) (State, error) {
	return func(ctx context.Context, s State) (State, error) {
		s.ensureSlots()
		s.ensureOutputs()
		cap, ok := d.caps.GetForUser(n.Capability, s.UserID)
		if !ok {
			s.Status = "error"
			s.Reply = fmt.Sprintf("能力 %q 不可用。", n.Capability)
			return s, nil
		}
		meta := cap.Meta()
		if !meta.AccessibleBy(s.UserID, s.Roles) {
			s.Status = "error"
			s.Reply = "权限不足：你没有执行该操作的权限。"
			s.log("权限校验未通过：" + n.Capability)
			d.log.Warn("flow.capability.denied", "node", n.ID, "capability", n.Capability, "roles", s.Roles)
			return s, nil
		}

		params := map[string]any{"__user_id": s.UserID}
		for _, p := range meta.Params {
			if v, ok := s.Slots[p.Name]; ok {
				params[p.Name] = coerceParam(v, p)
			}
		}

		d.log.Info("flow.capability.exec", "node", n.ID, "capability", n.Capability)
		res, err := cap.Execute(ctx, params)
		if err != nil {
			s.Status = "error"
			s.Reply = "执行出错：" + err.Error()
			s.log(fmt.Sprintf("%s 执行错误：%v", n.Capability, err))
			d.log.Error("flow.capability.error", "node", n.ID, "capability", n.Capability, "err", err)
			return s, nil
		}
		if res.IsError {
			s.Status = "error"
			s.Reply = "执行失败：" + res.ErrorMsg
			s.log(fmt.Sprintf("%s 返回错误：%s", n.Capability, res.ErrorMsg))
			d.log.Warn("flow.capability.failed", "node", n.ID, "capability", n.Capability, "err", res.ErrorMsg)
			return s, nil
		}
		s.Outputs[n.Capability] = res.Data
		s.Status = "done"
		s.Reply = res.Data
		s.log(n.Capability + " 执行成功")
		d.log.Info("flow.capability.ok", "node", n.ID, "capability", n.Capability)
		return s, nil
	}
}

// --- respond ----------------------------------------------------------------

func (d deps) respondNode(n NodeSpec) func(context.Context, State) (State, error) {
	return func(ctx context.Context, s State) (State, error) {
		s.Status = "done"
		s.Reply = n.Text
		return s, nil
	}
}

// tzSuffix matches a trailing timezone offset like " +0800" that Feishu pickers
// append to submitted date/time values.
var tzSuffix = regexp.MustCompile(`\s*[+-]\d{4}$`)

// coerceParam converts a raw slot value to the capability's declared parameter
// type. Card form inputs (and some LLM extractions) arrive as strings, so a
// "number" param like "8000" must become a float64 before the capability reads
// it. Date/time picker values carry a timezone suffix (" +0800") that is
// stripped. Unparseable values are returned unchanged for the capability to
// validate.
func coerceParam(v any, p capability.ParamSpec) any {
	if s, ok := v.(string); ok {
		switch p.InputType {
		case "date", "time", "datetime":
			v = strings.TrimSpace(tzSuffix.ReplaceAllString(s, ""))
		}
	}
	switch p.Type {
	case "number":
		if s, ok := v.(string); ok {
			s = strings.TrimSpace(s)
			if s == "" {
				return v
			}
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return f
			}
		}
	case "boolean":
		if s, ok := v.(string); ok {
			if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
				return b
			}
		}
	}
	return v
}

func rolesAllow(required, have []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(have))
	for _, r := range have {
		set[r] = struct{}{}
	}
	for _, r := range required {
		if _, ok := set[r]; ok {
			return true
		}
	}
	return false
}
