package builtin_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/laoqiu/open-agent/capability/builtin"
)

func TestVolcDeployTrigger(t *testing.T) {
	var got volcPayload
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Fatalf("method=%s", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Fatalf("content-type=%s", ct)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	cap := &builtin.VolcDeployTrigger{WebhookURL: srv.URL}
	result, err := cap.Execute(context.Background(), map[string]any{
		"server_name": "video-processor",
		"group":       "micro",
		"target":      "master",
		"version":     "0.1.3",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("unexpected error: %s", result.ErrorMsg)
	}
	if got.ServerName != "video-processor" || got.Group != "micro" || got.Target != "master" || got.Version != "0.1.3" {
		t.Fatalf("payload=%+v", got)
	}
	if !strings.Contains(result.Data, "部署已触发") {
		t.Fatalf("data=%q", result.Data)
	}
}

func TestVolcDeployTriggerMissingParams(t *testing.T) {
	cap := &builtin.VolcDeployTrigger{WebhookURL: "http://example.com"}
	result, err := cap.Execute(context.Background(), map[string]any{"server_name": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("expected validation error")
	}
}

type volcPayload struct {
	ServerName string `json:"serverName"`
	Group      string `json:"group"`
	Target     string `json:"target"`
	Version    string `json:"version"`
}
