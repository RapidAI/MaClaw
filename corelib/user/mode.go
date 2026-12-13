package user

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 画像总开关（D33）。三态照 corelib/llm/cost_route.go 的现成模式。
const (
	// ProfileModeOff 画像完全不参与：不采集、不注入、不推荐，像今天一样。
	ProfileModeOff = "off"
	// ProfileModeShadow 照常采集与存储，但不注入、不影响推荐。
	ProfileModeShadow = "shadow"
	// ProfileModeOn 全量生效。
	ProfileModeOn = "on"
)

// ProfileModeEnvVar 是总开关的环境变量名。
const ProfileModeEnvVar = "MACLAW_PROFILE"

var configuredProfileMode atomic.Value // stores string: "", "off", "shadow", "on"

// SetConfiguredProfileMode installs the user-configured profile mode loaded
// from AppConfig. An explicit MACLAW_PROFILE environment variable still takes
// precedence as an operator override / kill-switch.
func SetConfiguredProfileMode(mode string) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ProfileModeOff:
		configuredProfileMode.Store(ProfileModeOff)
	case ProfileModeShadow:
		configuredProfileMode.Store(ProfileModeShadow)
	case ProfileModeOn:
		configuredProfileMode.Store(ProfileModeOn)
	default:
		configuredProfileMode.Store("")
	}
}

// ProfileModeFromEnv reports whether MACLAW_PROFILE is explicitly set to a
// recognized mode in the process environment.
func ProfileModeFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ProfileModeEnvVar))) {
	case ProfileModeOff, ProfileModeShadow, ProfileModeOn:
		return true
	default:
		return false
	}
}

// ResolveProfileMode 解析当前模式。
//
// 优先级：环境变量 MACLAW_PROFILE > AppConfig 持久化配置 > 默认 shadow。
// 默认 shadow：画像抽取是 LLM 推断，推断错了没人能一眼看出来。
// shadow 跑一段时间能拿到「它会注入什么」的对照记录，确认没问题再切 on（D33）。
func ResolveProfileMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ProfileModeEnvVar))) {
	case ProfileModeOff:
		return ProfileModeOff
	case ProfileModeOn:
		return ProfileModeOn
	case ProfileModeShadow:
		return ProfileModeShadow
	}
	if v, ok := configuredProfileMode.Load().(string); ok {
		switch v {
		case ProfileModeOff, ProfileModeOn, ProfileModeShadow:
			return v
		}
	}
	return ProfileModeShadow
}

// ProfileModeCollects 说画像要不要照常采集与存储。
// off 模式下画像完全不参与，连采集都不做。
func ProfileModeCollects() bool {
	mode := ResolveProfileMode()
	return mode == ProfileModeShadow || mode == ProfileModeOn
}

// ProfileModeInjects 说画像要不要进提示词与推荐。
// shadow 模式只采集不注入 —— 这是它与 off 的唯一区别。
func ProfileModeInjects() bool {
	return ResolveProfileMode() == ProfileModeOn
}

// Shadow 事件的种类。
const (
	// ShadowKindPromptProfile 主提示词里「本该注入」的画像段。
	ShadowKindPromptProfile = "prompt_profile"
	// ShadowKindPreferenceOverlay 布宝偏好通道里「本该注入」的人层画像。
	ShadowKindPreferenceOverlay = "preference_overlay"
	// ShadowKindDesktopBot MBot 前台理解里「本该注入」的人层画像。
	ShadowKindDesktopBot = "desktop_bot_preferences"
	// ShadowKindPromptProfileSkipped 轻量轮次上「有画像但这一轮不注入」。
	//
	// 轻量轮次走的是另一条提示词构造路，**整条不带画像段** —— 对照面于是
	// **没有这一轮的任何记录**。而 §19.43 步骤 2 明写「期望每轮都有一条
	// `prompt_profile`」：没有记录，运维会把「这一轮是轻量轮次」误当成
	// 「画像是空的」（§19.86）。
	ShadowKindPromptProfileSkipped = "prompt_profile_skipped"
	// ShadowKindSuggestion 布宝开机建议里「本该改哪一条」。
	ShadowKindSuggestion = "suggestion"
	// ShadowKindTaskSuggestions 欢迎页推荐里「本该推哪几条」。
	ShadowKindTaskSuggestions = "task_suggestions"
)

// ShadowEvent 记一条「本该发生但没发生」的事。
//
// shadow 模式的意义全在这：跑够时间后能逐条看「它当时会注入什么」，
// 再决定要不要切 on（§18.1）。
type ShadowEvent struct {
	At      time.Time
	Kind    string
	OwnerID string
	Payload string
}

const shadowEventLimit = 50

var (
	shadowMu     sync.Mutex
	shadowEvents []ShadowEvent
	shadowSink   func(ShadowEvent)
)

// SetShadowSink installs a place to persist shadow events.
//
// 进程内的环形缓冲只有 50 条，重启就没了 —— 「跑够时间再逐条核对」
// （文档 §17.1 的切 on 判据）要跨会话看，记录必须落到文件里。
// guiapp 启动时挂上（guiapp/profile_shadow_log.go）。
func SetShadowSink(sink func(ShadowEvent)) {
	shadowMu.Lock()
	shadowSink = sink
	shadowMu.Unlock()
}

// RecordShadow 记一条 shadow 对照事件。
func RecordShadow(event ShadowEvent) {
	if event.At.IsZero() {
		event.At = time.Now()
	}
	shadowMu.Lock()
	shadowEvents = append(shadowEvents, event)
	if len(shadowEvents) > shadowEventLimit {
		shadowEvents = shadowEvents[len(shadowEvents)-shadowEventLimit:]
	}
	sink := shadowSink
	shadowMu.Unlock()
	if sink == nil {
		return
	}
	// 落盘失败不该拖垮这一轮对话：shadow 只是旁路记录。
	defer func() { _ = recover() }()
	sink(event)
}

// RecentShadowEvents 返回最近的 shadow 事件（最新的在最后）。
func RecentShadowEvents(limit int) []ShadowEvent {
	shadowMu.Lock()
	defer shadowMu.Unlock()
	if limit <= 0 || limit > len(shadowEvents) {
		limit = len(shadowEvents)
	}
	if limit == 0 {
		return nil
	}
	out := make([]ShadowEvent, limit)
	copy(out, shadowEvents[len(shadowEvents)-limit:])
	return out
}

// LastShadowEvent 返回最近一条某类 shadow 事件。
func LastShadowEvent(kind string) (ShadowEvent, bool) {
	shadowMu.Lock()
	defer shadowMu.Unlock()
	for i := len(shadowEvents) - 1; i >= 0; i-- {
		if shadowEvents[i].Kind == kind {
			return shadowEvents[i], true
		}
	}
	return ShadowEvent{}, false
}
