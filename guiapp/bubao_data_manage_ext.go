package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	coreconfig "github.com/RapidAI/CodeClaw/corelib/config"
)

// 布宝数据面的扩展件：配置字段表、密钥脱敏、配置改动读回校验与回滚、
// 任务重试/改进、异常台账。
//
// 这些能力都落在既有后端方法上（PatchConfigFields / BubaoImproveTask /
// bubaoImproveSend），这里只做「布宝这一层」必须有的规矩：
//
//   - 配置字段表来自 corelib/config 的反射 Schema，不在 GUI 再手写一份；
//   - 配置读完脱敏：布宝知道配没配，但读不到密钥本身；
//   - 配置写后读回核对，不对就改回去 —— 不能嘴上说改好了而面板没变；
//   - 所有失败都进异常台账（bubao_incident.go），布宝读得到、也能标掉。

// bubaoConfigPatchIncidentKind 是配置改动没达到预期的异常种类。
const bubaoConfigPatchIncidentKind = "config_patch_failed"

// bubaoConfigPatchApplyFn 是配置写入的测试接缝：默认调用既有
// PatchConfigFields，测试可以模拟「写进去了但读回来不是那个值」。
var bubaoConfigPatchApplyFn = func(a *App, fields map[string]interface{}) (corelib.AppConfig, error) {
	return a.PatchConfigFields(fields)
}

// bubaoConfigPatchMu 串行化「快照 → 写 → 读回 → 回滚」：两个并发的配置改动
// 交错时，后者的读回会看到前者写进去的值，误判不一致并把对方改回去。
var bubaoConfigPatchMu sync.Mutex

// bubaoDataActionIsRead 报告目录里的动作是不是读动作。
//
// 读入口（BubaoDataRead）的分派以同一份集合为准；运维执行循环靠它判断
// 一个动作该走读还是走写，而不是信模型声明的 mode。
func bubaoDataActionIsRead(id string) bool {
	switch strings.TrimSpace(id) {
	case "task.list", "task.read", "task.progress", "schedule.list", "config.read", "config.schema",
		"skill.list", "mcp.list", "session.list", "session.read", "session.search",
		"session.history.list", "session.history.read",
		"memory.list", "knowledge.list", "knowledge.search", "knowledge.image_search", "knowledge.get", "incident.list", "incident.read":
		return true
	}
	return false
}

// bubaoDataWriteNeedsSecretConfirm 报告这次写是不是在动密钥类配置。
func bubaoDataWriteNeedsSecretConfirm(action string, req BubaoDataWriteRequest) bool {
	if strings.TrimSpace(action) != "config.patch" {
		return false
	}
	for key := range req.Fields {
		if bubaoConfigSecretKey(key) {
			return true
		}
	}
	return false
}

