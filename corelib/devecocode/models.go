package devecocode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
)

// ModelInfo is one DevEco Code chat model from the account model config.
type ModelInfo struct {
	ID              string
	ContextLength   int
	MaxOutputTokens int
	SupportsVision  bool
	Reasoning       bool
	ToolCall        bool
}

// ListModels fetches the account's available DevEco models. The model config
// endpoint is not an OpenAI /models route; it lives on the auth host.
func ListModels(ctx context.Context, accessToken string) ([]ModelInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	accessToken = strings.TrimSpace(accessToken)
	if accessToken == "" {
		return nil, fmt.Errorf("DevEco Code 访问令牌为空，请先登录")
	}
	q := url.Values{}
	q.Set("localVersion", "0")
	q.Set("pluginVersion", PluginVersion)
	endpoint := strings.TrimRight(authBase, "/") + modelConfigPath + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构造 DevEco 模型列表请求失败: %w", err)
	}
	setAuthRequestHeaders(req.Header)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	// The OAuth shared client carries the MaClaw LLM-scope proxy setting.
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return nil, fmt.Errorf("获取 DevEco 模型列表失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, fmt.Errorf("读取 DevEco 模型列表失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取 DevEco 模型列表失败 (HTTP %d)", resp.StatusCode)
	}
	return parseModelConfig(body)
}

type modelConfigResponse struct {
	Code int `json:"code"`
	Body struct {
		InnerModels []struct {
			Protocol            string            `json:"protocol"`
			GroupName           string            `json:"group_name"`
			TaskDefaultModelMap map[string]string `json:"task_default_model_map"`
			ModelConfigs        []struct {
				ID              int             `json:"id"`
				ModelID         string          `json:"model_id"`
				ThinkingMode    string          `json:"thinking_mode"`
				InputModalities []string        `json:"input_modalities"`
				ContextWindow   int             `json:"context_window"`
				Output          json.RawMessage `json:"output"`
				ToolChoice      string          `json:"tool_choice"`
				ToolCallMode    string          `json:"tool_call_mode"`
			} `json:"model_configs"`
		} `json:"inner_models"`
	} `json:"body"`
}

func parseModelConfig(body []byte) ([]ModelInfo, error) {
	var parsed modelConfigResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 DevEco 模型列表失败: %w", err)
	}
	if parsed.Code != 200 {
		return nil, fmt.Errorf("DevEco 模型列表返回错误码 %d", parsed.Code)
	}
	blacklist := map[string]bool{}
	for _, group := range parsed.Body.InnerModels {
		if raw := strings.TrimSpace(group.TaskDefaultModelMap["blacklist"]); raw != "" {
			for _, entry := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' }) {
				if id := strings.TrimSpace(entry); id != "" {
					blacklist[strings.ToLower(id)] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	models := make([]ModelInfo, 0)
	for _, group := range parsed.Body.InnerModels {
		for _, cfg := range group.ModelConfigs {
			id := strings.TrimSpace(cfg.ModelID)
			if id == "" {
				continue
			}
			key := strings.ToLower(id)
			if seen[key] || blacklist[key] {
				continue
			}
			seen[key] = true
			info := ModelInfo{
				ID:              id,
				ContextLength:   cfg.ContextWindow,
				MaxOutputTokens: parseOutputLimit(cfg.Output),
				Reasoning:       strings.EqualFold(strings.TrimSpace(cfg.ThinkingMode), "on"),
				ToolCall:        strings.EqualFold(strings.TrimSpace(cfg.ToolCallMode), "tool_calls"),
			}
			for _, modality := range cfg.InputModalities {
				if strings.EqualFold(strings.TrimSpace(modality), "image") {
					info.SupportsVision = true
					break
				}
			}
			models = append(models, info)
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("DevEco 模型列表为空")
	}
	return models, nil
}

func parseOutputLimit(raw json.RawMessage) int {
	text := strings.TrimSpace(string(raw))
	if text == "" || text == "null" {
		return 0
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if parsed, ok := atoi(strings.TrimSpace(s)); ok {
			return parsed
		}
	}
	return 0
}

func atoi(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}
