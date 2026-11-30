// Model catalog: read via the official CLI's signed contract — the wasm-backed
// COSY bearer plus the /algo-prefixed catalog path on the per-site inference
// host. The response is a map of scene → model entries parsed as plain JSON;
// deployments that instead serve an encrypted payload make the parse fail, and
// callers keep their fallback default.
package qoder

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder/cosy"
)

// Model is one catalog entry.
type Model struct {
	Key         string   `json:"key"`
	DisplayName string   `json:"display_name"`
	IsDefault   bool     `json:"is_default"`
	Enabled     bool     `json:"enabled"`
	Reasoning   bool     `json:"is_reasoning"`
	Vision      bool     `json:"is_vl"`
	MaxInput    int      `json:"max_input_tokens"`
	MaxOutput   int      `json:"max_output_tokens"`
	Tags        []string `json:"tags"`
	Scene       string   `json:"scene"`
}

// ListModels fetches the full server catalog through the official CLI's
// signing contract: the wasm COSY context (uid + device token folded in)
// prepares the /algo/api/v2/model/list request on the site inference host.
// Returns the parsed models plus the default model key. The catalog parse is
// tolerant: any set of scene arrays is accepted, scenes are read in a
// deterministic order (assistant and chat, then agent, then CLI, then the
// rest by name), and the earliest enabled is_default entry wins.
func ListModels(ctx context.Context, profile Profile, uid, accessToken string) ([]Model, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(accessToken) == "" {
		return nil, "", fmt.Errorf("未登录，无法获取 Qoder 模型列表")
	}
	signed, err := cosy.New(MachineID(), ClientVersion, strings.TrimSpace(uid))
	if err != nil {
		return nil, "", fmt.Errorf("Qoder 签名上下文初始化失败: %w", err)
	}
	defer signed.Close()
	if err := signed.RefreshAuthFields(strings.TrimSpace(accessToken)); err != nil {
		return nil, "", fmt.Errorf("Qoder 签名材料注入失败: %w", err)
	}
	prepared, err := signed.PrepareRequest(strings.TrimRight(profile.InferBase, "/"), "/algo/api/v2/model/list", http.MethodGet, "auth", "", "")
	if err != nil {
		return nil, "", fmt.Errorf("Qoder 签名请求构建失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, prepared.URL, nil)
	if err != nil {
		return nil, "", err
	}
	for key, value := range prepared.Headers {
		req.Header.Set(key, value)
	}
	req.Header.Set("User-Agent", UserAgent)
	resp, err := oauth.DoNoFollow(req)
	if err != nil {
		return nil, "", fmt.Errorf("获取 Qoder 模型列表失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, "", fmt.Errorf("读取 Qoder 模型列表响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("获取 Qoder 模型列表失败 (HTTP %d): %s", resp.StatusCode, truncateForError(body))
	}
	models, defaultKey, err := parseCatalog(body)
	if err != nil {
		return nil, "", err
	}
	// Remember after a successful live fetch only. Parsing a fixture must
	// not rewrite the process-wide name map.
	RememberModels(models)
	return models, defaultKey, nil
}

// parseCatalog accepts {scene: [entry...]} where every scene name is allowed.
// The earliest enabled is_default entry wins; scenes are visited in a stable
// order so the chosen default does not depend on Go map iteration order.
func parseCatalog(body []byte) ([]Model, string, error) {
	var scenes map[string]json.RawMessage
	if err := json.Unmarshal(body, &scenes); err != nil {
		return nil, "", fmt.Errorf("Qoder 模型列表响应无法解析: %w", err)
	}
	var models []Model
	anyEnabled := false
	for _, scene := range sortedScenes(scenes) {
		var entries []json.RawMessage
		if err := json.Unmarshal(scenes[scene], &entries); err != nil {
			continue
		}
		for _, rawEntry := range entries {
			model, ok := parseModel(rawEntry, scene)
			if !ok {
				continue
			}
			models = append(models, model)
			if model.Enabled {
				anyEnabled = true
			}
		}
	}
	if len(models) == 0 {
		return nil, "", fmt.Errorf("Qoder 模型列表为空")
	}
	// A catalog that marks any row on still hides the rows marked off.
	// The live account catalog sends enable:false on every row (status
	// stays idle). That flag is no longer an availability gate. The
	// settings picker is the chat list, so only assistant/chat/agent/cli
	// are turned back on when those scenes have rows.
	if !anyEnabled {
		promoteIdleCatalog(models)
	}
	return models, defaultModelKey(models), nil
}

// promoteIdleCatalog turns rows back on when the whole catalog is marked
// off. Chat-facing scenes win when any of them has a row; otherwise every
// row stays, so a catalog that only lists qbot is not empty.
func promoteIdleCatalog(models []Model) {
	hasChat := false
	for i := range models {
		if chatScene(models[i].Scene) {
			hasChat = true
			break
		}
	}
	for i := range models {
		if hasChat && !chatScene(models[i].Scene) {
			continue
		}
		models[i].Enabled = true
	}
}

func defaultModelKey(models []Model) string {
	fallback := ""
	for _, model := range models {
		if !model.Enabled || model.Key == "" {
			continue
		}
		if model.IsDefault {
			return model.Key
		}
		if fallback == "" {
			fallback = model.Key
		}
	}
	return fallback
}

func chatScene(scene string) bool {
	return sceneRank(scene) < 3
}

// ModelLabel is the name shown in provider settings. The catalog key
// (dfmodel, qmodel_38max, auto) stays on the chat wire.
func ModelLabel(model Model) string {
	key := strings.TrimSpace(model.Key)
	name := strings.TrimSpace(model.DisplayName)
	if name == "" || strings.EqualFold(name, key) {
		return key
	}
	return name
}

// EnabledCatalog returns one display name per enabled model, in catalog
// order, plus the display name of the default model. The same model listed
// under several scenes is kept once.
func EnabledCatalog(models []Model) (labels []string, defaultLabel string) {
	// The default flag can sit on a later scene's copy of a key that was
	// already listed. Pick that key before dedupe, matching parseCatalog.
	defaultKey := ""
	for _, model := range models {
		if !model.Enabled || !model.IsDefault {
			continue
		}
		if key := strings.TrimSpace(model.Key); key != "" {
			defaultKey = key
			break
		}
	}
	seenKey := make(map[string]struct{}, len(models))
	seenLabel := make(map[string]struct{}, len(models))
	labelByKey := make(map[string]string, len(models))
	var first string
	for _, model := range models {
		if !model.Enabled {
			continue
		}
		key := strings.TrimSpace(model.Key)
		if key == "" {
			continue
		}
		if _, ok := seenKey[key]; ok {
			continue
		}
		seenKey[key] = struct{}{}
		label := ModelLabel(model)
		if label == "" {
			continue
		}
		fold := strings.ToLower(label)
		if _, ok := seenLabel[fold]; ok {
			continue
		}
		seenLabel[fold] = struct{}{}
		labels = append(labels, label)
		labelByKey[key] = label
		if first == "" {
			first = label
		}
	}
	if label := labelByKey[defaultKey]; label != "" {
		return labels, label
	}
	return labels, first
}

// sortedScenes orders the catalog scenes deterministically: assistant and
// chat first, then agent, then CLI, then everything else by name. Unknown
// scenes rank last, so app stays behind assistant.
func sortedScenes(scenes map[string]json.RawMessage) []string {
	names := make([]string, 0, len(scenes))
	for scene := range scenes {
		names = append(names, scene)
	}
	sort.Slice(names, func(i, j int) bool {
		pi, pj := sceneRank(names[i]), sceneRank(names[j])
		if pi == pj {
			return names[i] < names[j]
		}
		return pi < pj
	})
	return names
}

func sceneRank(scene string) int {
	switch scene {
	case "assistant", "chat":
		return 0
	case "agent":
		return 1
	case "cli":
		return 2
	default:
		return 3
	}
}

type rawModel struct {
	Key         string   `json:"key"`
	ModelKey    string   `json:"model_key"`
	DisplayName string   `json:"display_name"`
	Name        string   `json:"name"`
	IsDefault   bool     `json:"is_default"`
	Enable      any      `json:"enable"` // bool or 0/1. Missing means available. All-false is not a filter.
	IsReasoning bool     `json:"is_reasoning"`
	IsVL        bool     `json:"is_vl"`
	MaxInput    int      `json:"max_input_tokens"`
	MaxOutput   int      `json:"max_output_tokens"`
	Tags        []string `json:"tags"`
}

func truthy(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case float64:
		return v != 0
	case int:
		return v != 0
	default:
		return true
	}
}

func parseModel(raw json.RawMessage, scene string) (Model, bool) {
	if len(raw) == 0 {
		return Model{}, false
	}
	var entry rawModel
	if err := json.Unmarshal(raw, &entry); err != nil {
		return Model{}, false
	}
	key := strings.TrimSpace(entry.Key)
	if key == "" {
		key = strings.TrimSpace(entry.ModelKey)
	}
	if key == "" {
		return Model{}, false
	}
	display := strings.TrimSpace(entry.DisplayName)
	if display == "" {
		display = strings.TrimSpace(entry.Name)
	}
	enabled := truthy(entry.Enable)
	return Model{
		Key:         key,
		DisplayName: display,
		IsDefault:   entry.IsDefault,
		Enabled:     enabled,
		Reasoning:   entry.IsReasoning,
		Vision:      entry.IsVL,
		MaxInput:    entry.MaxInput,
		MaxOutput:   entry.MaxOutput,
		Tags:        entry.Tags,
		Scene:       scene,
	}, true
}