// bubaoDataQueryTokens 把 query 拆成小写过滤词（逗号或空白分隔）。
func bubaoDataQueryTokens(query string) []string {
	fields := strings.FieldsFunc(query, func(r rune) bool {
		return r == ',' || r == '，' || r == ' ' || r == '\t' || r == '\n' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(fields))
	for _, item := range fields {
		item = strings.ToLower(strings.TrimSpace(item))
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// bubaoDataSecretContainers 是「容器本身不是密钥、但里面的值整袋都算凭据」的键：
// MCP 的 headers（Authorization）、本地 MCP 的 env（API_KEY）、认证参数等。
// 这些键名不含 key/secret/token，只靠字段名判断会漏掉。
var bubaoDataSecretContainers = map[string]bool{
	"headers": true, "env": true, "environment": true, "auth_params": true,
	"cookies": true, "cookie": true, "authorization": true,
}

// bubaoDataRedactConfigMap 递归脱敏配置里的密钥字段：有值就换成 "***"，
// 空值保持空（「没配」和「配了」是两件事）。
//
// 除了按字段名识别的密钥，还要处理两类会被漏掉的凭据：
//   - headers / env / auth_params 这类容器里的每一个非空值；
//   - URL 里内嵌的 user:pass（https://user:pass@host/...）。
func bubaoDataRedactConfigMap(m map[string]interface{}) {
	for key, value := range m {
		if bubaoConfigSecretKey(key) {
			if bubaoDataHasSecretValue(value) {
				m[key] = "***"
			}
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(key))
		if bubaoDataSecretContainers[lower] {
			m[key] = bubaoDataRedactSecretContainer(value)
			continue
		}
		if s, ok := value.(string); ok {
			m[key] = bubaoDataRedactURLCredentials(key, s)
			continue
		}
		m[key] = bubaoDataRedactConfigValue(value)
	}
}

// bubaoDataRedactSecretContainer 把一个凭据容器里的非空值全部换成 "***"：
// 保留键名（布宝知道设了哪些 header/env），不保留值。
func bubaoDataRedactSecretContainer(value interface{}) interface{} {
	if m, ok := value.(map[string]interface{}); ok {
		out := make(map[string]interface{}, len(m))
		for k, item := range m {
			if bubaoDataHasSecretValue(item) {
				out[k] = "***"
			} else {
				out[k] = item
			}
		}
		return out
	}
	if bubaoDataHasSecretValue(value) {
		return "***"
	}
	return value
}

// bubaoDataRedactURLCredentials 脱掉 URL 里的 userinfo（用户名/密码）。
func bubaoDataRedactURLCredentials(key, value string) string {
	if strings.TrimSpace(value) == "" {
		return value
	}
	lower := strings.ToLower(key)
	looksURLKey := false
	for _, marker := range []string{"url", "endpoint", "uri", "webhook", "dsn", "proxy"} {
		if strings.Contains(lower, marker) {
			looksURLKey = true
			break
		}
	}
	if !looksURLKey {
		return value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		return value
	}
	// Go 的 URL 序列化会把 * 转义成 %2A，所以这里用一个明确的词而不是 ***。
	parsed.User = url.User("redacted")
	return parsed.String()
}

func bubaoDataRedactConfigValue(value interface{}) interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		bubaoDataRedactConfigMap(v)
		return v
	case []interface{}:
		for i := range v {
			v[i] = bubaoDataRedactConfigValue(v[i])
		}
		return v
	default:
		return value
	}
}

func bubaoDataHasSecretValue(value interface{}) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(v) != ""
	case map[string]interface{}:
		return len(v) > 0
	case []interface{}:
		return len(v) > 0
	default:
		return true
	}
}

// bubaoDataReadConfigSchema 列出所有配置字段：布宝据此知道「有哪些设置、
// 哪些改得动、哪些是密钥、在哪个面板里」。
func (a *App) bubaoDataReadConfigSchema() (map[string]interface{}, error) {
	// 设置面板的反向索引：key → 第一个登记它的面板。
	tabByKey := map[string]string{}
	tabs := make([]string, 0, len(settingsTabFieldKeys))
	for tab := range settingsTabFieldKeys {
		tabs = append(tabs, tab)
	}
	sort.Strings(tabs)
	for _, tab := range tabs {
		for _, key := range settingsTabFieldKeys[tab] {
			if _, exists := tabByKey[key]; !exists {
				tabByKey[key] = tab
			}
		}
	}
	fieldMap := bubaoConfigSchemaFieldMap()
	keys := make([]string, 0, len(fieldMap))
	for key := range fieldMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]map[string]interface{}, 0, len(keys))
	for _, key := range keys {
		meta := fieldMap[key]
		item := map[string]interface{}{
			"key":              meta.Key,
			"type":             meta.Type,
			"title":            meta.Title,
			"description":      meta.Description,
			"secret":           meta.Secret || bubaoConfigSecretKey(meta.Key),
			"scope":            string(meta.Scope),
			"mutable":          meta.Mutable,
			"patchable":        bubaoConfigFieldPatchable(meta.Key),
			"restart_required": meta.RestartRequired,
		}
		if tab := tabByKey[meta.Key]; tab != "" {
			item["tab"] = tab
		}
		items = append(items, item)
	}
	return map[string]interface{}{
		"items":   items,
		"count":   len(items),
		"version": coreconfig.AppConfigSchemaVersion,
	}, nil
}

