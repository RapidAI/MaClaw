package guiapp

import (
	"strings"
	"sync"
	"testing"
	"time"
)

// S4b: read-only preflight doctor report for Skydive (inspired by
// qybaihe/skyphone's structured DoctorCheck). Calling SkydiveDoctor must
// have zero side effects: it never modifies config, never triggers an ASR
// download, never acquires or releases the desktop lease, and never leaks
// credentials, usernames, or screen text.

const (
	skydiveDoctorOK   = "ok"
	skydiveDoctorWarn = "warn"
	skydiveDoctorFail = "fail"
)

// SkydiveDoctorCheck is one structured readiness check.
type SkydiveDoctorCheck struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

// SkydiveDoctorSummary counts check statuses in a report.
type SkydiveDoctorSummary struct {
	OK   int `json:"ok"`
	Warn int `json:"warn"`
	Fail int `json:"fail"`
}

// SkydiveDoctorReport is the structured readiness snapshot returned by
// App.SkydiveDoctor and embedded in App.SkydiveDiagnostics.
type SkydiveDoctorReport struct {
	OK      bool                 `json:"ok"`
	Summary SkydiveDoctorSummary `json:"summary"`
	Checks  []SkydiveDoctorCheck `json:"checks"`
}

var (
	skydiveDoctorModelFn    = skydiveDoctorCheckModel
	skydiveDoctorASRFn      = skydiveDoctorCheckASR
	skydiveDoctorLeaseFn    = skydiveDoctorCheckLease
	skydiveDoctorUIPIFn     = skydiveDoctorCheckUIPI
	skydiveDoctorShortcutFn = skydiveDoctorCheckShortcut
)

func skydiveDoctorCheckModel(a *App) SkydiveDoctorCheck {
	if a == nil {
		return SkydiveDoctorCheck{
			ID:      "model_service",
			Status:  skydiveDoctorFail,
			Message: "应用尚未初始化，无法读取模型配置",
			Fix:     "请等待应用启动完成后重试",
		}
	}
	cfg := skydiveLLMConfig(a)
	if strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return SkydiveDoctorCheck{
			ID:      "model_service",
			Status:  skydiveDoctorFail,
			Message: "未配置可用模型服务",
			Fix:     "请在设置中配置支持视觉或文本的模型服务",
		}
	}
	if supports, ok := skydiveVisionOverride(a); ok && !supports {
		return SkydiveDoctorCheck{
			ID:      "model_service",
			Status:  skydiveDoctorWarn,
			Message: "当前模型不支持视觉，将降级为纯文本控件模式",
			Fix:     "建议切换为支持图像输入的视觉模型以获得完整桌面操作能力",
		}
	}
	return SkydiveDoctorCheck{
		ID:      "model_service",
		Status:  skydiveDoctorOK,
		Message: "模型服务已就绪" + skydiveDualSpeedDoctorNote(a),
	}
}

func skydiveDoctorCheckASR(a *App) SkydiveDoctorCheck {
	if a == nil {
		return SkydiveDoctorCheck{
			ID:      "asr_ready",
			Status:  skydiveDoctorWarn,
			Message: "无法检测语音识别状态",
		}
	}
	if a.IsASRReady() {
		return SkydiveDoctorCheck{
			ID:      "asr_ready",
			Status:  skydiveDoctorOK,
			Message: "本地语音识别已就绪",
		}
	}
	return SkydiveDoctorCheck{
		ID:      "asr_ready",
		Status:  skydiveDoctorWarn,
		Message: "本地语音识别未开启或模型未下载",
		Fix:     "点击开启 Skydive 时将自动启用语音识别并补齐模型",
	}
}

func skydiveDoctorCheckLease() SkydiveDoctorCheck {
	if skydiveForeignLease() {
		return SkydiveDoctorCheck{
			ID:      "desktop_lease",
			Status:  skydiveDoctorFail,
			Message: "桌面控制权正被其他进程占用",
			Fix:     "请先停止占用桌面的其他代理或实例",
		}
	}
	return SkydiveDoctorCheck{
		ID:      "desktop_lease",
		Status:  skydiveDoctorOK,
		Message: "桌面控制权可用",
	}
}

