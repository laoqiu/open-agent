package feishu

import (
	"encoding/json"
	"testing"

	"github.com/laoqiu/open-agent/messager"
)

// TestBuildFormCardWidgets verifies that an "ask" card with mixed input types
// renders the correct Feishu JSON 2.0 components inside a form container.
func TestBuildFormCardWidgets(t *testing.T) {
	card := messager.Card{
		Kind:  "ask",
		Title: "请补充信息",
		Text:  "请填写以下信息",
		Fields: []messager.CardField{
			{Key: "applicant", Label: "申请人", Value: "张三"}, // read-only (collected)
			{Key: "start_date", Label: "开始日期", Input: true, InputType: messager.InputDate},
			{Key: "begin_time", Label: "开始时间", Input: true, InputType: messager.InputTime},
			{Key: "deadline", Label: "截止", Input: true, InputType: messager.InputDateTime},
			{Key: "reason", Label: "事由", Input: true}, // default text
			{Key: "leave_type", Label: "请假类型", Input: true, InputType: messager.InputSelect, Options: []messager.CardOption{
				{Label: "年假", Value: "annual"}, {Label: "病假", Value: "sick"},
			}},
			{Key: "ccs", Label: "抄送", Input: true, InputType: messager.InputMultiSelect, Options: []messager.CardOption{
				{Label: "经理", Value: "mgr"}, {Label: "HR", Value: "hr"},
			}},
		},
	}

	raw := buildLarkCard(card)
	if raw == "" {
		t.Fatal("empty card")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid card JSON: %v", err)
	}
	if doc["schema"] != "2.0" {
		t.Fatalf("expected schema 2.0, got %v", doc["schema"])
	}

	// Collect every component tag/name present anywhere in the form.
	tags := map[string]string{} // name -> tag
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if tag, ok := x["tag"].(string); ok {
				if name, ok := x["name"].(string); ok {
					tags[name] = tag
				}
			}
			for _, vv := range x {
				walk(vv)
			}
		case []any:
			for _, vv := range x {
				walk(vv)
			}
		}
	}
	walk(doc)

	want := map[string]string{
		"start_date": "date_picker",
		"begin_time": "picker_time",
		"deadline":   "picker_datetime",
		"reason":     "input",
		"leave_type": "select_static",
		"ccs":        "multi_select_static",
	}
	for name, tag := range want {
		if got := tags[name]; got != tag {
			t.Errorf("field %q: expected tag %q, got %q", name, tag, got)
		}
	}
	// A submit button must exist.
	if tags["btn_submit"] != "button" {
		t.Errorf("expected submit button, got %q", tags["btn_submit"])
	}
}

// TestBuildDisplayCardJSON20 verifies confirm/display cards use JSON 2.0 with
// callback buttons that carry element_id for partial updates.
func TestBuildDisplayCardJSON20(t *testing.T) {
	card := messager.Card{
		Kind:  "confirm",
		Title: "请确认操作",
		Text:  "请确认提交该报销",
		Fields: []messager.CardField{
			{Label: "报销金额", Value: "8000"},
		},
		Actions: []messager.CardAction{
			{Label: "确认执行", Value: "confirm", Style: "primary"},
			{Label: "取消", Value: "cancel", Style: "default"},
		},
	}
	raw := buildLarkCard(card)
	if raw == "" {
		t.Fatal("empty card")
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("invalid card JSON: %v", err)
	}
	if doc["schema"] != "2.0" {
		t.Fatalf("expected schema 2.0, got %v", doc["schema"])
	}
	if _, ok := doc["body"]; !ok {
		t.Fatal("expected body in JSON 2.0 card")
	}
	if _, ok := doc["elements"]; ok {
		t.Fatal("JSON 1.0 elements should not be present")
	}

	elementIDs := map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if id, ok := x["element_id"].(string); ok {
				elementIDs[id] = true
			}
			for _, vv := range x {
				walk(vv)
			}
		case []any:
			for _, vv := range x {
				walk(vv)
			}
		}
	}
	walk(doc)

	for _, id := range []string{"btn_confirm", "btn_cancel"} {
		if !elementIDs[id] {
			t.Errorf("missing element_id %q", id)
		}
	}
}
