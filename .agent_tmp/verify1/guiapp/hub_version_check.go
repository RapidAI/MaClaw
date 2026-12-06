package guiapp

import (
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/versioncheck"
)

// hubVersionCheckState deduplicates upgrade prompts. A 12-second toast is
// easy to miss, so instead of firing once per process run the prompt re-arm
// after a day: an operator who keeps ignoring it is reminded, while hub
// connection flapping or heartbeat cadence can never spam it.
var hubVersionCheckState = struct {
	sync.Mutex
	warned map[string]time.Time
}{warned: map[string]time.Time{}}

// hubVersionWarnRearmInterval bounds how often the same (client, hub,
// relation) combination may surface a prompt.
const hubVersionWarnRearmInterval = 24 * time.Hour

// resetHubVersionCheckState is a test hook.
func resetHubVersionCheckState() {
	hubVersionCheckState.Lock()
	hubVersionCheckState.warned = map[string]time.Time{}
	hubVersionCheckState.Unlock()
}

// checkHubVersionMismatch inspects the hub_version field of a hello/heartbeat
// ack payload. Compatibility semantics:
//
//   - client older than hub: allowed. The client only uses capabilities it
//     already knows, so degraded-mode service is implicit; we just log once.
//   - client newer than hub: the hub may not understand everything this build
//     expects, so surface a persistent warning telling the operator to upgrade
//     the Hub/MaClawSrv services.
//
// Acks for unrelated requests never carry hub_version even on new hubs, so a
// missing field in one ack is NOT an old-server signal; the hello-ack
// correlation in checkLegacyHubVersion covers the pre-versioning fleet.
func (a *App) checkHubVersionMismatch(payload json.RawMessage) {
	if len(payload) == 0 {
		return
	}
	var wrapper struct {
		HubVersion *versioncheck.Info `json:"hub_version"`
	}
	if err := json.Unmarshal(payload, &wrapper); err != nil {
		return
	}
	if wrapper.HubVersion == nil || wrapper.HubVersion.Version == "" {
		return
	}
	a.notifyHubVersionAssessment(*wrapper.HubVersion)
}

// notifyHubVersionAssessment compares this GUI's linked release version with
// the hub-reported server version and applies the compatibility semantics:
//
//   - client older than hub: allowed. The client only uses capabilities it
//     already knows, so degraded-mode service is implicit; we just log once.
//   - client newer than hub: the hub may not understand everything this build
//     expects, so surface a persistent warning telling the operator to upgrade
//     the Hub/MaClawSrv services.
func (a *App) notifyHubVersionAssessment(server versioncheck.Info) {
	// Only linked release builds produce a meaningful ordering signal; dev
	// binaries (including the dev+<vcs> fallback) stay quiet.
	linked, ok := linkedReleaseVersion()
	if !ok {
		return
	}
	client := versioncheck.NewInfo(versioncheck.ComponentMaclawGUI, linked, "", "", versioncheck.ProtocolVersion)
	assessment := versioncheck.Assess(client, server)
	key := client.Version + "->" + server.Version + ":" + string(assessment.Relation)
	switch assessment.Relation {
	case versioncheck.RelationServerBehind:
		if !markHubVersionKeyWarned(key) {
			return
		}
		log.Printf("[hub-version] GUI %s is newer than hub %s; prompting operator to upgrade services", client.Version, server.Version)
		a.emitHubVersionToast(map[string]interface{}{
			"message":  "当前客户端版本 (" + client.Version + ") 高于服务端 (" + server.Version + ")，部分新功能可能不可用，请联系管理员升级 Hub/MaClawSrv 服务",
			"type":     "warning",
			"duration": 12000,
		})
	case versioncheck.RelationClientBehind:
		if markHubVersionKeyWarned(key) {
			log.Printf("[hub-version] GUI %s older than hub %s; running in degraded-capability mode", client.Version, server.Version)
		}
	}
}

// markHubVersionKeyWarned records one (client, server, relation) combination.
// It reports true when the combination has not been surfaced within the
// re-arm interval and false while a previous surfacing is still fresh.
func markHubVersionKeyWarned(key string) bool {
	return markHubVersionKeyWarnedAt(key, time.Now())
}

func markHubVersionKeyWarnedAt(key string, now time.Time) bool {
	hubVersionCheckState.Lock()
	defer hubVersionCheckState.Unlock()
	if at, ok := hubVersionCheckState.warned[key]; ok && now.Sub(at) < hubVersionWarnRearmInterval {
		return false
	}
	hubVersionCheckState.warned[key] = now
	return true
}

// checkLegacyHubVersion inspects the machine.hello ack — the one ack a
// pre-versioning hub cannot fake. A hub that understands the version protocol
// always embeds hub_version there; its absence means the server predates
// version reporting entirely, which is definitionally server-behind for any
// release build of this client.
func (a *App) checkLegacyHubVersion(payload json.RawMessage) {
	var wrapper struct {
		HubVersion *versioncheck.Info `json:"hub_version"`
	}
	if err := json.Unmarshal(payload, &wrapper); err != nil {
		return
	}
	if wrapper.HubVersion != nil && wrapper.HubVersion.Version != "" {
		return
	}
	a.notifyLegacyHub()
}

// notifyLegacyHub treats a hub without version reporting as maximally behind:
// it predates the entire version protocol, so any release client is newer.
func (a *App) notifyLegacyHub() {
	linked, ok := linkedReleaseVersion()
	if !ok {
		return
	}
	key := linked + "->" + legacyHubVersion + ":" + string(versioncheck.RelationServerBehind)
	if !markHubVersionKeyWarned(key) {
		return
	}
	log.Printf("[hub-version] hub does not report a version (pre-versioning build); prompting operator to upgrade services")
	a.emitHubVersionToast(map[string]interface{}{
		"message":  "服务端版本过旧（未上报版本号），当前客户端的新功能可能不可用，请联系管理员升级 Hub/MaClawSrv 服务",
		"type":     "warning",
		"duration": 12000,
	})
}

// legacyHubVersion is the synthetic server version used in dedupe keys when
// the hub predates version reporting entirely.
const legacyHubVersion = "legacy"

// hubVersionToastMu serializes the store/flush pair: without it a warning
// stored between the ready check and the one-shot flush in
// markFrontendReactReady would neither emit immediately nor be replayed.
var hubVersionToastMu sync.Mutex

// emitHubVersionToast delivers the upgrade prompt, deferring it when the
// frontend has not finished booting. Wails events emitted before main.tsx
// subscribes are lost (the same reason env-check-done is replayed in
// markFrontendReactReady), and hub version checks typically complete within
// the first seconds of startup — exactly when the loss would happen.
func (a *App) emitHubVersionToast(payload map[string]interface{}) {
	hubVersionToastMu.Lock()
	defer hubVersionToastMu.Unlock()
	if a.frontendReactReady.Load() {
		a.emitEvent("show-toast", payload)
		return
	}
	a.hubVersionToastPending.Store(payload)
}

// flushHubVersionToast replays the deferred prompt once the frontend booted.
// Called from markFrontendReactReady, whose CompareAndSwap makes the flush
// one-shot, so the pending value does not need clearing.
func (a *App) flushHubVersionToast() {
	hubVersionToastMu.Lock()
	defer hubVersionToastMu.Unlock()
	if pending, ok := a.hubVersionToastPending.Load().(map[string]interface{}); ok && pending != nil {
		a.emitEvent("show-toast", pending)
	}
}
