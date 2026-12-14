package guiapp

import (
	"strings"
	"time"
)

// maclawLLMLimitNote remembers the limit a real model request was refused
// for.
//
// The profile probe can miss it: a model catalog route is not always gated
// the way the completion route is, so the probe may still answer "configured"
// while every real request is being refused. The request path is the one
// that reports what actually happened.
//
// The note is ephemeral like the profile health cache and is never
// persisted: it describes the last request, not the configuration.
type maclawLLMLimitNote struct {
	Code string
	At   time.Time
}

// maclawLLMLimitNoteTTL bounds how long a refusal stays on the status row.
// A limit that was never followed by a success still has to fade out: the
// provider may have been fixed without the app seeing a request.
const maclawLLMLimitNoteTTL = 30 * time.Minute

// noteMaclawLLMLimit records the limit the last model request hit.
func (a *App) noteMaclawLLMLimit(code string) {
	if a == nil {
		return
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return
	}
	a.llmLimitMu.Lock()
	changed := a.llmLimitNote.Code != code
	a.llmLimitNote = maclawLLMLimitNote{Code: code, At: time.Now()}
	a.llmLimitMu.Unlock()
	if changed {
		a.emitEvent("llm-limit-changed", code)
	}
}

// clearMaclawLLMLimit forgets the refusal: the model answered again, so the
// status row must stop naming a limit that is over.
func (a *App) clearMaclawLLMLimit() {
	if a == nil {
		return
	}
	a.llmLimitMu.Lock()
	changed := a.llmLimitNote.Code != ""
	a.llmLimitNote = maclawLLMLimitNote{}
	a.llmLimitMu.Unlock()
	if changed {
		a.emitEvent("llm-limit-changed", "")
	}
}

// maclawLLMLimitReasonCode is the limit the status row shows, or "" when the
// model is not limited.
func (a *App) maclawLLMLimitReasonCode() string {
	if a == nil {
		return ""
	}
	a.llmLimitMu.Lock()
	defer a.llmLimitMu.Unlock()
	if a.llmLimitNote.Code == "" {
		return ""
	}
	if time.Since(a.llmLimitNote.At) > maclawLLMLimitNoteTTL {
		return ""
	}
	return a.llmLimitNote.Code
}
