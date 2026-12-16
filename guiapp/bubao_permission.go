package guiapp

import "strings"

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
}
