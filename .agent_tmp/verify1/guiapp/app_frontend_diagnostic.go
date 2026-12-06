package guiapp

import (
	"encoding/json"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/botlog"
)

// LogFrontendDiagnostic lets narrowly-scoped frontend diagnostics reach the
// main ~/.maclaw log (and registration.log when tag=onboarding). Callers must
// avoid sending full user/assistant content.
func (a *App) LogFrontendDiagnostic(payload map[string]interface{}) {
	if len(payload) == 0 {
		return
	}
	// Performance marks are handled before the generic path so they feed the
	// startup timeline instead of only landing as log text. The frontend
	// reports these because only the renderer knows when a frame was actually
	// painted.
	//
	// The tag is compared with a string assertion rather than == so a payload
	// decoded through Wails' JSON bridge (where the value may arrive as a
	// non-string) still routes here.
	if stage, _ := payload["stage"].(string); stage != "" {
		if tag, _ := payload["tag"].(string); tag == "startup-trace" {
			a.noteFrontendPerfStage(stage, payload)
		}
	}
	// A bot-pipeline report joins the per-bot pipeline file instead of only
	// the shared log: the delivery chain's ack decisions happen in the
	// renderer, and without them the per-bot log shows a Hub say with no
	// trace of why the ack never left the page.
	if tag, _ := payload["tag"].(string); tag == "bot-pipeline" {
		writeFrontendBotPipeline(payload)
	}
	encoded, err := json.Marshal(sanitizeFrontendDiagnosticPayload(payload))
	if err != nil {
		log.Printf("[frontend-diagnostic] marshal_error=%v", err)
		return
	}
	// Lines with "tag":"onboarding" are always persisted (see isRegistrationLogLine).
	log.Printf("[frontend-diagnostic] %s", string(encoded))
}

// noteFrontendPerfStage maps a renderer-reported stage onto the backend
// startup timeline. Unknown stages are ignored so the frontend can add detail
// without changing the backend.
//
// The file companion runs the same bundle and reports the same stages; its
// reports must not satisfy MAIN-window startup readiness (firstPaintMark feeds
// the stuck-startup watchdog, which would otherwise stop while the main window
// is still on the injected splash). The frontend tags every milestone with the
// window kind; untagged reports keep the historical main-window meaning.
func (a *App) noteFrontendPerfStage(stage string, payload map[string]interface{}) {
	if windowKind, _ := payload["window"].(string); windowKind == fileCompanionWindowName {
		return
	}
	switch stage {
	case "html-ready":
		perfMarkHTMLReady()
		// The binding report is the independent backup for the index.html boot
		// ping, which "has been observed not to arrive on some launches". Mark
		// the App ready through this path too: readiness gates the environment
		// check, and without it a lost ping left the main window on the
		// index.html splash forever. markFrontendHTMLReady is CAS-guarded, so
		// the normal ping-first launch is unchanged.
		if a != nil {
			a.markFrontendHTMLReady()
		}
	case "first-paint":
		perfMarkFirstPaint()
	case "interactive":
		perfMarkInteractive()
	default:
		// Not a startup milestone; the generic diagnostic line still records it.
	}
	if perfProbeVerboseEnabled() {
		if metric, ok := payload["metric"].(string); ok && metric != "" {
			log.Printf("[perf] frontend_metric stage=%s metric=%s value=%v",
				stage, metric, payload["value"])
		}
	}
}

func sanitizeFrontendDiagnosticPayload(payload map[string]interface{}) map[string]interface{} {
	safe := make(map[string]interface{}, len(payload))
	for key, value := range payload {
		if isFrontendDiagnosticContentKey(key) {
			continue
		}
		switch typed := value.(type) {
		case string:
			safe[key] = truncateFrontendDiagnosticString(typed, 240)
		default:
			safe[key] = value
		}
	}
	return safe
}

func isFrontendDiagnosticContentKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if normalized == "" {
		return true
	}
	if strings.Contains(normalized, "snippet") || strings.Contains(normalized, "content") || strings.Contains(normalized, "prompt") {
		return true
	}
	if normalized == "raw" || strings.HasPrefix(normalized, "raw") {
		return true
	}
	return normalized == "text" || strings.HasSuffix(normalized, "text")
}

func truncateFrontendDiagnosticString(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "...[truncated]"
}

// writeFrontendBotPipeline mirrors one renderer pipeline step into the
// per-bot log. Only short operational fields are copied — never message
// content — matching what the backend writes for the same chain.
func writeFrontendBotPipeline(payload map[string]interface{}) {
	bot, _ := payload["bot"].(string)
	stage, _ := payload["stage"].(string)
	if bot == "" || stage == "" {
		return
	}
	fields := make([]string, 0, 8)
	for _, key := range []string{"run", "request", "reason", "detail"} {
		if value, _ := payload[key].(string); value != "" {
			fields = append(fields, key, value)
		}
	}
	botlog.Write(bot, "gui.fe_"+stage, nil, fields...)
}