func skydiveDoctorCheckUIPI() SkydiveDoctorCheck {
	if !skydiveUIPIPrecheckEnabled() || skydiveUIPIPrecheck == nil {
		return SkydiveDoctorCheck{
			ID:      "uipi_foreground",
			Status:  skydiveDoctorOK,
			Message: "前台窗口权限预检已关闭",
		}
	}
	allowed, _ := skydiveUIPIPrecheck(0, 0, false)
	if !allowed {
		return SkydiveDoctorCheck{
			ID:      "uipi_foreground",
			Status:  skydiveDoctorWarn,
			Message: "当前前台窗口权限高于本进程（UIPI），无法自动注入鼠标键盘",
			Fix:     "切换到普通权限窗口，或手动操作该管理员窗口",
		}
	}
	return SkydiveDoctorCheck{
		ID:      "uipi_foreground",
		Status:  skydiveDoctorOK,
		Message: "当前前台窗口允许输入注入",
	}
}

func skydiveDoctorCheckShortcut(a *App) SkydiveDoctorCheck {
	chord := skydiveStopShortcutChordFor(a)
	if strings.TrimSpace(chord) == "" {
		return SkydiveDoctorCheck{
			ID:      "stop_shortcut",
			Status:  skydiveDoctorWarn,
			Message: "未配置全局急停快捷键",
			Fix:     "建议在设置中配置 Skydive 停止快捷键（默认 Ctrl+Shift+M）",
		}
	}
	skydiveStopShortcutMu.Lock()
	held := skydiveStopShortcutHeldChord
	skydiveStopShortcutMu.Unlock()
	if skydiveArmed() && held == "" {
		return SkydiveDoctorCheck{
			ID:      "stop_shortcut",
			Status:  skydiveDoctorWarn,
			Message: "全局急停快捷键未成功注册（可能被其他程序占用）",
			Fix:     "可在设置中更换快捷键，或使用语音“停止”与侧边栏按钮急停",
		}
	}
	return SkydiveDoctorCheck{
		ID:      "stop_shortcut",
		Status:  skydiveDoctorOK,
		Message: "急停快捷键已配置（" + chord + "）",
	}
}

const skydiveDoctorDiagCacheTTL = 5 * time.Second

var (
	skydiveDoctorCacheMu     sync.Mutex
	skydiveDoctorCacheReport SkydiveDoctorReport
	skydiveDoctorCacheAt     time.Time
	skydiveDoctorCacheApp    *App
)

// skydiveDoctorForDiagnostics returns a short-TTL cached doctor report for
// high-frequency polling in SkydiveDiagnostics() so background UI polls do
// not repeatedly hit disk via LoadConfig every 2s. Direct App.SkydiveDoctor()
// calls and unit tests always evaluate fresh.
func skydiveDoctorForDiagnostics(a *App) SkydiveDoctorReport {
	if testing.Testing() {
		return a.SkydiveDoctor()
	}
	now := skydiveNowFn()
	skydiveDoctorCacheMu.Lock()
	if skydiveDoctorCacheApp == a && !skydiveDoctorCacheAt.IsZero() && now.Sub(skydiveDoctorCacheAt) < skydiveDoctorDiagCacheTTL {
		cached := skydiveDoctorCacheReport
		skydiveDoctorCacheMu.Unlock()
		return cached
	}
	skydiveDoctorCacheMu.Unlock()

	report := a.SkydiveDoctor()
	skydiveDoctorCacheMu.Lock()
	skydiveDoctorCacheApp = a
	skydiveDoctorCacheReport = report
	skydiveDoctorCacheAt = now
	skydiveDoctorCacheMu.Unlock()
	return report
}

// SkydiveDoctor evaluates Skydive's readiness without mutating any state.
func (a *App) SkydiveDoctor() SkydiveDoctorReport {
	checks := []SkydiveDoctorCheck{
		skydiveDoctorModelFn(a),
		skydiveDoctorASRFn(a),
		skydiveDoctorLeaseFn(),
		skydiveDoctorUIPIFn(),
		skydiveDoctorShortcutFn(a),
	}
	var summary SkydiveDoctorSummary
	for _, c := range checks {
		switch c.Status {
		case skydiveDoctorOK:
			summary.OK++
		case skydiveDoctorWarn:
			summary.Warn++
		case skydiveDoctorFail:
			summary.Fail++
		}
	}
	return SkydiveDoctorReport{
		OK:      summary.Fail == 0,
		Summary: summary,
		Checks:  checks,
	}
}
