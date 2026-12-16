package guiapp

import (
	"strings"
	"time"
)

// 布宝工作台的授权档位在派发那一刻钉在任务上（P0-3）。
//
// 只写这件任务自己的会话级黏性权限记录，不触碰全局 subagent_full_access：
// 「始终授权」只在布宝工作台内生效，重启回到「跟随全局」。后来改工作台档位
// 只影响之后派发的任务，已经派出去的活沿用派发时的快照。

// bubaoNormalizeTaskPermissionMode 把工作台档位归一成 request | workspace |
// full；空值、"global"（跟随全局）与未知值都返回空串（不钉）。
func bubaoNormalizeTaskPermissionMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "request", "ask":
		return "request"
	case "workspace":
		return "workspace"
	case "full":
		return "full"
	default:
		return ""
	}
}

// bubaoPinTaskPermissionFn is the seam that pins a tier on one fresh task.
// Tests replace it to assert what reached the create path without standing up
// a full IM hander; production pins through the task owner's sticky memory.
var bubaoPinTaskPermissionFn = func(a *App, projectPath, mode string) {
	a.bubaoPinTaskPermission(projectPath, mode)
}

// bubaoPinTaskPermission pins a permission tier on the task's own owner.
// A nil App / empty path / non-pinnable mode is a silent no-op: the task still
// runs under today's default behavior.
func (a *App) bubaoPinTaskPermission(projectPath, mode string) {
	if a == nil {
		return
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	mode = bubaoNormalizeTaskPermissionMode(mode)
	if projectPath == "" || mode == "" {
		return
	}
	a.ensureInteractionInfra()
	hubClient := a.ensureHubClient()
	if hubClient == nil {
		return
	}
	handler := hubClient.ensureIMHandler()
	if handler == nil {
		return
	}
	handler.pinTaskPermissionMode(projectSessionOwnerID(projectPath), mode)
	// 钉定动作留审计：哪件任务、哪个档位、什么时候派发的。
	recordSubAgentPermissionModeAudit(a, mode == "full")
}

// BubaoTaskPermissionSnapshot 是任务派发那一刻定死的授权档位快照（P0-3 3B）。
//
// 它随任务元数据（run record）持久，确认门、进度视图、板面与审计共读同一
// 个字段；缺省（旧任务 / 旧数据）回落全局设置。
//   - Mode: request | workspace | full；空 = 跟随全局
//   - Source: workbench（工作台派发）| remote（远端执行，本机无法强制）| fallback（自动流程回落）
//   - DispatchAt: 派发时刻（RFC3339）
//   - Enforced: 本机是否能强制；远端任务为 false，界面显示「由远端决定」
type BubaoTaskPermissionSnapshot struct {
	Mode       string `json:"mode,omitempty"`
	Source     string `json:"source,omitempty"`
	DispatchAt string `json:"dispatch_at,omitempty"`
	Enforced   bool   `json:"enforced"`
}

// Clone 深拷贝快照（nil 安全）。
func (s *BubaoTaskPermissionSnapshot) Clone() *BubaoTaskPermissionSnapshot {
	if s == nil {
		return nil
	}
	copy := *s
	return &copy
}

// bubaoExplicitTaskPermissionSnapshot 把用户显式选的档位做成快照。空 / 未知
// / global 返回 nil（跟随全局，不写快照，缺字段回落全局）。
func bubaoExplicitTaskPermissionSnapshot(mode string) *BubaoTaskPermissionSnapshot {
	mode = bubaoNormalizeTaskPermissionMode(mode)
	if mode == "" {
		return nil
	}
	return &BubaoTaskPermissionSnapshot{
		Mode:       mode,
		Source:     "workbench",
		DispatchAt: time.Now().UTC().Format(time.RFC3339),
		Enforced:   true,
	}
}

// bubaoRemoteTaskPermissionSnapshot 标记远端执行的任务：本机不提供免确认
// 承诺，界面显示「由远端决定」。
func bubaoRemoteTaskPermissionSnapshot() *BubaoTaskPermissionSnapshot {
	return &BubaoTaskPermissionSnapshot{
		Source:     "remote",
		DispatchAt: time.Now().UTC().Format(time.RFC3339),
		Enforced:   false,
	}
}

// bubaoPermissionSnapshotForDispatch 是派发快照的唯一入口。
//
// origin=user 是新派发（主对话、拆解、调度、巡场建议确认后、定时项）：取
// 工作台当前档位；origin=auto 是自动续跑（watcher 改进 / 重试、已有任务插
// 需求、同一任务的后续命令）：沿用任务已有快照，不重新取工作台档位，更不
// 得升档；任务没有快照时按「跟随全局」安全回落。
func bubaoPermissionSnapshotForDispatch(origin, requestedMode string, existing *BubaoTaskPermissionSnapshot) *BubaoTaskPermissionSnapshot {
	if strings.EqualFold(strings.TrimSpace(origin), "auto") {
		if existing != nil {
			return existing.Clone()
		}
		return &BubaoTaskPermissionSnapshot{Source: "fallback", Enforced: true}
	}
	return bubaoExplicitTaskPermissionSnapshot(requestedMode)
}

// bubaoPermissionSnapshotFullAccess 把任务快照换算成「是否跳过常规确认」。
// 远端任务本机不生效，按全局开关处理；缺省 / 空模式回落全局。
func bubaoPermissionSnapshotFullAccess(snap *BubaoTaskPermissionSnapshot, global bool) bool {
	if snap == nil {
		return global
	}
	if !snap.Enforced {
		return global
	}
	switch bubaoNormalizeTaskPermissionMode(snap.Mode) {
	case "full":
		return true
	case "request", "workspace":
		return false
	default:
		return global
	}
}

// bubaoTaskPermissionSnapshotForOwner 按 owner 找到该任务派发时的快照。
func (a *App) bubaoTaskPermissionSnapshotForOwner(ownerID string) *BubaoTaskPermissionSnapshot {
	if a == nil {
		return nil
	}
	path := projectPathFromSessionOwnerID(strings.TrimSpace(ownerID))
	if path == "" {
		return nil
	}
	return a.bubaoTaskPermissionSnapshotForPath(path)
}

// bubaoTaskPermissionSnapshotForPath 读任务快照（只读，不初始化任何基础设施）。
func (a *App) bubaoTaskPermissionSnapshotForPath(path string) *BubaoTaskPermissionSnapshot {
	if a == nil {
		return nil
	}
	path = normalizeProjectSessionPath(path)
	if path == "" {
		return nil
	}
	a.mcpRunsMu.Lock()
	rec := a.mcpRuns[path]
	var snap *BubaoTaskPermissionSnapshot
	if rec != nil && rec.Permission != nil {
		snap = rec.Permission.Clone()
	}
	a.mcpRunsMu.Unlock()
	return snap
}
