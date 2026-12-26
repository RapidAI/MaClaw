package guiapp

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// 布宝的异常台账。
//
// 布宝自己盯着的任务失败、它替用户做的改动没有按预期生效、运维循环里的
// 动作报错 —— 这些「异常」以前只出现在某一轮汇报或某一行日志里，没有一
// 个统一的去处。这里把它们记成一条条台账：
//
//   - 同一个目标、同一种异常只留一条未处理的（Attempts 累加，LastAt 更新），
//     不刷屏；
//   - 处理好了就标成 resolved，留时间与结果，不删历史；
//   - 台账落在数据目录的 bubao_incidents.json，重启后还在；
//   - 布宝的数据面有 incident.list / incident.read / incident.resolve，
//     所以它读得到自己经手的异常，也能在处理完把它标掉。

const (
	// bubaoIncidentStatusOpen 是还没处理完的异常。
	bubaoIncidentStatusOpen = "open"
	// bubaoIncidentStatusResolved 是已经处理完的异常。
	bubaoIncidentStatusResolved = "resolved"
	// bubaoIncidentDefaultLimit 是一次读台账的默认条数。
	bubaoIncidentDefaultLimit = 50
	// bubaoIncidentMaxLimit 是一次读台账的条数上限（limit 传过大也不放大响应）。
	bubaoIncidentMaxLimit = 500
	// 台账字段的长度上限：异常细节来自任意错误信息/模型输出，不能无限膨胀。
	bubaoIncidentKindMaxRunes   = 80
	bubaoIncidentTargetMaxRunes = 500
	bubaoIncidentTitleMaxRunes  = 200
	bubaoIncidentDetailMaxRunes = 2000
)

func bubaoIncidentCleanKind(kind string) string {
	return clipBubaoRunes(strings.TrimSpace(kind), bubaoIncidentKindMaxRunes)
}

func bubaoIncidentCleanTarget(target string) string {
	return clipBubaoRunes(strings.TrimSpace(target), bubaoIncidentTargetMaxRunes)
}

// BubaoIncident 是台账里的一条异常。
type BubaoIncident struct {
	// ID 是稳定的去重键（kind|target）。
	ID string `json:"id"`
	// Kind 是异常的种类：task_failed / task_stalled / config_patch_failed / ops_action_failed …
	Kind string `json:"kind"`
	// Target 是出问题的对象：任务目录、配置键组合、动作与目标等。
	Target string `json:"target"`
	// Title 是给人看的一句标题。
	Title string `json:"title"`
	// Detail 是异常细节（失败原因、校验差异、回滚结果）。
	Detail string `json:"detail,omitempty"`
	// Status 是 open / resolved。
	Status string `json:"status"`
	// Attempts 是同一异常被看见的次数。
	Attempts int `json:"attempts"`
	// FirstAt / LastAt / ResolvedAt 是 RFC3339 时间。
	FirstAt    string `json:"first_at"`
	LastAt     string `json:"last_at"`
	ResolvedAt string `json:"resolved_at,omitempty"`
}

// bubaoIncidentFile 是台账的落盘结构。
type bubaoIncidentFile struct {
	Incidents []BubaoIncident `json:"incidents"`
}

// bubaoIncidentStore 给台账文件加一把进程内锁：写是读-改-写，两个 goroutine
// 同时记两条异常时不能互相覆盖。
var bubaoIncidentStore struct {
	sync.Mutex
}

func (a *App) bubaoIncidentPath() string {
	if a == nil {
		return ""
	}
	dir := strings.TrimSpace(a.GetDataDir())
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "bubao_incidents.json")
}

func bubaoIncidentID(kind, target string) string {
	return bubaoIncidentCleanKind(kind) + "|" + bubaoIncidentCleanTarget(target)
}

// bubaoIncidentLoadLocked 读台账（SQLite 关系表，首次自动迁移旧 bubao_incidents.json）。
func (a *App) bubaoIncidentLoadLocked() []BubaoIncident {
	path := a.bubaoIncidentPath()
	if path == "" {
		return nil
	}
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		log.Printf("[bubao] open incidents db failed path=%s err=%v", path, err)
		return nil
	}
	if raw, readErr := os.ReadFile(path); readErr == nil && len(strings.TrimSpace(string(raw))) > 0 {
		var file bubaoIncidentFile
		if decErr := json.Unmarshal(raw, &file); decErr == nil {
			if writeBubaoIncidentsSQLite(db, file.Incidents) == nil {
				_ = os.Rename(path, path+".migrated")
			}
			return file.Incidents
		}
	}
	items, err := readBubaoIncidentsSQLite(db)
	if err != nil {
		log.Printf("[bubao] read incidents db failed err=%v", err)
		return nil
	}
	return items
}

func (a *App) bubaoIncidentSaveLocked(items []BubaoIncident) error {
	path := a.bubaoIncidentPath()
	if path == "" {
		return nil
	}
	db, err := openGuiappMiscDB(filepath.Dir(path))
	if err != nil {
		return err
	}
	return writeBubaoIncidentsSQLite(db, items)
}