// bubaoDataConfigSnapshot 读一份完整配置快照（不脱敏，供内部比对与回滚）。
func (a *App) bubaoDataConfigSnapshot() (map[string]interface{}, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	out := map[string]interface{}{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// bubaoDataConfigPatchVerified 写配置并读回核对，不对的键自动改回去。
func (a *App) bubaoDataConfigPatchVerified(fields map[string]interface{}) (map[string]interface{}, error) {
	if len(fields) == 0 {
		return nil, errors.New("没有要改的配置")
	}
	bubaoConfigPatchMu.Lock()
	defer bubaoConfigPatchMu.Unlock()
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	target := strings.Join(keys, ",")
	before, err := a.bubaoDataConfigSnapshot()
	if err != nil {
		return nil, err
	}
	if _, err := bubaoConfigPatchApplyFn(a, fields); err != nil {
		a.bubaoIncidentRecord(bubaoConfigPatchIncidentKind, target, "配置没改成", err.Error())
		return nil, err
	}
	after, err := a.bubaoDataConfigSnapshot()
	if err != nil {
		if rbErr := a.bubaoDataConfigRollback(before, keys); rbErr != nil {
			return nil, fmt.Errorf("配置写完了但读不回来：%v；回滚也没成：%v", err, rbErr)
		}
		a.bubaoIncidentRecord(bubaoConfigPatchIncidentKind, target, "配置写完读不回来", err.Error())
		return nil, fmt.Errorf("配置写完了但读不回来，已经改回去：%v", err)
	}
	mismatched := make([]string, 0)
	for _, key := range keys {
		got, exists := after[key]
		if !exists || !bubaoConfigValueMatches(fields[key], got) {
			mismatched = append(mismatched, key)
		}
	}
	if len(mismatched) == 0 {
		a.bubaoIncidentResolve(bubaoConfigPatchIncidentKind, target)
		changed := make(map[string]interface{}, len(keys))
		for _, key := range keys {
			changed[key] = after[key]
		}
		return changed, nil
	}
	rbErr := a.bubaoDataConfigRollback(before, mismatched)
	detail := fmt.Sprintf("这些键写进去读回来不是期望的值：%s", strings.Join(mismatched, ", "))
	if rbErr != nil {
		detail += fmt.Sprintf("；回滚失败：%v", rbErr)
		a.bubaoIncidentRecord(bubaoConfigPatchIncidentKind, target, "配置改了但没生效", detail)
		return nil, fmt.Errorf("%s；回滚也没成：%v", detail, rbErr)
	}
	a.bubaoIncidentRecord(bubaoConfigPatchIncidentKind, target, "配置改了但没生效", detail)
	return nil, fmt.Errorf("%s，已经改回去了", detail)
}

// bubaoDataConfigRollback 把若干键改回快照里的值。
func (a *App) bubaoDataConfigRollback(before map[string]interface{}, keys []string) error {
	rollback := make(map[string]interface{}, len(keys))
	for _, key := range keys {
		if value, ok := before[key]; ok {
			rollback[key] = value
			continue
		}
		if zero, ok := schemaConfigFieldZeroValue(key); ok && zero != nil {
			rollback[key] = zero
		}
	}
	if len(rollback) == 0 {
		return nil
	}
	_, err := bubaoConfigPatchApplyFn(a, rollback)
	return err
}

// schemaConfigFieldZeroValue 取某字段的零值（从快照里消失了的值要回滚成它）。
func schemaConfigFieldZeroValue(key string) (interface{}, bool) {
	rt := reflect.TypeOf(corelib.AppConfig{})
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if schemaConfigJSONFieldName(field) != key {
			continue
		}
		next := reflect.New(field.Type)
		raw, err := json.Marshal(next.Interface())
		if err != nil {
			return nil, false
		}
		var value interface{}
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, false
		}
		return value, true
	}
	return nil, false
}

