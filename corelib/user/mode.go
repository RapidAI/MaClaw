package user

import (
	"os"
	"strings"
	"sync"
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

// ResolveProfileMode 解析当前模式。
//
// 默认 shadow：画像抽取是 LLM 推断，推断错了没人能一眼看出来。
// shadow 跑一段时间能拿到「它会注入什么」的对照记录，确认没问题再切 on（D33）。
func ResolveProfileMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(ProfileModeEnvVar))) {
	case ProfileModeOff:
		return ProfileModeOff
	case ProfileModeOn:
		return ProfileModeOn
	default:
		return ProfileModeShadow
	}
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
)

// RecordShadow 记一条 shadow 对照事件。
func RecordShadow(event ShadowEvent) {
	if event.At.IsZero() {
		event.At = time.Now()
	}
	shadowMu.Lock()
	defer shadowMu.Unlock()
	shadowEvents = append(shadowEvents, event)
	if len(shadowEvents) > shadowEventLimit {
		shadowEvents = shadowEvents[len(shadowEvents)-shadowEventLimit:]
	}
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