// bubaoIncidentRecord 记一条异常：打开着的同一条只累加次数并刷新细节。
func (a *App) bubaoIncidentRecord(kind, target, title, detail string) *BubaoIncident {
	if a == nil {
		return nil
	}
	kind = bubaoIncidentCleanKind(kind)
	target = bubaoIncidentCleanTarget(target)
	if kind == "" || target == "" {
		return nil
	}
	title = clipBubaoRunes(strings.TrimSpace(title), bubaoIncidentTitleMaxRunes)
	detail = clipBubaoRunes(strings.TrimSpace(detail), bubaoIncidentDetailMaxRunes)
	now := time.Now().Format(time.RFC3339)
	bubaoIncidentStore.Lock()
	defer bubaoIncidentStore.Unlock()
	items := a.bubaoIncidentLoadLocked()
	id := bubaoIncidentID(kind, target)
	var hit *BubaoIncident
	for i := range items {
		if items[i].ID == id && items[i].Status == bubaoIncidentStatusOpen {
			hit = &items[i]
			break
		}
	}
	if hit != nil {
		hit.Attempts++
		hit.LastAt = now
		if strings.TrimSpace(title) != "" {
			hit.Title = strings.TrimSpace(title)
		}
		if strings.TrimSpace(detail) != "" {
			hit.Detail = strings.TrimSpace(detail)
		}
	} else {
		items = append(items, BubaoIncident{
			ID:       id,
			Kind:     kind,
			Target:   target,
			Title:    strings.TrimSpace(title),
			Detail:   strings.TrimSpace(detail),
			Status:   bubaoIncidentStatusOpen,
			Attempts: 1,
			FirstAt:  now,
			LastAt:   now,
		})
		hit = &items[len(items)-1]
	}
	if err := a.bubaoIncidentSaveLocked(items); err != nil {
		log.Printf("[bubao] save incidents failed err=%v", err)
	}
	out := *hit
	return &out
}

// bubaoIncidentResolve 把某一种、某个目标的未处理异常标成已处理。
// 返回是否真的标掉了一条（没有打开着的同一条时返回 false）。
func (a *App) bubaoIncidentResolve(kind, target string) bool {
	if a == nil {
		return false
	}
	kind = bubaoIncidentCleanKind(kind)
	target = bubaoIncidentCleanTarget(target)
	if kind == "" || target == "" {
		return false
	}
	return a.bubaoIncidentResolveWhere(func(item BubaoIncident) bool {
		return item.Kind == kind && item.Target == target
	})
}

// bubaoIncidentResolveByID 按 ID 标掉一条未处理异常。
func (a *App) bubaoIncidentResolveByID(id string) bool {
	id = strings.TrimSpace(id)
	if a == nil || id == "" {
		return false
	}
	return a.bubaoIncidentResolveWhere(func(item BubaoIncident) bool {
		return item.ID == id
	})
}

func (a *App) bubaoIncidentResolveWhere(match func(BubaoIncident) bool) bool {
	bubaoIncidentStore.Lock()
	defer bubaoIncidentStore.Unlock()
	items := a.bubaoIncidentLoadLocked()
	now := time.Now().Format(time.RFC3339)
	changed := false
	for i := range items {
		if items[i].Status != bubaoIncidentStatusOpen || !match(items[i]) {
			continue
		}
		items[i].Status = bubaoIncidentStatusResolved
		items[i].ResolvedAt = now
		items[i].LastAt = now
		changed = true
	}
	if !changed {
		return false
	}
	if err := a.bubaoIncidentSaveLocked(items); err != nil {
		log.Printf("[bubao] save incidents failed err=%v", err)
	}
	return true
}

// bubaoIncidentList 读台账（可按 open / resolved 过滤），未处理的在前，
// 同状态按 LastAt 倒序。
func (a *App) bubaoIncidentList(status string, limit int) []BubaoIncident {
	if a == nil {
		return nil
	}
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "all" || status == "全部" {
		status = ""
	}
	if limit <= 0 {
		limit = bubaoIncidentDefaultLimit
	}
	if limit > bubaoIncidentMaxLimit {
		limit = bubaoIncidentMaxLimit
	}
	bubaoIncidentStore.Lock()
	items := a.bubaoIncidentLoadLocked()
	bubaoIncidentStore.Unlock()
	out := make([]BubaoIncident, 0, len(items))
	for _, item := range items {
		if status != "" && item.Status != status {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return out[i].Status == bubaoIncidentStatusOpen
		}
		if out[i].LastAt != out[j].LastAt {
			return out[i].LastAt > out[j].LastAt
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// bubaoIncidentGet 按 ID 读一条（含已处理的）。
func (a *App) bubaoIncidentGet(id string) (BubaoIncident, bool) {
	id = strings.TrimSpace(id)
	if a == nil || id == "" {
		return BubaoIncident{}, false
	}
	bubaoIncidentStore.Lock()
	defer bubaoIncidentStore.Unlock()
	for _, item := range a.bubaoIncidentLoadLocked() {
		if item.ID == id {
			return item, true
		}
	}
	return BubaoIncident{}, false
}
