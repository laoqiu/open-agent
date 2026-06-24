package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/laoqiu/open-agent/capability"
)

// VolcDeployTrigger posts a deployment payload to a Volcengine CP webhook
// endpoint, triggering a continuous-delivery pipeline run.
type VolcDeployTrigger struct {
	// WebhookURL is the full webhook URL, including path token and query
	// parameters (workspaceId, pipelineId, etc.).
	WebhookURL string
	HTTPClient *http.Client
}

func (c *VolcDeployTrigger) Meta() capability.Meta {
	return capability.Meta{
		Name: "volc.deploy",
		Description: "触发火山引擎持续交付（CP）流水线部署。当用户要求发布、部署、上线某个服务版本时使用。" +
			"需要服务名（server_name）、分组（group）、目标环境/分支（target）和版本号（version）。",
		Params: []capability.ParamSpec{
			{Name: "server_name", Description: "服务名称，如 video-processor", Type: "string", Required: true},
			{Name: "group", Description: "服务分组，如 micro", Type: "string", Required: true},
			{Name: "target", Description: "部署目标分支或环境，如 master", Type: "string", Required: true},
			{Name: "version", Description: "部署版本号，如 0.1.3, 不填则使用时间格式: yyyymmddHHMMSS", Type: "string", Required: false},
		},
	}
}

type volcDeployBody struct {
	ServerName string `json:"serverName"`
	Group      string `json:"group"`
	Target     string `json:"target"`
	Version    string `json:"version"`
}

func (c *VolcDeployTrigger) Execute(ctx context.Context, params map[string]any) (capability.Result, error) {
	serverName, _ := params["server_name"].(string)
	group, _ := params["group"].(string)
	target, _ := params["target"].(string)
	version, _ := params["version"].(string)

	if serverName == "" || group == "" || target == "" {
		return capability.Result{IsError: true, ErrorMsg: "缺少必要参数：server_name / group / target"}, nil
	}
	if strings.TrimSpace(c.WebhookURL) == "" {
		return capability.Result{IsError: true, ErrorMsg: "Volcengine webhook URL 未配置"}, nil
	}
	if version == "" {
		version = time.Now().Format("20060102150405")
	}

	body, err := json.Marshal(volcDeployBody{
		ServerName: serverName,
		Group:      group,
		Target:     target,
		Version:    version,
	})
	if err != nil {
		return capability.Result{}, err
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return capability.Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return capability.Result{IsError: true, ErrorMsg: "请求失败: " + err.Error()}, nil
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return capability.Result{IsError: true, ErrorMsg: "读取响应失败: " + err.Error()}, nil
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return capability.Result{
			IsError:  true,
			ErrorMsg: fmt.Sprintf("webhook 返回 %s: %s", resp.Status, strings.TrimSpace(string(respBody))),
		}, nil
	}

	summary := strings.TrimSpace(string(respBody))
	if summary == "" {
		summary = resp.Status
	}
	return capability.Result{Data: fmt.Sprintf(
		"部署已触发：%s/%s → %s@%s。响应：%s",
		group, serverName, target, version, summary,
	)}, nil
}