// bubaoConfigValueMatches 比较「期望写入的值」和「读回来的值」。
//
// 配置后端会对一些值做归一化（裁剪空白、枚举小写、列表去重排序），所以
// 比较要容忍这些无害差异，但不能容忍值根本没变。
func bubaoConfigValueMatches(want, got interface{}) bool {
	if want == nil {
		return got == nil
	}
	switch w := want.(type) {
	case bool:
		g, ok := got.(bool)
		return ok && g == w
	case string:
		g, ok := got.(string)
		if !ok {
			return false
		}
		wt, gt := strings.TrimSpace(w), strings.TrimSpace(g)
		return wt == gt || strings.EqualFold(wt, gt)
	case int:
		return bubaoConfigNumberMatches(float64(w), got)
	case int64:
		return bubaoConfigNumberMatches(float64(w), got)
	case float64:
		return bubaoConfigNumberMatches(w, got)
	case float32:
		return bubaoConfigNumberMatches(float64(w), got)
	case []string:
		return bubaoConfigListMatches(w, got)
	case []interface{}:
		return bubaoConfigListMatches(w, got)
	case map[string]interface{}:
		g, ok := got.(map[string]interface{})
		if !ok {
			return bubaoConfigJSONEqual(want, got)
		}
		for key, value := range w {
			gv, exists := g[key]
			if !exists || !bubaoConfigValueMatches(value, gv) {
				return false
			}
		}
		return true
	default:
		return bubaoConfigJSONEqual(want, got)
	}
}

func bubaoConfigNumberMatches(want float64, got interface{}) bool {
	switch g := got.(type) {
	case float64:
		return g == want
	case float32:
		return float64(g) == want
	case int:
		return float64(g) == want
	case int64:
		return float64(g) == want
	case json.Number:
		v, err := g.Float64()
		return err == nil && v == want
	}
	return false
}

// bubaoConfigListMatches 列表按「归一化后的集合」比：大小写、前后空白、
// 前导点（".pdf" 和 "pdf" 是同一个格式）和重复项都不算差别 —— 后端会做
// 去重排序归一化（见 normalizeOfficeReadFormats）。
func bubaoConfigListMatches(want interface{}, got interface{}) bool {
	wantItems, ok := bubaoConfigListItems(want)
	if !ok {
		return bubaoConfigJSONEqual(want, got)
	}
	gotItems, ok := bubaoConfigListItems(got)
	if !ok {
		return false
	}
	wantSet := bubaoConfigStringSet(wantItems)
	gotSet := bubaoConfigStringSet(gotItems)
	if len(wantSet) != len(gotSet) {
		return false
	}
	for item := range wantSet {
		if !gotSet[item] {
			return false
		}
	}
	return true
}

func bubaoConfigStringSet(items []string) map[string]bool {
	set := make(map[string]bool, len(items))
	for _, item := range items {
		set[item] = true
	}
	return set
}

func bubaoConfigListItems(value interface{}) ([]string, bool) {
	switch v := value.(type) {
	case []string:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, bubaoConfigListItemNorm(item))
		}
		return out, true
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, bubaoConfigListItemNorm(s))
		}
		return out, true
	default:
		return nil, false
	}
}

func bubaoConfigListItemNorm(value string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(value)), ".")
}

func bubaoConfigJSONEqual(want, got interface{}) bool {
	a, err := json.Marshal(want)
	if err != nil {
		return false
	}
	b, err := json.Marshal(got)
	if err != nil {
		return false
	}
	var av, bv interface{}
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(av, bv)
}

// bubaoDataApplyTaskImprove 让布宝拿用户当初的要求量这个任务的结果。
func (a *App) bubaoDataApplyTaskImprove(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := normalizeProjectSessionPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	res, err := a.BubaoImproveTask(path)
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	sent, _ := res["sent"].(bool)
	satisfied, _ := res["satisfied"].(bool)
	summary, _ := res["summary"].(string)
	summary = strings.TrimSpace(summary)
	message := ""
	switch {
	case satisfied:
		message = "检查过了，这个任务已经达标。"
	case sent:
		message = "它还没达标，我已经让它接着改一轮。"
	default:
		message = "检查过了，还差一些，但我没写出能用的改进命令。"
	}
	if summary != "" {
		message += summary
	}
	return BubaoDataWriteResult{
		Message: message,
		Changed: res,
	}, nil
}

// bubaoDataApplyTaskRetry 让失败/停滞的任务按上一轮的原因再试一遍。
func (a *App) bubaoDataApplyTaskRetry(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	path := normalizeProjectSessionPath(req.ID)
	if path == "" {
		return BubaoDataWriteResult{}, errors.New("没有找到这个任务")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	view, err := a.mcpGetTask(ctx, path, "")
	if err != nil {
		return BubaoDataWriteResult{}, err
	}
	if strings.TrimSpace(view.Status) == mcpStatusRunning {
		return BubaoDataWriteResult{}, errors.New("这个任务还在跑，不用重试")
	}
	reason := bubaoWatchReason(view)
	if reason == "" {
		reason = bubaoReasonFailed
	}
	command := bubaoRetryFallbackCommand(view, reason)
	if err := a.bubaoImproveSend(path, command); err != nil {
		return BubaoDataWriteResult{}, err
	}
	return BubaoDataWriteResult{
		Message: "已经让它按上一轮的原因再试一遍。",
		Changed: map[string]interface{}{
			"status":  "retrying",
			"command": command,
		},
	}, nil
}

// --- 异常台账 ---

func (a *App) bubaoDataReadIncidentList(status string, limit int) (map[string]interface{}, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "all" || status == "全部" {
		status = ""
	}
	if status != "" && status != bubaoIncidentStatusOpen && status != bubaoIncidentStatusResolved {
		return nil, fmt.Errorf("异常状态只能是 open 或 resolved：%s", status)
	}
	items := a.bubaoIncidentList(status, limit)
	rows := make([]map[string]interface{}, 0, len(items))
	for _, item := range items {
		rows = append(rows, map[string]interface{}{
			"id":          item.ID,
			"kind":        item.Kind,
			"target":      item.Target,
			"title":       item.Title,
			"detail":      item.Detail,
			"status":      item.Status,
			"attempts":    item.Attempts,
			"first_at":    item.FirstAt,
			"last_at":     item.LastAt,
			"resolved_at": item.ResolvedAt,
		})
	}
	return map[string]interface{}{"items": rows, "count": len(rows)}, nil
}

func (a *App) bubaoDataReadIncident(id string) (map[string]interface{}, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("没有说是哪一条异常")
	}
	item, ok := a.bubaoIncidentGet(id)
	if !ok {
		return nil, errors.New("没有找到这条异常")
	}
	return map[string]interface{}{
		"id":          item.ID,
		"kind":        item.Kind,
		"target":      item.Target,
		"title":       item.Title,
		"detail":      item.Detail,
		"status":      item.Status,
		"attempts":    item.Attempts,
		"first_at":    item.FirstAt,
		"last_at":     item.LastAt,
		"resolved_at": item.ResolvedAt,
	}, nil
}

func (a *App) bubaoDataApplyIncidentResolve(req BubaoDataWriteRequest) (BubaoDataWriteResult, error) {
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return BubaoDataWriteResult{}, errors.New("没有说是哪一条异常")
	}
	if _, ok := a.bubaoIncidentGet(id); !ok {
		return BubaoDataWriteResult{}, errors.New("没有找到这条异常")
	}
	if !a.bubaoIncidentResolveByID(id) {
		return BubaoDataWriteResult{Message: "这条异常本来就是处理完的。"}, nil
	}
	return BubaoDataWriteResult{
		Message: "这条异常标成处理完了。",
		Changed: map[string]interface{}{"id": id, "status": bubaoIncidentStatusResolved},
	}, nil
}
