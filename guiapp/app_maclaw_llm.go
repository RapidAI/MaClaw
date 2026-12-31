package guiapp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/brand"
	"github.com/RapidAI/CodeClaw/corelib/config"
	"github.com/RapidAI/CodeClaw/corelib/configfile"
	"github.com/RapidAI/CodeClaw/corelib/cursorcode"
	"github.com/RapidAI/CodeClaw/corelib/devecocode"
	"github.com/RapidAI/CodeClaw/corelib/googleaiultra"
	"github.com/RapidAI/CodeClaw/corelib/kimicode"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/llmreason"
	"github.com/RapidAI/CodeClaw/corelib/lobsterai"
	"github.com/RapidAI/CodeClaw/corelib/minimaxcode"
	"github.com/RapidAI/CodeClaw/corelib/oauth"
	"github.com/RapidAI/CodeClaw/corelib/qoder"
	"github.com/RapidAI/CodeClaw/corelib/trae"
	"github.com/RapidAI/CodeClaw/corelib/windsurf"
	"github.com/RapidAI/CodeClaw/corelib/workbuddy"
)

// MaclawLLMProvider and MaclawLLMConfig are defined in corelib.

const codegenProviderName = "CodeGen"

const legacyHubServiceProviderName = "MaClaw\u6a21\u578b\u670d\u52a1"

const zhipuCodingProviderName = corelib.ZhipuCodingProviderName
const zhipuCodingDefaultModel = corelib.ZhipuCodingDefaultModel
const volcengineAgentPlanProviderName = "\u706b\u5c71\u5f15\u64ce Agent Plan"
const legacyVolcengineTokenPlanProviderName = "\u706b\u5c71\u5f15\u64ceTokenPlan"
const legacyVolcengineTokenPlanAnthropicProviderName = "\u706b\u5c71\u5f15\u64ceTokenPlan (Anthropic)"
const legacyVolcengineTokenPlanAnthropicProviderNameAlt = "\u706b\u5c71\u5f15\u64ceTokenPlan Anthropic"

// Tencent Token Plan (Guangzhou) speaks OpenAI Chat Completions at /plan/v3.
// The documented router model is "auto"; wire stays chat so requests land on
// /plan/v3/chat/completions rather than the optional Responses URL.
const tencentTokenPlanProviderName = "\u817e\u8bafTokenPlan"
const tencentTokenPlanProviderURL = "https://tokenhub.tencentmaas.com/plan/v3"
const tencentTokenPlanDefaultModel = "auto"

// China Telecom TeleAI (星辰大模型) on the public MaaS gateway.
// Distinct from 讯飞星辰. Chat Completions live at {base}/chat/completions.
const xingchenProviderName = "\u661f\u8fb0\u5927\u6a21\u578b"
const xingchenProviderURL = "https://api-maas.teleai.com.cn/v1"
const xingchenDefaultModel = "TeleChat3-438B-A24B"
const xingchenLiteModel = "Xing4.0-29B-A4B"
const xingchenContextLength = 256000

const (
	maclawLLMProfileAssistant = "assistant"
	maclawLLMProfileCoding    = "coding"
	maclawLLMProfileCaption   = "caption"
	// maclawLLMProfileSkydive names the Skydive voice-control row. Nil or an
	// inherit row follows the assistant live at use time; a pinned pair is
	// the primary pick.
	maclawLLMProfileSkydive = "skydive"
	// maclawLLMProfileMBot names the MBot default-prefill row. Nil or an
	// inherit row follows the local assistant live; a pinned pair becomes
	// the default prefill in MBot settings without overriding an explicit
	// choice saved there.
	maclawLLMProfileMBot = "mbot"
	// maclawLLMProfileCloud names the 云端 Agent default-model row. Unlike the
	// three execution profiles above it never materializes a request config —
	// it only feeds the assignment surface and the cloud default resolver.
	maclawLLMProfileCloud = "cloud"
	// The per-kind cloud rows after the 会话/编程 split. Like the single row
	// they only feed the assignment surface and the cloud default resolver.
	maclawLLMProfileCloudChat            = "cloud_chat"
	maclawLLMProfileCloudCodingReview    = "cloud_coding_review"
	maclawLLMProfileCloudCodingImplement = "cloud_coding_implement"
	// Version 2 flipped the local and cloud coding chains to coding-first:
	// 编码 (CodingImplement) follows 会话 Agent / 云端会话 by default and 审查
	// (Coding) follows 编码. Version 1 configs were review-first (审查 was the
	// primary pick and 编码 followed it); effectiveMaclawLLMProfiles migrates
	// them on read, so the same pair keeps serving both roles.
	maclawLLMProfilesVersion = 2
)

// MaclawLLMProfileProviderSummary is the non-sensitive provider directory
// exposed to the model-assignment UI. Connection details and credentials stay
// exclusively in the provider-management flow.
type MaclawLLMProfileProviderSummary struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Model                string   `json:"model,omitempty"`
	Models               []string `json:"models,omitempty"`
	ConnectionTestPassed bool     `json:"connection_test_passed"`
	IsHubService         bool     `json:"is_hub_service,omitempty"`
	SupportsVision       bool     `json:"supports_vision"`
	VisionModels         []string `json:"vision_models,omitempty"`
	VisionTestedModels   []string `json:"vision_tested_models,omitempty"`
	AuthType             string   `json:"auth_type,omitempty"`
}

// MaclawLLMProfileEffectiveSummary describes the base selection that a new
// request will receive before request-level reasoning/vision routing runs.
// It deliberately contains no URL, credentials, or raw probe response.
type MaclawLLMProfileEffectiveSummary struct {
	Profile          string `json:"profile"`
	ProviderID       string `json:"provider_id,omitempty"`
	ProviderName     string `json:"provider_name,omitempty"`
	Model            string `json:"model,omitempty"`
	SupportsVision   bool   `json:"supports_vision"`
	InheritAssistant bool   `json:"inherit_assistant,omitempty"`
	Configured       bool   `json:"configured"`
	Health           string `json:"health"`
	CheckedAt        string `json:"checked_at,omitempty"`
	ReasonCode       string `json:"reason_code,omitempty"`
	RouteHint        string `json:"route_hint,omitempty"`
}

// maclawLLMProfileHealthRecord is an in-memory probe result. Do not add URLs,
// raw errors, credentials, or response bodies here: this record is projected
// into the Wails settings/sidebar read model.
type maclawLLMProfileHealthRecord struct {
	Health     string
	CheckedAt  string
	ReasonCode string
}

// MaclawLLMProfilePanelState is the single read model for the dual-profile
// assignment surface. Revision is an optimistic-concurrency token; callers
// must send it back unchanged when saving a profile assignment.
type MaclawLLMProfilePanelState struct {
	Providers     []MaclawLLMProfileProviderSummary `json:"providers"`
	Profiles      corelib.MaclawLLMProfiles         `json:"profiles"`
	HubRoleModels corelib.MaclawLLMHubRoleModels    `json:"hub_role_models,omitempty"`
	Assistant     MaclawLLMProfileEffectiveSummary  `json:"assistant"`
	Coding        MaclawLLMProfileEffectiveSummary  `json:"coding"`
	Caption       MaclawLLMProfileEffectiveSummary  `json:"caption"`
	// Skydive is the voice-control actor's row: a follow row shows the
	// assistant's live selection (and borrows its health outcome, the same
	// way the coding-follow row does); a pinned row shows its own pair.
	Skydive MaclawLLMProfileEffectiveSummary `json:"skydive"`
	// MBot is the default-prefill summary for MBot settings: a follow row
	// shows the local assistant's live selection; a pinned row shows its
	// own pair.
	MBot MaclawLLMProfileEffectiveSummary `json:"mbot"`
	// Cloud is the resolved 云端 Agent default (follow-assistant shows the
	// assistant's live selection; an unusable row degrades to the official
	// display). Read-only informational line for the 云端 Agent settings card.
	// CloudChat/CloudCoding/CloudCodingImplement are the per-kind rows after
	// the 会话/编程 split: chat follows the assistant, coding implement (编码)
	// follows chat, and coding review (审查) follows implement.
	Cloud                MaclawLLMProfileEffectiveSummary `json:"cloud"`
	CloudChat            MaclawLLMProfileEffectiveSummary `json:"cloud_chat"`
	CloudCoding          MaclawLLMProfileEffectiveSummary `json:"cloud_coding"`
	CloudCodingImplement MaclawLLMProfileEffectiveSummary `json:"cloud_coding_implement"`
	Foreground           MaclawLLMRoleSummary             `json:"foreground"`
	Background           MaclawLLMRoleSummary             `json:"background"`
	ComputerUse          MaclawLLMRoleSummary             `json:"computer_use"`
	Grounder             MaclawLLMRoleSummary             `json:"grounder"`
	// Decision is the model that decides what a message means.
	Decision MaclawLLMRoleSummary `json:"decision"`
	Revision string               `json:"revision"`
	// LimitReasonCode is the limit the last real model request was refused
	// for, as a stable code from corelib/llmreason. It is empty when the
	// model is not limited. The status row reads it so a refused request
	// shows its cause instead of "大模型不可达".
	LimitReasonCode string `json:"limit_reason_code,omitempty"`
}

// MaclawLLMProfileProbeResult is the non-sensitive result of testing a
// profile draft. It intentionally omits endpoint addresses, credentials and
// transport error text so it is safe for settings and sidebar consumers.
type MaclawLLMProfileProbeResult struct {
	Profile             string `json:"profile"`
	ProviderID          string `json:"provider_id,omitempty"`
	Model               string `json:"model,omitempty"`
	Health              string `json:"health"`
	CheckedAt           string `json:"checked_at,omitempty"`
	ReasonCode          string `json:"reason_code,omitempty"`
	SupportsVision      bool   `json:"supports_vision"`
	VisionProbeStatus   string `json:"vision_probe_status,omitempty"`
	VisionPersistFailed bool   `json:"vision_persist_failed,omitempty"`
}

func newMaclawLLMProviderID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err == nil {
		return "llmp_" + hex.EncodeToString(buf)
	}
	return fmt.Sprintf("llmp_%d", time.Now().UnixNano())
}

// legacyMaclawLLMProviderID gives an old name-only provider a stable in-memory
// identity. It lets the new UI reference a legacy provider without writing
// config merely to open settings; the ID is persisted on the next controlled
// save. New providers still receive random IDs.
func legacyMaclawLLMProviderID(name string) string {
	return corelib.MaclawLLMLegacyProviderID(name)
}

func maclawLLMProviderIDForRead(provider corelib.MaclawLLMProvider) string {
	if id := strings.TrimSpace(provider.ID); id != "" {
		return id
	}
	return legacyMaclawLLMProviderID(provider.Name)
}

// ensureMaclawLLMProviderIDs assigns durable identifiers during a write. It
// intentionally does not run on read paths, so merely opening the app never
// mutates a legacy config file.
func ensureMaclawLLMProviderIDs(providers []corelib.MaclawLLMProvider, previous []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	previousIDByName := make(map[string]string, len(previous))
	previousNameSeen := make(map[string]bool, len(previous))
	previousIDByConnection := make(map[string]string, len(previous))
	for _, p := range previous {
		if key := strings.ToLower(strings.TrimSpace(p.Name)); key != "" {
			previousNameSeen[key] = true
			if id := strings.TrimSpace(p.ID); id != "" {
				previousIDByName[key] = id
				previousIDByConnection[maclawLLMProviderConnectionIdentity(p)] = id
			}
		}
	}
	used := make(map[string]struct{}, len(providers))
	for i := range providers {
		providers[i].ID = strings.TrimSpace(providers[i].ID)
		if providers[i].ID == "" {
			nameKey := strings.ToLower(strings.TrimSpace(providers[i].Name))
			// A renamed provider must retain its identity when its connection
			// itself is unchanged. Falling back to name-only matching here would
			// create a new ID, drop the verified state, and leave a profile
			// pointing at a provider that can no longer be resolved.
			providers[i].ID = previousIDByConnection[maclawLLMProviderConnectionIdentity(providers[i])]
			if providers[i].ID == "" {
				providers[i].ID = previousIDByName[nameKey]
			}
			if providers[i].ID == "" && previousNameSeen[nameKey] {
				providers[i].ID = legacyMaclawLLMProviderID(providers[i].Name)
			}
		}
		if providers[i].ID == "" {
			providers[i].ID = newMaclawLLMProviderID()
		}
		for {
			if _, exists := used[providers[i].ID]; !exists {
				break
			}
			providers[i].ID = newMaclawLLMProviderID()
		}
		used[providers[i].ID] = struct{}{}
	}
	return providers
}

// obsoleteProviderNames lists provider names that have been permanently removed.
// They are stripped from the persisted provider list on load.
var obsoleteProviderNames = map[string]bool{
	"免费":   true,
	"智谱龙虾": true,
	"智谱":   true,
}

var hubServiceProviderNameAliases = map[string]bool{
	hubServiceProviderName:       true,
	"MaClaw Official":            true,
	"MaClaw \u5b98\u65b9":        true,
	"MaClaw\u7039\u6a3b\u67df":   true,
	legacyHubServiceProviderName: true,
}

func isHubServiceProviderName(name string) bool {
	return hubServiceProviderNameAliases[strings.TrimSpace(name)]
}

func canonicalHubServiceProviderName(name string) string {
	if isHubServiceProviderName(name) {
		return hubServiceProviderName
	}
	return name
}

func normalizeMaclawLLMProviders(providers []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	normalized := make([]corelib.MaclawLLMProvider, 0, len(providers))
	seenHubService := false
	seenVolcengineAgentPlan := false
	hubIndex := -1
	keepEmptyZhipuDefault := keepEmptyZhipuCodingDefault(providers)
	openCodeDefaults := defaultOpenCodeProvider()
	for _, provider := range providers {
		originalName := strings.TrimSpace(provider.Name)
		provider.Name = canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(provider.Name))
		if provider.Name == hubServiceProviderName {
			provider.IsHubService = true
			if seenHubService {
				if originalName == hubServiceProviderName && hubIndex >= 0 {
					normalized[hubIndex] = provider
				}
				continue
			}
			seenHubService = true
		}
		if provider.Name == volcengineAgentPlanProviderName {
			if seenVolcengineAgentPlan {
				continue
			}
			seenVolcengineAgentPlan = true
		}
		provider = normalizeZhipuCodingProvider(provider)
		if profile, ok := workbuddy.ProfileByName(provider.Name); ok {
			provider = normalizeWorkBuddyProvider(provider, workbuddyProvider(profile))
		}
		if profile, ok := qoder.ProfileByName(provider.Name); ok {
			provider = normalizeQoderProvider(provider, qoderProvider(profile))
		}
		if profile, ok := trae.ProfileByName(provider.Name); ok {
			provider = normalizeTraeProvider(provider, traeProvider(profile))
		}
		if lobsterai.IsProviderName(provider.Name) {
			provider = normalizeLobsterAIProvider(provider, lobsterAIProvider())
		}
		if kimicode.IsProviderName(provider.Name) {
			provider = normalizeKimiCodeProvider(provider, kimiCodeProvider())
		}
		if profile, ok := minimaxcode.ProfileByName(provider.Name); ok {
			provider = normalizeMiniMaxCodeProvider(provider, minimaxCodeProvider(profile))
		}
		if cursorcode.IsProviderName(provider.Name) {
			provider = normalizeCursorProvider(provider, cursorProvider())
		}
		if devecocode.IsProviderName(provider.Name) {
			provider = normalizeDevEcoProvider(provider, devEcoProvider())
		}
		if googleaiultra.IsProviderName(provider.Name) {
			provider = normalizeGeminiUltraProvider(provider, geminiUltraProvider())
		}
		if corelib.MaclawLLMProviderNameEqual(provider.Name, configfile.ExternalAgentProviderOpenCode) {
			provider = normalizeOpenCodeProvider(provider, openCodeDefaults)
		}
		if !keepEmptyZhipuDefault && isEmptyZhipuCodingDefault(provider) {
			continue
		}
		normalized = append(normalized, provider)
		if provider.Name == hubServiceProviderName {
			hubIndex = len(normalized) - 1
		}
	}
	return normalized
}

func maclawLLMProvidersEqual(a, b []corelib.MaclawLLMProvider) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func normalizeLLMTimeoutSec(timeoutSec int) int {
	return corelib.NormalizeAgentTimeoutSec(timeoutSec)
}

func normalizeVisionModelIDs(models []string) []string {
	seen := make(map[string]struct{}, len(models))
	normalized := make([]string, 0, len(models))
	for _, model := range models {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		key := strings.ToLower(model)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		normalized = append(normalized, model)
	}
	return normalized
}

func markMaclawLLMProviderVisionTested(provider *corelib.MaclawLLMProvider, model string, supportsVision bool) {
	if provider == nil {
		return
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	provider.VisionTestedModels = normalizeVisionModelIDs(append(append([]string(nil), provider.VisionTestedModels...), model))
	provider.VisionModels = visionModelsWithResult(provider.VisionModels, model, supportsVision)
	if strings.EqualFold(strings.TrimSpace(provider.Model), model) {
		provider.SupportsVision = supportsVision
	}
}

func providerVisionTestStatus(provider corelib.MaclawLLMProvider, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return "untested"
	}
	if corelib.ProviderSupportsVisionForModel(provider, model) {
		return "supported"
	}
	// An explicit off override is a recorded negative verdict even on the
	// official Hub, where the legacy boolean is advisory.
	if corelib.ModelVisionOverride(provider, model) == "off" {
		return "unsupported"
	}
	if provider.IsHubService {
		return "untested"
	}
	// The same decision the runtime uses: unknown is untested (probe
	// eligible), not unsupported. Only recorded negative evidence is
	// unsupported, so a model whose capability changed can be re-probed.
	if sees, known, _ := corelib.ProviderVisionDecision(provider, model); known {
		if sees {
			return "supported"
		}
		// Explicit negative evidence is a recorded per-model verdict or an
		// admin "off" override. A legacy provider with no records keeps
		// reporting "untested" until a connection test or override recorded
		// a verdict; the vision migration writes an auto row for any default
		// model whose stale negative it dropped, so that model is unknown and
		// probe-eligible here.
		if len(provider.VisionModels) > 0 || len(provider.VisionTestedModels) > 0 ||
			corelib.ModelVisionOverride(provider, model) == "off" || provider.ConnectionTestPassed {
			return "unsupported"
		}
	}
	return "untested"
}

func visionModelsWithResult(models []string, model string, supportsVision bool) []string {
	model = strings.TrimSpace(model)
	filtered := make([]string, 0, len(models)+1)
	for _, visionModel := range models {
		if !strings.EqualFold(strings.TrimSpace(visionModel), model) {
			filtered = append(filtered, visionModel)
		}
	}
	if supportsVision && model != "" {
		filtered = append(filtered, model)
	}
	return normalizeVisionModelIDs(filtered)
}

func normalizeMaclawLLMProvider(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = strings.TrimRight(strings.TrimSpace(provider.URL), "/")
	provider.Key = strings.TrimSpace(provider.Key)
	provider.Model = strings.TrimSpace(provider.Model)
	if isACPLLMProvider(provider) {
		provider = normalizeACPLLMProvider(provider)
	}
	provider.TimeoutSec = normalizeLLMTimeoutSec(provider.TimeoutSec)
	provider.InputPricePerMTokensRMB = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.InputPricePerMTokensRMB, corelib.DefaultLLMInputPricePerMTokensRMB)
	provider.OutputPricePerMTokensRMB = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.OutputPricePerMTokensRMB, corelib.DefaultLLMOutputPricePerMTokensRMB)
	provider.CacheReadPricePerMTokensRMB = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.CacheReadPricePerMTokensRMB, provider.InputPricePerMTokensRMB/10)
	provider.CacheWritePricePerMTokensRMB = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.CacheWritePricePerMTokensRMB, provider.InputPricePerMTokensRMB)
	visionModels := normalizeVisionModelIDs(provider.VisionModels)
	// Lift the legacy single-boolean result into the model-level record on the
	// next controlled provider save. This preserves old configurations while
	// making subsequent profile switches model-accurate.
	if provider.SupportsVision && provider.Model != "" {
		visionModels = visionModelsWithResult(visionModels, provider.Model, true)
	}
	provider.VisionModels = visionModels
	// Keep the legacy field in sync with the provider's default model through
	// the same per-model decision the runtime uses (including an explicit
	// on/off override). Older consumers still read this field directly.
	provider.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, provider.Model)
	tested := append([]string(nil), provider.VisionTestedModels...)
	tested = append(tested, provider.VisionModels...)
	// Capability verdicts come only from probe evidence (VisionModels /
	// VisionTestedModels). Inferring "tested" from ConnectionTestPassed made
	// a stale or never-probed default model impossible to probe again.
	provider.VisionTestedModels = normalizeVisionModelIDs(tested)
	return provider
}

// sameMaclawLLMProviderConnection reports whether a completed connection test
// remains valid. API-key changes invalidate the result. OAuth access tokens
// rotate independently of the endpoint, so a new token is not a new
// connection. Login flows that also rewrite URL/model/protocol still clear
// ConnectionTestPassed explicitly.
func sameMaclawLLMProviderConnectionShape(a, b corelib.MaclawLLMProvider) bool {
	if maclawLLMConnectionProtocol(a) == maclawLLMProtocolACP || maclawLLMConnectionProtocol(b) == maclawLLMProtocolACP {
		return maclawLLMConnectionProtocol(a) == maclawLLMConnectionProtocol(b) &&
			strings.EqualFold(strings.TrimRight(strings.TrimSpace(a.URL), "/"), strings.TrimRight(strings.TrimSpace(b.URL), "/")) &&
			strings.EqualFold(maclawLLMConnectionModel(a), maclawLLMConnectionModel(b)) &&
			sameACPCommandSpec(a, b)
	}
	return strings.EqualFold(strings.TrimRight(strings.TrimSpace(a.URL), "/"), strings.TrimRight(strings.TrimSpace(b.URL), "/")) &&
		strings.EqualFold(maclawLLMConnectionModel(a), maclawLLMConnectionModel(b)) &&
		maclawLLMConnectionProtocol(a) == maclawLLMConnectionProtocol(b) &&
		maclawLLMConnectionWireAPI(a) == maclawLLMConnectionWireAPI(b) &&
		strings.EqualFold(strings.TrimSpace(a.AuthType), strings.TrimSpace(b.AuthType)) &&
		strings.EqualFold(a.UserAgent(), b.UserAgent())
}

func sameMaclawLLMProviderConnection(a, b corelib.MaclawLLMProvider) bool {
	if !sameMaclawLLMProviderConnectionShape(a, b) {
		return false
	}
	if maclawLLMConnectionProtocol(a) == maclawLLMProtocolACP {
		return true
	}
	if normalizeMaclawLLMAuthTypeKind(a.AuthType).IsOAuth() && normalizeMaclawLLMAuthTypeKind(b.AuthType).IsOAuth() {
		return true
	}
	return strings.TrimSpace(a.Key) == strings.TrimSpace(b.Key)
}

func maclawLLMProviderWithReadTimeConnectionDefaults(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	for _, defaults := range defaultMaclawLLMProviders() {
		if !strings.EqualFold(strings.TrimSpace(defaults.Name), strings.TrimSpace(provider.Name)) {
			continue
		}
		if !provider.IsCustom && strings.TrimSpace(defaults.URL) != "" {
			provider.URL = defaults.URL
		}
		if !provider.IsCustom && provider.Name == "xAI-Grok" {
			provider = normalizeXAIProvider(provider, defaults)
		}
		if !provider.IsCustom && provider.Name == configfile.ExternalAgentProviderOpenCode {
			provider = normalizeOpenCodeProvider(provider, defaults)
		}
		break
	}
	if strings.TrimSpace(provider.WireAPI) == "" && provider.IsCodexSubscriptionOAuthProvider() {
		provider.WireAPI = "responses-ws"
	}
	return provider
}

func maclawLLMProviderMatchesTestedConnection(provider corelib.MaclawLLMProvider, tested corelib.MaclawLLMConfig) bool {
	testedID := strings.TrimSpace(tested.ProviderID)
	if testedID != "" &&
		maclawLLMProviderIDForRead(provider) != testedID &&
		corelib.MaclawLLMLegacyProviderID(provider.Name) != testedID {
		return false
	}
	effective := maclawLLMProviderWithReadTimeConnectionDefaults(provider)
	testedProvider := corelib.MaclawLLMProvider{
		URL:       tested.URL,
		Model:     tested.Model,
		Protocol:  tested.Protocol,
		WireAPI:   tested.WireAPI,
		AuthType:  tested.AuthType,
		AgentType: tested.AgentType,
	}
	if strings.TrimSpace(tested.Model) == "" {
		testedProvider.Model = effective.Model
	}
	return sameMaclawLLMProviderConnectionShape(effective, testedProvider)
}

// maclawLLMConnectionModel compares Qoder settings by the wire key, so
// renaming dfmodel to DeepSeek-Flash does not look like a new connection.
func maclawLLMConnectionModel(provider corelib.MaclawLLMProvider) string {
	model := strings.TrimSpace(provider.Model)
	if model == "" || !isQoderLLMProvider(provider) {
		return model
	}
	if key := qoder.WireModelKey(model); key != "" {
		return key
	}
	return model
}

func maclawLLMConnectionProtocol(provider corelib.MaclawLLMProvider) string {
	protocol := strings.ToLower(strings.TrimSpace(provider.Protocol))
	if protocol == "" {
		return "openai"
	}
	return protocol
}

func maclawLLMConnectionWireAPI(provider corelib.MaclawLLMProvider) string {
	wire := strings.ToLower(strings.TrimSpace(provider.WireAPI))
	if wire != "" {
		return wire
	}
	if !provider.IsCustom && strings.EqualFold(strings.TrimSpace(provider.Name), "xAI-Grok") {
		return "responses"
	}
	if provider.IsCodexSubscriptionOAuthProvider() {
		return "responses-ws"
	}
	return ""
}

// maclawLLMProviderEligibleForAssignment reports whether a provider may appear
// in model-assignment pickers. A passed connection test is the normal path.
// The live current provider is also eligible when it has credentials: OAuth
// default refreshes can clear ConnectionTestPassed while the user is still
// using that provider as 助手服务商.
func maclawLLMProviderEligibleForAssignment(provider corelib.MaclawLLMProvider, current, storedKey string) bool {
	if provider.ConnectionTestPassed {
		return true
	}
	current = strings.TrimSpace(current)
	if current == "" || !corelib.MaclawLLMProviderNameEqual(provider.Name, current) {
		return false
	}
	if isACPLLMProvider(provider) {
		return strings.TrimSpace(provider.URL) != "" || strings.TrimSpace(provider.ACPCommand) != ""
	}
	return strings.TrimSpace(provider.Key) != "" ||
		strings.TrimSpace(provider.OAuthAccessToken) != "" ||
		strings.TrimSpace(storedKey) != ""
}

func maclawLLMProviderReferencedByProfiles(profiles corelib.MaclawLLMProfiles, provider corelib.MaclawLLMProvider) bool {
	id := maclawLLMProviderIDForRead(provider)
	hashID := corelib.MaclawLLMLegacyProviderID(provider.Name)
	match := func(providerID string) bool {
		providerID = strings.TrimSpace(providerID)
		if providerID == "" {
			return false
		}
		return providerID == id || providerID == hashID
	}
	if match(profiles.Assistant.ProviderID) {
		return true
	}
	if !profiles.Coding.InheritAssistant && match(profiles.Coding.ProviderID) {
		return true
	}
	if maclawLLMProfileAssigned(profiles.CodingImplement) && match(profiles.CodingImplement.ProviderID) {
		return true
	}
	if maclawLLMProfileAssigned(profiles.Caption) && match(profiles.Caption.ProviderID) {
		return true
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) && match(profiles.Bubao.ProviderID) {
		return true
	}
	for _, row := range cloudProfileRows(&profiles) {
		if row != nil && !row.InheritAssistant &&
			maclawLLMProfileAssigned(*row) && match(row.ProviderID) {
			return true
		}
	}
	for _, role := range []corelib.MaclawLLMRoleAssignment{
		profiles.Foreground, profiles.Background, profiles.ComputerUse, profiles.Grounder,
	} {
		if !role.InheritsHub() && match(role.ProviderID) {
			return true
		}
	}
	return false
}

func sameMaclawLLMProfileProviderID(previousID, nextID string, providers []corelib.MaclawLLMProvider) bool {
	previousID, nextID = strings.TrimSpace(previousID), strings.TrimSpace(nextID)
	if previousID == "" || nextID == "" {
		return false
	}
	if previousID == nextID {
		return true
	}
	previous, previousOK := resolveMaclawLLMProviderByID(providers, previousID)
	next, nextOK := resolveMaclawLLMProviderByID(providers, nextID)
	if !previousOK || !nextOK {
		return false
	}
	return maclawLLMProviderIDForRead(previous) == maclawLLMProviderIDForRead(next)
}

// maclawLLMProviderConnectionIdentity is the stable shape used only to
// preserve an existing durable ID across a display-name edit. It deliberately
// excludes the name and ID themselves, but otherwise mirrors the fields that
// decide whether a completed connection test is still valid.
func maclawLLMProviderConnectionIdentity(provider corelib.MaclawLLMProvider) string {
	key := strings.TrimSpace(provider.Key)
	if normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
		key = ""
	}
	return strings.Join([]string{
		strings.ToLower(strings.TrimRight(strings.TrimSpace(provider.URL), "/")),
		key,
		strings.ToLower(maclawLLMConnectionModel(provider)),
		maclawLLMConnectionProtocol(provider),
		maclawLLMConnectionWireAPI(provider),
		strings.ToLower(strings.TrimSpace(provider.AuthType)),
		strings.ToLower(strings.TrimSpace(provider.UserAgent())),
	}, "\x00")
}

// retainTrustedMaclawLLMProviderTestResults makes ConnectionTestPassed a
// server-owned fact rather than a client-controlled flag. Ordinary saves can
// preserve a prior successful result only for the identical connection; only
// the backend Test & Save workflow or a verified Hub service status can
// establish a new successful result.
//
// The successful test is bound to the durable provider ID, never its display
// name. Custom providers are allowed to share a name, and using that mutable
// display value here would let one tested entry accidentally make every
// same-named entry assignable.
func retainTrustedMaclawLLMProviderTestResults(providers, previous []corelib.MaclawLLMProvider, trustedProviderID string) []corelib.MaclawLLMProvider {
	previousByID := make(map[string]corelib.MaclawLLMProvider, len(previous))
	previousByName := make(map[string]corelib.MaclawLLMProvider, len(previous))
	for _, provider := range previous {
		previousByID[maclawLLMProviderIDForRead(provider)] = provider
		previousByName[strings.ToLower(strings.TrimSpace(provider.Name))] = provider
	}
	for i := range providers {
		if trustedProviderID != "" && maclawLLMProviderIDForRead(providers[i]) == trustedProviderID {
			providers[i].ConnectionTestPassed = true
			continue
		}
		previousProvider, found := previousByID[maclawLLMProviderIDForRead(providers[i])]
		if !found {
			previousProvider, found = previousByName[strings.ToLower(strings.TrimSpace(providers[i].Name))]
		}
		// The read path rewrites a former xAI default before the dialog saves
		// the whole list. That rewrite is not an edited model, so it must not
		// drop a connection test the user already passed.
		left := maclawLLMProviderForXAIDefaultModelRetention(providers[i])
		right := maclawLLMProviderForXAIDefaultModelRetention(previousProvider)
		providers[i].ConnectionTestPassed = found && previousProvider.ConnectionTestPassed && sameMaclawLLMProviderConnection(left, right)
	}
	return providers
}

// normalizeXAIProvider applies Grok Build's managed-OAuth defaults. Existing
// xAI API-key configurations are intentionally converted to an unsigned OAuth
// state so they cannot be mistaken for a valid OAuth session.
func normalizeXAIProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	legacyAuth := !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth()
	legacyDefaultModel := isLegacyXAIDefaultModel(provider.Model)
	provider.URL = defaults.URL
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = defaults.WireAPI
	// Migrate former built-in defaults (grok-build, grok-4.5, grok-4.6), plus
	// API-key-era configurations, to the current OAuth default. Explicit OAuth
	// model selections remain untouched.
	if legacyAuth || legacyDefaultModel || strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	// Upgrade the former managed 256K default while preserving an explicit
	// custom context-window selection.
	if provider.ContextLength <= 0 || provider.ContextLength == 256000 {
		provider.ContextLength = defaults.ContextLength
	}
	if legacyAuth {
		provider.Key = ""
		provider.OAuthAccessToken = ""
		provider.RefreshToken = ""
		provider.TokenExpiresAt = 0
	}
	return provider
}

func isLegacyXAIDefaultModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "grok-build", "grok-4.5", "grok-4.6":
		return true
	default:
		return false
	}
}

const xAIGrokDefaultModel = "grok-4.7"

// maclawLLMProviderForXAIDefaultModelRetention copies provider so a former
// built-in Grok default compares equal to the current default. Explicit model
// ids and custom slots stay as written: changing those still invalidates the
// connection test.
// advanceStoredXAIDefault records the current managed default on a built-in
// xAI row whose stored model is still a former default. Assignment models are
// left alone, so an explicit grok-4.6 selection can remain after this write.
func xaiManagedDefaultMigration(provider corelib.MaclawLLMProvider, model string) bool {
	if provider.IsCustom || strings.TrimSpace(provider.Name) != "xAI-Grok" {
		return false
	}
	if strings.TrimSpace(model) != xAIGrokDefaultModel {
		return false
	}
	return isLegacyXAIDefaultModel(provider.Model)
}

func advanceStoredXAIDefault(providers []corelib.MaclawLLMProvider) {
	for i := range providers {
		if providers[i].IsCustom || strings.TrimSpace(providers[i].Name) != "xAI-Grok" {
			continue
		}
		if !isLegacyXAIDefaultModel(providers[i].Model) {
			continue
		}
		providers[i].Model = xAIGrokDefaultModel
	}
}

func maclawLLMProviderForXAIDefaultModelRetention(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	if provider.IsCustom || strings.TrimSpace(provider.Name) != "xAI-Grok" {
		return provider
	}
	model := strings.TrimSpace(provider.Model)
	if model != "" && !isLegacyXAIDefaultModel(model) {
		return provider
	}
	provider.Model = xAIGrokDefaultModel
	return provider
}

// xAIGrokModelCatalog is the chat catalog shown in model assignment before a
// live /models response is saved. Test & Save still merges the account's list
// ahead of these ids.
func xAIGrokModelCatalog() []string {
	return []string{
		xAIGrokDefaultModel,
		"grok-4.6",
		"grok-4.5",
		"grok-4.3",
		"grok-4.20-0309-reasoning",
		"grok-4.20-0309-non-reasoning",
		"grok-4.20-multi-agent-0309",
		"grok-4.1-fast",
		"grok-build-0.1",
	}
}

func normalizeOpenCodeProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.ImportSource = ""
	provider.IsCustom = false
	if strings.TrimSpace(defaults.URL) != "" {
		provider.URL = defaults.URL
	}
	if strings.TrimSpace(defaults.Protocol) != "" {
		provider.Protocol = defaults.Protocol
	}
	if strings.TrimSpace(defaults.AgentType) != "" {
		provider.AgentType = defaults.AgentType
	}
	if strings.EqualFold(strings.TrimSpace(provider.AuthType), "oauth") {
		provider.AuthType = ""
	}
	if strings.TrimSpace(provider.Model) == "" && strings.TrimSpace(defaults.Model) != "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 && defaults.ContextLength > 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

func normalizeZhipuCodingProvider(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.Model = corelib.MigrateZhipuCodingModel(provider.Name, provider.Model)
	return provider
}

func maclawLLMProviderHasStoredCredentials(provider corelib.MaclawLLMProvider) bool {
	return strings.TrimSpace(provider.Key) != "" || strings.TrimSpace(provider.OAuthAccessToken) != ""
}

func isEmptyZhipuCodingDefault(provider corelib.MaclawLLMProvider) bool {
	return strings.EqualFold(strings.TrimSpace(provider.Name), zhipuCodingProviderName) &&
		!maclawLLMProviderHasStoredCredentials(provider)
}

func keepEmptyZhipuCodingDefault(providers []corelib.MaclawLLMProvider) bool {
	for _, provider := range providers {
		name := strings.TrimSpace(provider.Name)
		if !corelib.IsZhipuCodingProviderName(name) {
			continue
		}
		if !strings.EqualFold(name, zhipuCodingProviderName) || maclawLLMProviderHasStoredCredentials(provider) {
			return false
		}
	}
	return true
}

func markHubServiceProvider(provider corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.Name = canonicalHubServiceProviderName(provider.Name)
	provider.IsHubService = provider.Name == hubServiceProviderName
	return provider
}

func canonicalVolcengineTokenPlanProviderName(name string) string {
	switch strings.TrimSpace(name) {
	case volcengineAgentPlanProviderName, legacyVolcengineTokenPlanProviderName, legacyVolcengineTokenPlanAnthropicProviderName, legacyVolcengineTokenPlanAnthropicProviderNameAlt:
		return volcengineAgentPlanProviderName
	}
	return name
}

func devinProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          "Devin",
		URL:           windsurf.DefaultAPIServer,
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: 128000,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

func defaultOpenCodeProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          configfile.ExternalAgentProviderOpenCode,
		URL:           configfile.OpenCodeZenBaseURL,
		Model:         "glm-5.3-flash-free",
		Protocol:      "openai",
		AgentType:     configfile.ExternalAgentTypeOpenCode,
		ContextLength: 128000,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// normalizeWorkBuddyProvider keeps the two editions on the OAuth chat path.
// An explicit model and context window are preserved.
func normalizeWorkBuddyProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	provider.Models = mergeWorkBuddyProviderModels(provider.Models, defaults.Models)
	return provider
}

// mergeWorkBuddyProviderModels folds the built-in catalog into the saved
// snapshot so an install upgraded from an older build sees newly shipped
// models in the picker without a manual fetch. Saved ids stay first and keep
// their order; ids the saved list already has are not duplicated.
func mergeWorkBuddyProviderModels(saved, defaults []string) []string {
	out := make([]string, 0, len(saved)+len(defaults))
	seen := make(map[string]bool, len(saved)+len(defaults))
	add := func(raw string) {
		id := strings.TrimSpace(raw)
		if id == "" {
			return
		}
		key := strings.ToLower(id)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, id)
	}
	for _, id := range saved {
		add(id)
	}
	for _, id := range defaults {
		add(id)
	}
	return out
}

// normalizeKimiCodeProvider keeps Kimi Code on the device-login chat path.
// An explicit model and context window are preserved.
func normalizeKimiCodeProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = kimicode.CanonicalBaseURL(provider.URL)
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

// normalizeMiniMaxCodeProvider keeps both MiniMax Code editions on the
// Anthropic device-login path. An explicit model and context window stay.
func normalizeMiniMaxCodeProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	if profile, ok := minimaxcode.ProfileByName(provider.Name); ok {
		provider.URL = profile.APIBase
	} else {
		provider.URL = defaults.URL
	}
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	if len(provider.Models) == 0 {
		provider.Models = append([]string(nil), defaults.Models...)
	}
	return provider
}

// cursorProvider is the built-in Cursor account login. The row is OAuth-only.
// api2.cursor.sh is the login host, not an OpenAI chat base.
func cursorProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          cursorcode.Name,
		URL:           cursorcode.APIBase,
		Model:         cursorcode.DefaultModel,
		Models:        cursorcode.Models(),
		Protocol:      cursorcode.Protocol,
		AuthType:      "oauth",
		ContextLength: cursorcode.ContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// normalizeCursorProvider keeps the Cursor row on its account login.
// An explicit model stays; a copied agent identity does not.
func normalizeCursorProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	if len(provider.Models) == 0 {
		provider.Models = append([]string(nil), defaults.Models...)
	}
	return provider
}

func minimaxCodeProvider(profile minimaxcode.Profile) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          profile.Name,
		URL:           profile.APIBase,
		Model:         minimaxcode.DefaultModel,
		Models:        minimaxcode.Models(),
		Protocol:      "anthropic",
		AuthType:      "oauth",
		ContextLength: minimaxcode.ContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

func kimiCodeProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          kimicode.Name,
		URL:           kimicode.DefaultBaseURL,
		Model:         kimicode.DefaultModel,
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: 110000,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

func workbuddyProvider(profile workbuddy.Profile) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          profile.Name,
		URL:           profile.ChatURL,
		Model:         profile.DefaultModel,
		Models:        workbuddyDefaultModels(profile),
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: profile.DefaultContext(),
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// workbuddyDefaultModels seeds the picker with the built-in catalog. A live
// /v3/config read replaces it once the account is connected.
func workbuddyDefaultModels(profile workbuddy.Profile) []string {
	specs := workbuddy.Allowlist(profile.ID)
	ids := make([]string, 0, len(specs))
	for _, spec := range specs {
		if id := strings.TrimSpace(spec.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// qoderProvider is the built-in OpenAI-compatible chat config for each
// Qoder edition. The chat API carries account tokens, so it is OAuth-only.
func qoderProvider(profile qoder.Profile) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          profile.Name,
		URL:           profile.ChatURL,
		Model:         qoder.DefaultModelLabel,
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: qoder.DefaultContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// normalizeQoderProvider keeps both editions on the OAuth chat path. An
// explicit model and context window are preserved; the client identity is
// Qoder's own chat API, so a stale agent override is always dropped.
func normalizeQoderProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.AuthType = defaults.AuthType
	provider.Protocol = defaults.Protocol
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

// traeProvider is the built-in chat config for each Trae realm. The chat API
// carries the account JWT, so it is OAuth-only.
func traeProvider(profile trae.Profile) corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          profile.Name,
		URL:           profile.ChatHost,
		Model:         profile.DefaultModel,
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: trae.DefaultContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// lobsterAIProvider is the built-in LobsterAI chat config. The chat API talks
// the account Bearer token, so it is OAuth-only.
func lobsterAIProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          lobsterai.Name,
		URL:           lobsterai.APIBase,
		Model:         lobsterai.DefaultModel,
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: lobsterai.DefaultContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// devEcoProvider is the built-in DevEco Code chat config. The chat API talks
// the Huawei account bearer, so it is OAuth-only.
func devEcoProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          devecocode.Name,
		URL:           devecocode.APIBase,
		Model:         devecocode.DefaultModel,
		Models:        devecocode.DefaultModels(),
		Protocol:      "openai",
		AuthType:      "oauth",
		ContextLength: devecocode.ContextLength,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// normalizeDevEcoProvider keeps the DevEco Code provider on its OAuth chat
// path and drops any wire/agent override picked up from another preset.
func normalizeDevEcoProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.Protocol = defaults.Protocol
	provider.AuthType = defaults.AuthType
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if len(provider.Models) == 0 {
		provider.Models = defaults.Models
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

// normalizeTraeProvider keeps both realms on the OAuth SOLO chat path. An
// explicit model and context window are preserved; the client identity is
// Trae's own agent API, so a stale agent override or wire variant is dropped.
func normalizeTraeProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.Protocol = defaults.Protocol
	provider.AuthType = defaults.AuthType
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

// normalizeLobsterAIProvider keeps the LobsterAI provider on its OAuth chat
// path and drops any wire/agent override picked up from another preset.
func normalizeLobsterAIProvider(provider, defaults corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	provider.URL = defaults.URL
	provider.Protocol = defaults.Protocol
	provider.AuthType = defaults.AuthType
	provider.WireAPI = ""
	provider.AgentType = ""
	if strings.TrimSpace(provider.Model) == "" {
		provider.Model = defaults.Model
	}
	if provider.ContextLength <= 0 {
		provider.ContextLength = defaults.ContextLength
	}
	return provider
}

// defaultCodeGenSSOProvider returns the TigerClaw enterprise CodeGen provider.
// It is listed as a managed-auth (sso) provider so the settings dialog offers
// the enterprise SSO login instead of an API Key field.
func defaultCodeGenSSOProvider() corelib.MaclawLLMProvider {
	return corelib.MaclawLLMProvider{
		Name:          codegenProviderName,
		URL:           oauth.CodeGenBaseURL,
		Model:         corelib.CodeGenDefaultModelID,
		Protocol:      "openai",
		AgentType:     corelib.CodeGenClientName,
		AuthType:      "sso",
		ContextLength: 128000,
		TimeoutSec:    corelib.DefaultLLMTimeoutSec,
	}
}

// defaultMaclawLLMProviders returns the built-in provider list.
func defaultMaclawLLMProviders() []corelib.MaclawLLMProvider {
	providers := []corelib.MaclawLLMProvider{
		{Name: "OpenAI", URL: "https://chatgpt.com/backend-api/codex", Model: oauth.CodexSubscriptionDefaultModel, AuthType: "oauth", ContextLength: 110000, TimeoutSec: corelib.DefaultLLMTimeoutSec, WireAPI: "responses-ws"},
		{Name: "Anthropic", URL: "https://api.anthropic.com", Model: "claude-sonnet-4-5-20250514", AuthType: "oauth", Protocol: "anthropic", ContextLength: 200000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: "GitHub Copilot", URL: "https://api.githubcopilot.com", Model: "claude-sonnet-4", AuthType: "oauth", ContextLength: 200000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		cursorProvider(),
		{Name: "DeepSeek", URL: "https://api.deepseek.com/v1", Model: "deepseek-v4-flash", ContextLength: 400000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		// Mistral AI's La Plateforme API key. Hosted chat models: large/medium/
		// small plus the codestral coding checkpoint. Reasoning spells as
		// reasoning_effort there; the DeepSeek thinking object fails 422
		// (corelib.IsMistralAIAPIEndpoint) and hosted flash checkpoints keep
		// Mistral's json_schema, so the request pipeline needs no per-model
		// workarounds for this provider.
		{Name: "Mistral AI", URL: "https://api.mistral.ai/v1", Model: "mistral-large-latest", Models: []string{"mistral-large-latest", "mistral-medium-latest", "mistral-small-latest", "codestral-latest"}, Protocol: "openai", ContextLength: 262144, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: "Qwen", URL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen3.8-flash", Protocol: "openai", ContextLength: 400000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		// xAI's Grok Build OAuth provider defaults to Grok 4.7 with a 400K context window.
		// The public xAI endpoint is OpenAI-compatible, so it uses the standard
		// OpenAI request and model-discovery path. Models is the assignment
		// catalog until Test & Save merges the account's live /models list.
		{Name: "xAI-Grok", URL: "https://api.x.ai/v1", Model: xAIGrokDefaultModel, Models: xAIGrokModelCatalog(), Protocol: "openai", AuthType: "oauth", ContextLength: 400000, TimeoutSec: corelib.DefaultLLMTimeoutSec, WireAPI: "responses"},
		defaultOpenCodeProvider(),
		devinProvider(),
		{Name: zhipuCodingProviderName, URL: "https://open.bigmodel.cn/api/anthropic", Model: zhipuCodingDefaultModel, Protocol: "anthropic", AgentType: "claude code 2.0", ContextLength: 400000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: "MiniMax", URL: "https://api.minimaxi.com/v1", Model: "MiniMax-M2.7", ContextLength: 110000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		minimaxCodeProvider(minimaxcode.CN()),
		minimaxCodeProvider(minimaxcode.Global()),
		{Name: "Kimi", URL: "https://api.kimi.com/coding/v1", Model: "kimi-for-coding", ContextLength: 110000, TimeoutSec: corelib.DefaultLLMTimeoutSec, AgentType: "claude code 2.0"},
		kimiCodeProvider(),
		{Name: volcengineAgentPlanProviderName, URL: "https://ark.cn-beijing.volces.com/api/plan/v3", Model: "glm-5.2", Protocol: "openai", ContextLength: 110000, TimeoutSec: corelib.DefaultLLMTimeoutSec, WireAPI: "responses"},
		{Name: tencentTokenPlanProviderName, URL: tencentTokenPlanProviderURL, Model: tencentTokenPlanDefaultModel, Protocol: "openai", ContextLength: 128000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: "讯飞星辰", URL: "https://maas-coding-api.cn-huabei-1.xf-yun.com/v2", Model: "astron-code-latest", ContextLength: 110000, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: xingchenProviderName, URL: xingchenProviderURL, Model: xingchenDefaultModel, Models: []string{xingchenDefaultModel, xingchenLiteModel}, Protocol: "openai", ContextLength: xingchenContextLength, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		workbuddyProvider(workbuddy.ChinaProfile()),
		workbuddyProvider(workbuddy.GlobalProfile()),
		qoderProvider(qoder.CNProfile()),
		qoderProvider(qoder.GlobalProfile()),
		traeProvider(trae.CNProfile()),
		traeProvider(trae.GlobalProfile()),
		lobsterAIProvider(),
		devEcoProvider(),
		geminiUltraProvider(),
		{Name: "Custom1", URL: "", Model: "", IsCustom: true, TimeoutSec: corelib.DefaultLLMTimeoutSec},
		{Name: "Custom2", URL: "", Model: "", IsCustom: true, TimeoutSec: corelib.DefaultLLMTimeoutSec},
	}
	// Offer CodeGen in TigerClaw settings without making an unauthenticated
	// provider the default assistant before the user has signed in.
	if !shouldSkipCodeGenSSO(brand.Current().ID) {
		insertAt := len(providers) - 2 // before the custom slots
		providers = append(providers, corelib.MaclawLLMProvider{})
		copy(providers[insertAt+1:], providers[insertAt:])
		providers[insertAt] = defaultCodeGenSSOProvider()
	}
	return providers
}

// GetMaclawLLMProviders returns the provider list and current selection.
// localMaclawLLMProviders is the saved provider list without a Hub status
// refresh. The cloud token loops call it every two minutes only to see
// whether a Kimi or MiniMax login exists.
func (a *App) localMaclawLLMProviders() []corelib.MaclawLLMProvider {
	if a == nil {
		return nil
	}
	cfg, err := a.peekOrLoadConfig()
	if err != nil || len(cfg.MaclawLLMProviders) == 0 {
		return nil
	}
	providers := normalizeMaclawLLMProviders(append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...))
	if len(providers) == 0 {
		return nil
	}
	return providers
}

func (a *App) GetMaclawLLMProviders() struct {
	Providers []corelib.MaclawLLMProvider `json:"providers"`
	Current   string                      `json:"current"`
} {
	cfg, err := a.LoadConfig()
	if err != nil {
		defaults := defaultMaclawLLMProviders()
		return struct {
			Providers []corelib.MaclawLLMProvider `json:"providers"`
			Current   string                      `json:"current"`
		}{Providers: defaults, Current: defaults[0].Name}
	}
	return a.maclawLLMProvidersFromConfig(&cfg)
}

// maclawLLMProvidersFromConfig folds a Hub status refresh into cfg, then
// normalizes that same snapshot. Callers must keep using cfg afterwards:
// profiles and role models stay with the provider rows. A failed refresh
// leaves cfg unchanged instead of substituting the default catalog.
func (a *App) maclawLLMProvidersFromConfig(cfg *corelib.AppConfig) struct {
	Providers []corelib.MaclawLLMProvider `json:"providers"`
	Current   string                      `json:"current"`
} {
	if cfg == nil {
		defaults := defaultMaclawLLMProviders()
		return struct {
			Providers []corelib.MaclawLLMProvider `json:"providers"`
			Current   string                      `json:"current"`
		}{Providers: defaults, Current: defaults[0].Name}
	}
	a.syncHubLLMServiceStatusIntoConfig(cfg)
	rawProviders := append([]corelib.MaclawLLMProvider(nil), cfg.MaclawLLMProviders...)
	missingTimeout := make(map[string]bool, len(rawProviders))
	for _, provider := range rawProviders {
		if provider.TimeoutSec <= 0 {
			missingTimeout[canonicalHubServiceProviderName(strings.TrimSpace(provider.Name))] = true
		}
	}
	providers := normalizeMaclawLLMProviders(rawProviders)
	if len(providers) == 0 {
		providers = defaultMaclawLLMProviders()
		// Migrate legacy single-config if present
		if strings.TrimSpace(cfg.MaclawLLMUrl) != "" {
			providers[0].URL = cfg.MaclawLLMUrl
			providers[0].Key = cfg.MaclawLLMKey
			providers[0].Model = cfg.MaclawLLMModel
			if cfg.MaclawLLMContextLength > 0 {
				providers[0].ContextLength = cfg.MaclawLLMContextLength
			}
			if cfg.MaclawLLMTimeoutSec > 0 {
				providers[0].TimeoutSec = cfg.MaclawLLMTimeoutSec
			}
		}
	}
	// Backfill context_length for known providers that predate this field.
	// Also sync URL for non-custom preset providers (e.g. port change).
	defaults := defaultMaclawLLMProviders()
	defaultCtx := make(map[string]int, len(defaults))
	defaultTimeout := make(map[string]int, len(defaults))
	defaultURL := make(map[string]string, len(defaults))
	defaultProvider := make(map[string]corelib.MaclawLLMProvider, len(defaults))
	for _, d := range defaults {
		defaultProvider[d.Name] = d
		if d.ContextLength > 0 {
			defaultCtx[d.Name] = d.ContextLength
		}
		if d.TimeoutSec > 0 {
			defaultTimeout[d.Name] = d.TimeoutSec
		}
		if !d.IsCustom {
			defaultURL[d.Name] = d.URL
		}
	}
	// Remove obsolete providers that have been permanently retired.
	{
		n := 0
		for _, p := range providers {
			if !obsoleteProviderNames[p.Name] {
				providers[n] = p
				n++
			}
		}
		providers = providers[:n]
	}
	current := canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(cfg.MaclawLLMCurrentProvider))
	for i := range providers {
		providers[i].Name = canonicalVolcengineTokenPlanProviderName(providers[i].Name)
		if providers[i].ContextLength == 0 {
			if cl, ok := defaultCtx[providers[i].Name]; ok {
				providers[i].ContextLength = cl
			}
		}
		if providers[i].TimeoutSec <= 0 || (missingTimeout[canonicalHubServiceProviderName(providers[i].Name)] && canonicalHubServiceProviderName(providers[i].Name) == current && cfg.MaclawLLMTimeoutSec > 0) {
			if canonicalHubServiceProviderName(providers[i].Name) == current && cfg.MaclawLLMTimeoutSec > 0 {
				providers[i].TimeoutSec = cfg.MaclawLLMTimeoutSec
			} else if ts, ok := defaultTimeout[providers[i].Name]; ok {
				providers[i].TimeoutSec = ts
			} else {
				providers[i].TimeoutSec = corelib.DefaultLLMTimeoutSec
			}
		}
		providers[i] = markHubServiceProvider(normalizeMaclawLLMProvider(providers[i]))
		if providers[i].Name == codegenProviderName && providers[i].AuthType == "sso" {
			providers[i] = corelib.NormalizeCodeGenSSOProvider(providers[i])
			continue
		}
		// Preset catalogs stay selectable even when the row was saved from a
		// custom slot (quick-fill) with only the default model id. URL and
		// auth migration stay limited to the built-in row below.
		if d, ok := defaultProvider[providers[i].Name]; ok && len(d.Models) > 0 {
			merged := appendMissingModelIDs(providers[i].Models, d.Models)
			if len(merged) != len(providers[i].Models) {
				providers[i].Models = merged
			}
		}
		// Keep preset provider URLs in sync (handles port changes etc.)
		if !providers[i].IsCustom {
			if u, ok := defaultURL[providers[i].Name]; ok {
				providers[i].URL = u
			}
			if providers[i].Name == "Devin" {
				providers[i].AuthType = "oauth"
				providers[i].Protocol = "openai"
				key := strings.TrimSpace(providers[i].Key)
				if key == "" {
					key = strings.TrimSpace(providers[i].OAuthAccessToken)
				}
				// A session token is rejected by server.codeium.com. Keep the
				// host that can actually use the saved credential.
				providers[i].URL = windsurf.CanonicalAPIServer(key, providers[i].URL)
			}
			if providers[i].Name == "xAI-Grok" {
				if d, ok := defaultProvider[providers[i].Name]; ok {
					providers[i] = normalizeXAIProvider(providers[i], d)
				}
			}
			if providers[i].Name == volcengineAgentPlanProviderName {
				if d, ok := defaultProvider[providers[i].Name]; ok {
					providers[i].Model = d.Model
					providers[i].Protocol = d.Protocol
					providers[i].AgentType = d.AgentType
					providers[i].WireAPI = d.WireAPI
				}
			}
		}
	}

	// Ensure all default providers are present (e.g. OpenAI or Custom1 added
	// after the user already saved their config). Insert missing ones at the
	// correct position so the tab order matches defaultMaclawLLMProviders().
	existingNames := make(map[string]bool, len(providers))
	for _, p := range providers {
		existingNames[p.Name] = true
		if corelib.IsZhipuCodingProviderName(p.Name) {
			existingNames[zhipuCodingProviderName] = true
		}
		if corelib.MaclawLLMProviderNameEqual(p.Name, configfile.ExternalAgentProviderOpenCode) {
			existingNames[configfile.ExternalAgentProviderOpenCode] = true
		}
	}
	// Build a lookup: provider name → default order index.
	defaultOrder := make(map[string]int, len(defaults))
	for i, d := range defaults {
		defaultOrder[d.Name] = i
	}
	for dIdx, d := range defaults {
		if existingNames[d.Name] {
			continue
		}
		// Find insertion point: right before the first provider whose
		// default-order index is greater than dIdx.
		insertAt := len(providers)
		for i, p := range providers {
			if pIdx, ok := defaultOrder[p.Name]; ok && pIdx > dIdx {
				insertAt = i
				break
			}
		}
		// Safe mid-slice insert (avoid shared-backing-array mutation).
		updated := make([]corelib.MaclawLLMProvider, 0, len(providers)+1)
		updated = append(updated, providers[:insertAt]...)
		updated = append(updated, d)
		updated = append(updated, providers[insertAt:]...)
		providers = updated
	}
	// Migrate renamed Hub service provider: "MaClaw模型服务" → "MaClaw官方"
	current = canonicalHubServiceProviderName(current)
	// Migrate: if current provider no longer exists in the list (e.g. "免费"
	// was removed), fall back to the first available provider.
	if current != "" {
		found := false
		for _, p := range providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, current) {
				current = p.Name
				found = true
				break
			}
		}
		if !found {
			current = ""
		}
	}
	if current == "" {
		current = providers[0].Name
	}
	// OAuth/SSO credentials live in the independent credential store. Hydrate
	// Key only for managed-auth providers so the UI can show "OAuth authenticated"
	// and model-list fetch can pass a token without a visible API Key field.
	for i := range providers {
		kind := normalizeMaclawLLMAuthTypeKind(providers[i].AuthType)
		if !kind.IsOAuth() && providers[i].AuthType != "sso" {
			continue
		}
		if storeKey := a.resolveProviderKeyFromStore(providers[i]); storeKey != "" {
			providers[i].Key = storeKey
		}
	}
	return struct {
		Providers []corelib.MaclawLLMProvider `json:"providers"`
		Current   string                      `json:"current"`
	}{Providers: providers, Current: current}
}

// GetMaclawLLMPanelState returns the settings needed by the desktop LLM panel
// in a single config read to avoid timeout/race issues from multiple parallel
// Wails calls contending on configMu.
func (a *App) GetMaclawLLMPanelState() struct {
	Providers           []corelib.MaclawLLMProvider `json:"providers"`
	Current             string                      `json:"current"`
	MaxIterations       int                         `json:"max_iterations"`
	TrajectoryLogging   bool                        `json:"trajectory_logging"`
	TrialReflectEnabled bool                        `json:"trial_reflect_enabled"`
} {
	cfg, err := a.LoadConfig()
	if err != nil {
		defaults := defaultMaclawLLMProviders()
		return struct {
			Providers           []corelib.MaclawLLMProvider `json:"providers"`
			Current             string                      `json:"current"`
			MaxIterations       int                         `json:"max_iterations"`
			TrajectoryLogging   bool                        `json:"trajectory_logging"`
			TrialReflectEnabled bool                        `json:"trial_reflect_enabled"`
		}{
			Providers:           defaults,
			Current:             defaults[0].Name,
			MaxIterations:       config.MaxAgentIterationsCap,
			TrajectoryLogging:   false,
			TrialReflectEnabled: false,
		}
	}
	providerState := a.maclawLLMProvidersFromConfig(&cfg)
	// Use the single source of truth for configured → effective conversion.
	maxIter := config.EffectiveMaxIterations(cfg.MaclawAgentMaxIterations)
	return struct {
		Providers           []corelib.MaclawLLMProvider `json:"providers"`
		Current             string                      `json:"current"`
		MaxIterations       int                         `json:"max_iterations"`
		TrajectoryLogging   bool                        `json:"trajectory_logging"`
		TrialReflectEnabled bool                        `json:"trial_reflect_enabled"`
	}{
		Providers:           providerState.Providers,
		Current:             providerState.Current,
		MaxIterations:       maxIter,
		TrajectoryLogging:   cfg.LLMTrajectoryLogging,
		TrialReflectEnabled: cfg.TrialReflectEnabled,
	}
}

// SaveMaclawLLMProviders persists the provider list and current selection.
func (a *App) SaveMaclawLLMProviders(providers []corelib.MaclawLLMProvider, current string) error {
	return a.saveMaclawLLMProviders(providers, current, "", "")
}

// saveMaclawLLMProviders is the shared provider writer. A non-empty expected
// revision makes a Test & Save operation optimistic: a test result must never
// be applied to a provider list that changed while the request was in flight.
// trustedProviderID is intentionally private and is set only after a real
// Test & Save inference request or a verified Hub service-status response.
func (a *App) saveMaclawLLMProviders(providers []corelib.MaclawLLMProvider, current, expectedProviderRevision, trustedProviderID string) error {
	current = canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(current))
	start := time.Now()
	log.Printf("[LLM] SaveMaclawLLMProviders:start current=%s providers=%d", current, len(providers))
	cfg, err := a.LoadConfig()
	if err != nil {
		log.Printf("[LLM] SaveMaclawLLMProviders:load_config_failed after=%s err=%v", time.Since(start), err)
		return fmt.Errorf("load config: %w", err)
	}
	providers = normalizeMaclawLLMProviders(providers)
	// Provider management owns connection/catalog data, while profile
	// assignments are edited from a separate surface (including the bottom
	// quick picker). This method prepares its provider payload outside the
	// config transaction for OAuth/Hub work, so it must reject a concurrent
	// assignment or catalog change rather than writing this stale snapshot back
	// over a newer profile selection.
	expectedProfileRevision := maclawLLMProfileRevision(cfg)
	log.Printf("[LLM] SaveMaclawLLMProviders:load_config=%s", time.Since(start))
	cfg.MaclawLLMUrl = ""
	cfg.MaclawLLMKey = ""
	cfg.MaclawLLMModel = ""
	cfg.MaclawLLMProtocol = ""
	cfg.MaclawLLMContextLength = 0
	cfg.MaclawLLMTimeoutSec = 0
	for i := range providers {
		providers[i] = markHubServiceProvider(normalizeMaclawLLMProvider(providers[i]))
		providers[i] = corelib.NormalizeCodeGenSSOProvider(providers[i])
	}
	// OAuth/SSO tokens are managed internally (credential store + config). If the
	// frontend saves with an empty Key (UI never shows a key field for OAuth),
	// preserve the existing secrets so a model/settings save cannot wipe login.
	providers = preserveManagedAuthSecrets(providers, cfg.MaclawLLMProviders)
	// Agent Share entries are managed by Hub sync / WS events and unbind calls,
	// never removed via provider-settings saves; preserve any entries missing
	// from a stale frontend snapshot so saving another provider cannot wipe them.
	providers = preserveAgentShareProviders(providers, cfg.MaclawLLMProviders)
	hubStatusVerified := false
	if current == hubServiceProviderName {
		hasHubProvider := false
		var hubStatus HubLLMServiceStatus
		haveHubStatus := false
		for _, p := range providers {
			if p.Name == hubServiceProviderName {
				hasHubProvider = true
				break
			}
		}
		if !hasHubProvider && strings.TrimSpace(cfg.RemoteHubURL) != "" && strings.TrimSpace(cfg.RemoteViewerToken) != "" {
			syncCfg := cfg
			syncCfg.MaclawLLMProviders = providers
			syncCfg.MaclawLLMCurrentProvider = current
			if status, err := a.fetchHubLLMServiceStatusWithTimeout(syncCfg, hubServiceStatusTimeout); err == nil {
				hubStatus = status
				haveHubStatus = true
				// Update local status cache so sidebar sees fresh state.
				_ = storeHubServiceStatusCache(syncCfg.RemoteHubURL, syncCfg.RemoteViewerToken, status)
				a.applyHubLLMServiceStatusToConfig(&syncCfg, status)
				providers = syncCfg.MaclawLLMProviders
				hubStatusVerified = true
			} else {
				log.Printf("[LLM] SaveMaclawLLMProviders:hub_provider_sync_failed err=%v", err)
			}
		}
		if !hasHubProvider {
			for _, p := range providers {
				if p.Name == hubServiceProviderName {
					hasHubProvider = true
					break
				}
			}
		}
		if !hasHubProvider {
			if haveHubStatus {
				return fmt.Errorf("%s", hubLLMServiceMissingProviderMessage(hubStatus))
			}
			return fmt.Errorf("Hub 服务暂不可用：请刷新 Hub 服务状态后重试")
		}
	}
	providers = ensureMaclawLLMProviderIDs(providers, cfg.MaclawLLMProviders)
	if trustedProviderID == "" && current == hubServiceProviderName && hubStatusVerified {
		for _, provider := range providers {
			if provider.IsHubService && provider.ConnectionTestPassed {
				trustedProviderID = maclawLLMProviderIDForRead(provider)
				break
			}
		}
	}
	// A public provider save is not proof that an endpoint answered a request.
	// Retain a passed result only when the persisted connection identity is
	// unchanged; do not trust a client-supplied boolean. The one private escape
	// hatch is used immediately after TestAndSaveMaclawLLMProvider has made the
	// successful request itself. IDs are assigned first so legacy name-only
	// entries can retain a valid result on their first controlled save.
	providers = retainTrustedMaclawLLMProviderTestResults(providers, cfg.MaclawLLMProviders, trustedProviderID)
	// Provider management owns connection details, credentials and model
	// discovery. Once dual profiles exist it must not also become an implicit
	// model-assignment writer: saving an OAuth token or editing an unrelated
	// provider may never switch the assistant or overwrite coding's selection.
	// It also cannot delete either effective profile's provider. The dedicated
	// profile API is the only place that may replace an effective selection.
	profiles := cfg.MaclawLLMProfiles
	assistantSelectionChanged := profiles == nil
	if profiles == nil {
		var selected *corelib.MaclawLLMProvider
		for i := range providers {
			if corelib.MaclawLLMProviderNameEqual(providers[i].Name, current) {
				selected = &providers[i]
				break
			}
		}
		if selected == nil {
			return fmt.Errorf("current provider %q not found", current)
		}
		profiles = &corelib.MaclawLLMProfiles{
			Version: maclawLLMProfilesVersion,
			Assistant: corelib.MaclawLLMProfile{
				ProviderID: selected.ID,
				Model:      strings.TrimSpace(selected.Model),
			},
			Coding: corelib.MaclawLLMProfile{InheritAssistant: true},
		}
	} else {
		profilesCopy := *profiles
		profiles = &profilesCopy
		if profiles.Version <= 0 {
			profiles.Version = maclawLLMProfilesVersion
		}
		remapLegacyProfileProviderIDs(profiles, cfg.MaclawLLMProviders, providers)
		if _, exists := resolveMaclawLLMProviderByID(providers, profiles.Assistant.ProviderID); !exists {
			if fallback, ok := fallbackProviderForRemovedACP(cfg.MaclawLLMProviders, providers, profiles.Assistant.ProviderID); ok {
				profiles.Assistant = corelib.MaclawLLMProfile{
					ProviderID: fallback.ID,
					Model:      strings.TrimSpace(fallback.Model),
				}
				hasCurrent := false
				for _, p := range providers {
					if corelib.MaclawLLMProviderNameEqual(p.Name, current) {
						hasCurrent = true
						break
					}
				}
				if current == "" || !hasCurrent {
					current = fallback.Name
				}
			}
		}
		if err := validateMaclawLLMProfiles(*profiles, providers); err != nil {
			if _, exists := resolveMaclawLLMProviderByID(providers, profiles.Assistant.ProviderID); !exists {
				return fmt.Errorf("cannot remove provider used by the assistant profile; select another assistant provider in model assignments first")
			}
			if !profiles.Coding.InheritAssistant {
				if _, exists := resolveMaclawLLMProviderByID(providers, profiles.Coding.ProviderID); !exists {
					return fmt.Errorf("cannot remove provider used by the independent review profile; select another review provider or enable follow coding first")
				}
			}
			if maclawLLMProfileAssigned(profiles.CodingImplement) {
				if _, exists := resolveMaclawLLMProviderByID(providers, profiles.CodingImplement.ProviderID); !exists {
					return fmt.Errorf("cannot remove provider used by the coding model; select another coding model first")
				}
			}
			if maclawLLMProfileAssigned(profiles.Caption) {
				if _, exists := resolveMaclawLLMProviderByID(providers, profiles.Caption.ProviderID); !exists {
					return fmt.Errorf("cannot remove provider used by the caption profile; select another caption model or clear it in model assignments first")
				}
			}
			if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
				if _, exists := resolveMaclawLLMProviderByID(providers, profiles.Bubao.ProviderID); !exists {
					return fmt.Errorf("cannot remove provider used by the bubao profile; select another bubao model or clear it in model assignments first")
				}
			}
			return err
		}
	}
	// Qoder assignments follow the catalog display name. Rewrite before the
	// catalog merge so a saved short key is not copied back in beside it.
	rewriteQoderAssignedModels(providers, profiles)
	for i := range providers {
		mergeProviderModelCatalog(&providers[i])
	}
	if profiles != nil {
		mergeProfileModelsIntoProviderCatalogs(providers, *profiles)
	}
	cfg.MaclawLLMProviders = providers
	cfg.MaclawLLMProfiles = profiles
	remapLegacyZhipuCodingProfileModels(profiles, providers)
	// Provider management owns the tested/default model ID. Projecting the
	// assistant assignment back onto provider.Model would undo a just-tested
	// custom name (for example glm-5.3-flash → glm-5.3) and hide it from the
	// assignment picker.
	if err := projectAssistantProfileCompatibility(&cfg, *profiles, false); err != nil {
		return err
	}
	persistStart := time.Now()
	profilesChangedElsewhere := false
	providersChangedElsewhere := false
	changed, err := a.PatchConfigIfChanged(func(currentCfg *corelib.AppConfig) bool {
		if maclawLLMProfileRevision(*currentCfg) != expectedProfileRevision {
			profilesChangedElsewhere = true
			return false
		}
		if expectedProviderRevision != "" && maclawLLMProviderRevision(*currentCfg) != expectedProviderRevision {
			providersChangedElsewhere = true
			return false
		}
		currentCfg.MaclawLLMUrl = cfg.MaclawLLMUrl
		currentCfg.MaclawLLMKey = cfg.MaclawLLMKey
		currentCfg.MaclawLLMModel = cfg.MaclawLLMModel
		currentCfg.MaclawLLMProtocol = cfg.MaclawLLMProtocol
		currentCfg.MaclawLLMContextLength = cfg.MaclawLLMContextLength
		currentCfg.MaclawLLMTimeoutSec = cfg.MaclawLLMTimeoutSec
		currentCfg.MaclawLLMProviders = cfg.MaclawLLMProviders
		currentCfg.MaclawLLMCurrentProvider = cfg.MaclawLLMCurrentProvider
		currentCfg.MaclawLLMProfiles = cfg.MaclawLLMProfiles
		return true
	})
	if err != nil {
		log.Printf("[LLM] SaveMaclawLLMProviders:save_config_failed after=%s err=%v", time.Since(persistStart), err)
		return err
	}
	if profilesChangedElsewhere {
		return fmt.Errorf("LLM model assignments changed elsewhere; refresh provider settings and try again")
	}
	if providersChangedElsewhere {
		return fmt.Errorf("LLM providers changed while the connection test was running; refresh provider settings and try again")
	}
	if !changed {
		return nil
	}
	log.Printf("[LLM] SaveMaclawLLMProviders:save_config=%s", time.Since(persistStart))
	// Provider edits can change URLs, credentials, OAuth state and effective
	// selections. Any prior probe result is unsafe until the profile is checked
	// again, so surface the conservative unverified state immediately.
	a.invalidateMaclawLLMProfileHealth()
	// Only an actual assistant selection change invalidates the global council.
	// Connection/catalog maintenance and coding-only changes must not disturb an
	// active assistant session.
	if assistantSelectionChanged {
		a.clearMoAStickyForAllUsers()
	}
	if a.ctx != nil {
		a.emitEvent("llm-token-usage-changed", cfg.MaclawLLMCurrentProvider)
		if assistantSelectionChanged {
			a.emitEvent("moa-session-changed", nil)
		}
		a.emitEvent("llm-profiles-changed", map[string]string{"changed": "providers"})
	}
	// Invalidate LLM-dependent tool outcome records when the provider changes.
	// PatchConfig (used above) does not go through PatchConfigFields, so the
	// invalidation hook there is not triggered. We must fire it explicitly.
	if tracker := a.usageTracker; tracker != nil {
		for _, toolName := range []string{"craft_tool", "delegate_task", "ask_user"} {
			tracker.InvalidateOutcomes(toolName, "llm_provider_changed")
		}
	}
	// Immediately notify Hub of the LLM configuration change via heartbeat
	// so the Hub-side llm_configured flag is updated without waiting for the
	// next periodic heartbeat cycle.
	a.refreshMemoryEvolutionLLM()
	go a.notifyHubLLMConfigChanged()
	log.Printf("[LLM] SaveMaclawLLMProviders:done total=%s", time.Since(start))
	return nil
}

// notifyHubLLMConfigChanged sends an immediate heartbeat to the Hub so that
// the llm_configured status is refreshed right after the user saves LLM config.
func (a *App) notifyHubLLMConfigChanged() {
	// remoteSessions is published during one-time remote infrastructure
	// initialization. Do not read that pointer while initialization is still in
	// flight: saving a provider can schedule this best-effort notification before
	// the first IM handler asks for remote infrastructure. Before readiness there
	// cannot be a Hub client to notify; after the atomic ready publication the
	// initialization writes are safely visible.
	if a == nil {
		return
	}
	sessions := a.remoteSessionManagerIfReady()
	if sessions == nil {
		return
	}
	hc := sessions.hubClient
	if hc == nil || !hc.IsConnected() {
		return
	}
	if err := hc.SendHeartbeat(); err != nil {
		log.Printf("[LLM] failed to send immediate heartbeat after LLM config change: %v", err)
	}
}

// GetMaclawLLMConfig returns the current MaClaw LLM configuration.
// MaterializeProviderByName returns a full MaclawLLMConfig for a named provider
// using the same OAuth/CredentialStore path as GetMaclawLLMConfig (K19).
func (a *App) MaterializeProviderByName(providerName string) (corelib.MaclawLLMConfig, error) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("provider name required")
	}
	data := a.GetMaclawLLMProviders()
	for _, p := range data.Providers {
		if !strings.EqualFold(strings.TrimSpace(p.Name), providerName) {
			continue
		}
		return a.materializeMaclawLLMProvider(p), nil
	}
	return corelib.MaclawLLMConfig{}, fmt.Errorf("provider %q not found", providerName)
}

// FetchMaclawLLMProfileModels returns the model catalog for a persisted
// provider identity. Unlike FetchProviderModels, it resolves the endpoint and
// credentials on the backend, so the profile-scoped quick picker never has to
// receive API keys just to populate its menu.
func (a *App) FetchMaclawLLMProfileModels(providerID string) ([]ProviderModelItem, error) {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return nil, fmt.Errorf("provider ID is required")
	}
	data := a.GetMaclawLLMProviders()
	provider, found := maclawLLMProviderByReadID(data.Providers, providerID)
	if !found {
		return nil, fmt.Errorf("provider %q not found", providerID)
	}
	// Other managed logins refresh so the menu is not built from a stale
	// snapshot. MiniMax Code does not: its refresh token is single-use, and
	// this menu is the catalog read, not the login check.
	if !minimaxModelListSkipsRefresh(provider) {
		if err := a.ensureOAuthTokenForProvider(providerID); err != nil {
			return nil, fmt.Errorf("refresh provider credentials: %w", err)
		}
		if err := a.ensureCodeGenTokenForProvider(providerID); err != nil {
			return nil, fmt.Errorf("refresh provider credentials: %w", err)
		}
		data = a.GetMaclawLLMProviders()
		provider, found = maclawLLMProviderByReadID(data.Providers, providerID)
		if !found {
			return nil, fmt.Errorf("provider %q not found", providerID)
		}
	}
	resolved := a.materializeMaclawLLMProvider(provider)
	if strings.TrimSpace(resolved.URL) == "" {
		return nil, fmt.Errorf("provider %q has no endpoint", provider.Name)
	}
	return a.fetchProviderModels(resolved.URL, resolved.Key, resolved.Protocol, resolved.UserAgent(), provider.Name, true)
}

func maclawLLMProviderByReadID(providers []corelib.MaclawLLMProvider, providerID string) (corelib.MaclawLLMProvider, bool) {
	for _, provider := range providers {
		if maclawLLMProviderIDForRead(provider) == providerID {
			return provider, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

func (a *App) materializeMaclawLLMProvider(p corelib.MaclawLLMProvider) corelib.MaclawLLMConfig {
	thinkingMode := ""
	if appCfg, err := a.peekOrLoadConfig(); err == nil && appCfg != nil {
		thinkingMode = appCfg.MaclawLLMThinkingMode
	}
	return a.materializeMaclawLLMProviderWithThinking(p, thinkingMode)
}

func (a *App) materializeMaclawLLMProviderWithThinking(p corelib.MaclawLLMProvider, thinkingMode string) corelib.MaclawLLMConfig {
	authKind := normalizeMaclawLLMAuthTypeKind(p.AuthType)
	wireAPI := p.WireAPI
	// Only the ChatGPT Codex subscription endpoint defaults to Responses.
	if wireAPI == "" && p.IsCodexSubscriptionOAuthProvider() {
		wireAPI = "responses-ws"
	}
	key := p.Key
	if authKind.IsOAuth() {
		if runtimeKey := a.oauthRuntimeKey(p); runtimeKey != "" {
			key = runtimeKey
		}
	}
	if authKind.IsOAuth() && strings.TrimSpace(key) == "" {
		log.Printf("[LLM] materialize provider oauth missing credential: wire_api=%s credential_present=%t raw_oauth_present=%t auth=%s",
			wireAPI, p.Key != "", p.OAuthAccessToken != "", p.AuthType)
	}
	resolvedModel := corelib.MigrateZhipuCodingModel(p.Name, p.Model)
	ctxLen, maxOut := p.EffectiveLimitsForModel(resolvedModel)
	// Resolve capability through the per-model decision (probed history and
	// explicit overrides), not the legacy provider boolean alone.
	supportsVision := p.SupportsVision
	if strings.TrimSpace(resolvedModel) != "" {
		supportsVision = corelib.ProviderSupportsVisionForModel(p, resolvedModel)
	}
	cfg := corelib.ApplyGlobalThinkingLevel(corelib.MaclawLLMConfig{
		URL:             p.URL,
		Key:             key,
		Model:           resolvedModel,
		Protocol:        p.Protocol,
		ContextLength:   ctxLen,
		TimeoutSec:      normalizeLLMTimeoutSec(p.TimeoutSec),
		MaxOutputTokens: maxOut,
		SupportsVision:  supportsVision,
		AgentType:       p.AgentType,
		WireAPI:         wireAPI,
		ACPCommand:      p.ACPCommand,
		ACPArgs:         append([]string(nil), p.ACPArgs...),
		ACPCwd:          p.ACPCwd,
		ProviderName:    p.Name,
		ProviderID:      maclawLLMProviderIDForRead(p),
		AuthType:        p.AuthType,
	}, thinkingMode)
	return a.attachTraeAccount(a.attachWorkBuddyAccount(cfg, p), p)
}

// attachTraeAccount copies the stored login-device pair into the runtime
// config so the chat headers reuse the pair the refresh token was minted
// against. The upstream binds the token family to that pair.
func (a *App) attachTraeAccount(cfg corelib.MaclawLLMConfig, p corelib.MaclawLLMProvider) corelib.MaclawLLMConfig {
	if _, ok := trae.ProfileByName(p.Name); !ok {
		if _, ok := trae.ProfileByChatHost(p.URL); !ok {
			return cfg
		}
	}
	if a == nil || a.credentialStore == nil || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
		return cfg
	}
	profile, ok := trae.ProfileByName(p.Name)
	if !ok {
		profile, _ = trae.ProfileByChatHost(p.URL)
	}
	stored, err := a.credentialStore.Read(profile.StoreID)
	if err != nil || stored == nil {
		return cfg
	}
	if strings.TrimSpace(stored.MachineID) != "" {
		cfg.TraeMachineID = strings.TrimSpace(stored.MachineID)
	}
	if strings.TrimSpace(stored.DeviceID) != "" {
		cfg.TraeDeviceID = strings.TrimSpace(stored.DeviceID)
	}
	if strings.TrimSpace(stored.UserID) != "" {
		cfg.TraeUserID = strings.TrimSpace(stored.UserID)
	}
	if strings.TrimSpace(stored.RefreshToken) != "" {
		cfg.TraeRefreshToken = strings.TrimSpace(stored.RefreshToken)
	}
	return cfg
}

func (a *App) attachWorkBuddyAccount(cfg corelib.MaclawLLMConfig, p corelib.MaclawLLMProvider) corelib.MaclawLLMConfig {
	profile, ok := workbuddy.ProfileByName(p.Name)
	if !ok {
		profile, ok = workbuddy.ProfileByURL(p.URL)
	}
	if !ok {
		return cfg
	}
	cfg.Protocol = "openai"
	cfg.WireAPI = ""
	cfg.WorkBuddyOrigin = profile.Origin
	cfg.WorkBuddyRefreshToken = strings.TrimSpace(p.RefreshToken)
	if a == nil || a.credentialStore == nil {
		return cfg
	}
	storeID := credentialStoreProviderID(p)
	if storeID == "" {
		storeID = profile.StoreID
	}
	stored, err := a.credentialStore.Read(storeID)
	if err != nil || stored == nil {
		return cfg
	}
	cfg.WorkBuddyUserID = strings.TrimSpace(stored.UserID)
	cfg.WorkBuddyEnterpriseID = strings.TrimSpace(stored.EnterpriseID)
	cfg.WorkBuddyDomain = strings.TrimSpace(stored.Domain)
	if strings.TrimSpace(stored.RefreshToken) != "" {
		cfg.WorkBuddyRefreshToken = strings.TrimSpace(stored.RefreshToken)
	}
	return cfg
}

func (a *App) reattachVendorAccountForConfig(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	if a == nil || (!workbuddy.Matches(cfg) && !trae.Matches(cfg.ProviderName, cfg.URL)) {
		return cfg
	}
	data := a.GetMaclawLLMProviders()
	id := strings.TrimSpace(cfg.ProviderID)
	name := strings.TrimSpace(cfg.ProviderName)
	attach := func(p corelib.MaclawLLMProvider) corelib.MaclawLLMConfig {
		return a.attachTraeAccount(a.attachWorkBuddyAccount(cfg, p), p)
	}
	if id != "" {
		for _, p := range data.Providers {
			if maclawLLMProviderIDForRead(p) == id {
				return attach(p)
			}
		}
	}
	if name != "" {
		for _, p := range data.Providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, name) {
				return attach(p)
			}
		}
	}
	return attach(corelib.MaclawLLMProvider{
		Name:     cfg.ProviderName,
		URL:      cfg.URL,
		AuthType: cfg.AuthType,
	})
}

// legacyMaclawLLMCurrentProviderName resolves a name-only (pre-profile)
// current-provider selection the same way the provider loader does
// (maclawLLMProvidersFromConfig): legacy Hub/Volcengine aliases canonicalize
// before matching, an empty selection — a config that never saved a provider,
// or one restored without the provider block — and a name that no longer
// exists both fall back to the first available provider.
// Returning the stored name for a match keeps the provider row's spelling, so
// aliases (the TUI Zhipu names) stay on the row they already match.
func legacyMaclawLLMCurrentProviderName(current string, providers []corelib.MaclawLLMProvider) string {
	current = canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(strings.TrimSpace(current)))
	if current != "" {
		for _, provider := range providers {
			if corelib.MaclawLLMProviderNameEqual(provider.Name, current) {
				return strings.TrimSpace(provider.Name)
			}
		}
	}
	// No usable selection (or a retired name): fall back to the first provider
	// that actually has a name. A blank placeholder row must not become the
	// assistant selection merely because "" equals "".
	for _, provider := range providers {
		if name := strings.TrimSpace(provider.Name); name != "" {
			return name
		}
	}
	return current
}

func effectiveMaclawLLMProfiles(cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (*corelib.MaclawLLMProfiles, error) {
	if cfg.MaclawLLMProfiles != nil {
		profiles := *cfg.MaclawLLMProfiles
		// Capture the stored chain generation before the default fills in:
		// version 0/1 files were saved review-first and need the one-time
		// coding-first migration. The migrated copy reports the current
		// version, and a later save persists it.
		legacyReviewFirstChain := profiles.Version < maclawLLMProfilesVersion
		if profiles.Version <= 0 {
			profiles.Version = maclawLLMProfilesVersion
		}
		migrateLegacyCloudProfileRow(&profiles)
		remapLegacyZhipuCodingProfileModels(&profiles, providers)
		remapOpenCodeProfileModels(&profiles, providers)
		// Chat uses the assignment, not the provider row. Migrate an assignment
		// that still holds the same former xAI default the provider row holds.
		// A later explicit choice, such as grok-4.6 after the stored default
		// has moved to grok-4.7, stays.
		remapLegacyXAIProfileModels(&profiles, cfg.MaclawLLMProviders)
		seedCloudAgentLegacyDefault(&profiles, cfg, providers)
		if legacyReviewFirstChain {
			migrateCodingFirstFollowChain(&profiles)
		}
		return &profiles, nil
	}
	// Legacy configs retain name-based selection only until a controlled write.
	// Resolve the name in memory; never materialize IDs or profiles while reading.
	// A config with no saved selection (fresh install, or a config whose
	// provider block was lost) resolves to the first provider, exactly like the
	// provider loader; otherwise the assignment panel and every save would fail
	// with `legacy current provider "" not found` and there would be no way to
	// configure a replacement from the UI.
	current = legacyMaclawLLMCurrentProviderName(current, providers)
	for _, provider := range providers {
		if corelib.MaclawLLMProviderNameEqual(provider.Name, current) {
			profiles := &corelib.MaclawLLMProfiles{
				Version: maclawLLMProfilesVersion,
				Assistant: corelib.MaclawLLMProfile{
					ProviderID: maclawLLMProviderIDForRead(provider),
					Model:      strings.TrimSpace(provider.Model),
				},
				Coding: corelib.MaclawLLMProfile{InheritAssistant: true},
			}
			seedCloudAgentLegacyDefault(profiles, cfg, providers)
			return profiles, nil
		}
	}
	return nil, fmt.Errorf("legacy current provider %q not found", current)
}

// seedCloudAgentLegacyDefault materializes the legacy cloud_agent_llm_provider
// pair as an explicit cloud profile on read, so an upgrade keeps the pick that
// was configured in the 云端 Agent settings panel instead of silently flipping
// to the follow-assistant default. Read-time only: the next assignment save
// persists the seeded row.
//
// The seed is deliberately strict: the row is materialized only when it still
// satisfies the assignment contract this panel enforces at save time — the
// provider resolves by stable ID first then display name, is not a Hub
// service, carries a real endpoint and key, and has passed a connection test
// (or is the current provider, the same exemption
// maclawLLMProviderEligibleForAssignment grants the assistant). An empty
// legacy model is filled from the provider's stored default. Anything stale —
// a deleted provider, a raw-name pick that no longer matches, a hub-service
// row, missing credentials, never tested — stays nil: the follow-assistant
// default applies and an invisible row can never block an unrelated save.
func seedCloudAgentLegacyDefault(profiles *corelib.MaclawLLMProfiles, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider) {
	if profiles == nil || profiles.CloudChat != nil || profiles.Cloud != nil {
		return
	}
	pick := strings.TrimSpace(cfg.CloudAgentLLMProvider)
	if pick == "" {
		return
	}
	provider, ok := resolveMaclawLLMProviderByID(providers, pick)
	if !ok {
		// The legacy settings panel stored the display name when the row had
		// no durable ID yet.
		for _, candidate := range providers {
			if corelib.MaclawLLMProviderNameEqual(candidate.Name, pick) {
				provider, ok = candidate, true
				break
			}
		}
	}
	if !ok || provider.IsHubService || isHubServiceProviderName(strings.TrimSpace(provider.Name)) ||
		strings.TrimSpace(provider.URL) == "" || strings.TrimSpace(provider.Key) == "" ||
		(!provider.ConnectionTestPassed && !corelib.MaclawLLMProviderNameEqual(provider.Name, strings.TrimSpace(cfg.MaclawLLMCurrentProvider))) {
		return
	}
	model := strings.TrimSpace(cfg.CloudAgentLLMModel)
	if model == "" {
		model = strings.TrimSpace(provider.Model)
	}
	profiles.CloudChat = &corelib.MaclawLLMProfile{
		ProviderID: maclawLLMProviderIDForRead(provider),
		Model:      model,
	}
}

// migrateLegacyCloudProfileRow folds the pre-split single cloud default into
// the per-kind rows on read. One-time: the next assignment save persists
// cloud_chat and drops the legacy cloud key. A CloudChat row always wins over
// a stale legacy row.
func migrateLegacyCloudProfileRow(profiles *corelib.MaclawLLMProfiles) {
	if profiles == nil || profiles.Cloud == nil || profiles.CloudChat != nil {
		return
	}
	chat := *profiles.Cloud
	profiles.CloudChat = &chat
	profiles.Cloud = nil
}

// migrateCodingFirstFollowChain rewrites a review-first assignment (the v0/v1
// shape) into the coding-first chain. The old chain resolved 会话 Agent → 审查
// (Coding) → 编码 (CodingImplement), so the primary programming pick was the
// review row. The new chain resolves 会话 Agent → 编码 → 审查: CodingImplement
// is the primary pick, Coding (review) follows it unless pinned.
//
// A pinned review with no independent coding model was the old "programming
// model" pick. Moving that pin into CodingImplement and letting review follow
// keeps the effective pair — both roles already used it. A config with both
// rows pinned is already unambiguous and stays as-is; a review-follow row now
// follows the coding model, which is the new default the operator asked for.
// Cloud rows mirror the same shape (云端会话 → 编码 → 审查).
func migrateCodingFirstFollowChain(profiles *corelib.MaclawLLMProfiles) {
	if profiles == nil {
		return
	}
	if !profiles.Coding.InheritAssistant {
		if maclawLLMProfileAssigned(profiles.Coding) && !maclawLLMProfileAssigned(profiles.CodingImplement) {
			profiles.CodingImplement = profiles.Coding
			profiles.CodingImplement.InheritAssistant = false
			profiles.Coding = corelib.MaclawLLMProfile{InheritAssistant: true}
		} else if !maclawLLMProfileAssigned(profiles.Coding) {
			// An invalid explicit row (neither pinned nor following) is repaired
			// to the follow state; review then resolves through coding.
			profiles.Coding = corelib.MaclawLLMProfile{InheritAssistant: true}
		}
	}
	if impl := profiles.CloudCodingImplement; impl == nil || impl.InheritAssistant {
		if review := profiles.CloudCodingReview; review != nil && !review.InheritAssistant {
			// The old cloud chain resolved review as the primary coding row and
			// implement followed it. Move that pick so the effective pair is
			// unchanged; the review row follows coding again.
			moved := *review
			moved.InheritAssistant = false
			profiles.CloudCodingImplement = &moved
			profiles.CloudCodingReview = nil
		}
	}
	profiles.Version = maclawLLMProfilesVersion
}

// remapLegacyXAIProfileModels moves a built-in xAI assignment off a former
// default when that assignment is still the provider row's stored model.
// Raw provider rows are required: the loaded rows have already replaced
// grok-4.6 with grok-4.7, which would hide the lockstep this recognizes.
func remapLegacyXAIProfileModels(profiles *corelib.MaclawLLMProfiles, raw []corelib.MaclawLLMProvider) {
	if profiles == nil {
		return
	}
	remap := func(profile *corelib.MaclawLLMProfile) {
		if profile == nil {
			return
		}
		model := strings.TrimSpace(profile.Model)
		if !isLegacyXAIDefaultModel(model) {
			return
		}
		provider, ok := resolveMaclawLLMProviderByID(raw, profile.ProviderID)
		if !ok || provider.IsCustom || strings.TrimSpace(provider.Name) != "xAI-Grok" {
			return
		}
		if !strings.EqualFold(strings.TrimSpace(provider.Model), model) {
			return
		}
		profile.Model = xAIGrokDefaultModel
	}
	remap(&profiles.Assistant)
	if !profiles.Coding.InheritAssistant {
		remap(&profiles.Coding)
	}
	if maclawLLMProfileAssigned(profiles.CodingImplement) {
		remap(&profiles.CodingImplement)
	}
	if maclawLLMProfileAssigned(profiles.Caption) {
		remap(&profiles.Caption)
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		remap(profiles.Bubao)
	}
	for _, row := range cloudProfileRows(profiles) {
		if row != nil && !row.InheritAssistant && maclawLLMProfileAssigned(*row) {
			remap(row)
		}
	}
}

// cloudProfileRows lists the pre-split legacy row and every per-kind cloud
// row, so read-time remaps and validation walk them uniformly.
func cloudProfileRows(profiles *corelib.MaclawLLMProfiles) []*corelib.MaclawLLMProfile {
	if profiles == nil {
		return nil
	}
	return []*corelib.MaclawLLMProfile{
		profiles.Cloud, profiles.CloudChat, profiles.CloudCodingReview, profiles.CloudCodingImplement,
	}
}

func remapLegacyZhipuCodingProfileModels(profiles *corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider) {
	if profiles == nil {
		return
	}
	// Also matches GUI hash IDs after a later save assigned a real provider.ID.
	remap := func(profile *corelib.MaclawLLMProfile) {
		if profile == nil {
			return
		}
		provider, ok := resolveMaclawLLMProviderByID(providers, profile.ProviderID)
		if !ok || !corelib.IsZhipuCodingProviderName(provider.Name) {
			return
		}
		profile.Model = corelib.MigrateZhipuCodingModel(provider.Name, profile.Model)
	}
	remap(&profiles.Assistant)
	remap(&profiles.Coding)
	remap(&profiles.CodingImplement)
	if maclawLLMProfileAssigned(profiles.Caption) {
		remap(&profiles.Caption)
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		remap(profiles.Bubao)
	}
	for _, row := range cloudProfileRows(profiles) {
		if row != nil && maclawLLMProfileAssigned(*row) {
			remap(row)
		}
	}
}

func remapOpenCodeProfileModels(profiles *corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider) {
	if profiles == nil {
		return
	}
	remap := func(profile *corelib.MaclawLLMProfile) {
		if profile == nil {
			return
		}
		provider, ok := resolveMaclawLLMProviderByID(providers, profile.ProviderID)
		if !ok {
			return
		}
		profile.Model = constrainOpenCodeModel(provider, profile.Model)
	}
	remap(&profiles.Assistant)
	remap(&profiles.Coding)
	remap(&profiles.CodingImplement)
	if maclawLLMProfileAssigned(profiles.Caption) {
		remap(&profiles.Caption)
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		remap(profiles.Bubao)
	}
	for _, row := range cloudProfileRows(profiles) {
		if row != nil && maclawLLMProfileAssigned(*row) {
			remap(row)
		}
	}
}

func constrainOpenCodeModel(provider corelib.MaclawLLMProvider, model string) string {
	if !isOpenCodeZenProvider(provider) {
		return strings.TrimSpace(model)
	}
	model = strings.TrimSpace(model)
	const prefix = "opencode/"
	if len(model) > len(prefix) && strings.EqualFold(model[:len(prefix)], prefix) {
		model = strings.TrimSpace(model[len(prefix):])
	}
	if strings.EqualFold(model, configfile.OpenCodeZenDefaultModel) {
		return "glm-5.3-flash-free"
	}
	if model == "" {
		if fallback := strings.TrimSpace(provider.Model); fallback != "" && !strings.EqualFold(fallback, configfile.OpenCodeZenDefaultModel) {
			return fallback
		}
		return "glm-5.3-flash-free"
	}
	return model
}

func isOpenCodePresetSlot(provider corelib.MaclawLLMProvider) bool {
	return corelib.MaclawLLMProviderNameEqual(provider.Name, configfile.ExternalAgentProviderOpenCode) ||
		strings.EqualFold(strings.TrimSpace(provider.ImportSource), configfile.ExternalAgentSourceOpenCode)
}

func resolveMaclawLLMProviderByID(providers []corelib.MaclawLLMProvider, providerID string) (corelib.MaclawLLMProvider, bool) {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return corelib.MaclawLLMProvider{}, false
	}
	for _, provider := range providers {
		if maclawLLMProviderIDForRead(provider) == providerID {
			return provider, true
		}
		if corelib.MaclawLLMLegacyProviderID(provider.Name) == providerID {
			return provider, true
		}
	}
	return corelib.MaclawLLMProvider{}, false
}

// ResolveMaclawLLMProfile resolves one persisted execution profile. It is the
// single entry point for new dual-profile callers; it never writes config.
func (a *App) ResolveMaclawLLMProfile(profile string) (corelib.MaclawLLMConfig, error) {
	profile = strings.ToLower(strings.TrimSpace(profile))
	if profile != maclawLLMProfileAssistant && profile != maclawLLMProfileCoding && profile != maclawLLMProfileCaption && profile != maclawLLMProfileSkydive && profile != maclawLLMProfileMBot {
		return corelib.MaclawLLMConfig{}, fmt.Errorf("unknown LLM profile %q", profile)
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	state := a.maclawLLMProvidersFromConfig(&cfg)
	return a.resolveMaclawLLMProfileFromConfig(profile, cfg, state.Providers, state.Current)
}

// resolveMaclawLLMProfileFromConfig resolves one profile from the config and
// provider rows the caller already loaded.
func (a *App) resolveMaclawLLMProfileFromConfig(profile string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string) (corelib.MaclawLLMConfig, error) {
	profiles, err := effectiveMaclawLLMProfiles(cfg, providers, current)
	if err != nil {
		return corelib.MaclawLLMConfig{}, err
	}
	resolved, _, err := a.materializeEffectiveMaclawLLMProfile(profile, cfg, providers, current, profiles)
	return resolved, err
}

// effectiveMaclawLLMProfileSelection finds the provider and model for one
// profile without opening credentials. Role resolution uses it to decide
// whether the assistant assignment wins before paying for materialize.
func effectiveMaclawLLMProfileSelection(profile string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string, profiles *corelib.MaclawLLMProfiles) (corelib.MaclawLLMProvider, string, error) {
	if profiles == nil {
		return corelib.MaclawLLMProvider{}, "", fmt.Errorf("LLM profile %q is not configured", profile)
	}
	selected := profiles.Assistant
	switch profile {
	case maclawLLMProfileCoding:
		// The coding profile is the primary programming model: a pinned
		// CodingImplement wins, an empty one follows the assistant. The review
		// row (Coding) is a derived role that follows this pair.
		if maclawLLMProfileAssigned(profiles.CodingImplement) {
			selected = profiles.CodingImplement
		}
	case maclawLLMProfileCaption:
		if !maclawLLMProfileAssigned(profiles.Caption) {
			return corelib.MaclawLLMProvider{}, "", fmt.Errorf("caption LLM profile is not configured")
		}
		selected = profiles.Caption
	case maclawLLMProfileSkydive:
		// Skydive follows the assistant live until a pair is pinned; an
		// inherit row or an unassigned pin keeps the assistant selection.
		if profiles.Skydive != nil && !profiles.Skydive.InheritAssistant && maclawLLMProfileAssigned(*profiles.Skydive) {
			selected = *profiles.Skydive
		}
	case maclawLLMProfileMBot:
		// MBot follows the local assistant live until a pair is pinned; an
		// inherit row or an unassigned pin keeps the assistant selection.
		if profiles.MBot != nil && !profiles.MBot.InheritAssistant && maclawLLMProfileAssigned(*profiles.MBot) {
			selected = *profiles.MBot
		}
	}
	provider, ok := resolveMaclawLLMProviderByID(providers, selected.ProviderID)
	if !ok && cfg.MaclawLLMProfiles == nil && profile != maclawLLMProfileCaption {
		// Old files do not yet have provider IDs. Coding follows that legacy
		// assistant selection, so the name fallback also applies to coding.
		for _, candidate := range providers {
			if corelib.MaclawLLMProviderNameEqual(candidate.Name, current) {
				provider, ok = candidate, true
				break
			}
		}
	}
	if !ok {
		return corelib.MaclawLLMProvider{}, "", fmt.Errorf("LLM profile %q references unavailable provider", profile)
	}
	model := constrainOpenCodeModel(provider, corelib.MigrateZhipuCodingModel(provider.Name, selected.Model))
	if model == "" {
		return corelib.MaclawLLMProvider{}, "", fmt.Errorf("LLM profile %q has no model", profile)
	}
	return provider, model, nil
}

// materializeEffectiveMaclawLLMProfile resolves one profile from config that
// the caller already loaded. Role resolution uses it so a foreground decision
// cannot observe a second, newer snapshot.
func (a *App) materializeEffectiveMaclawLLMProfile(profile string, cfg corelib.AppConfig, providers []corelib.MaclawLLMProvider, current string, profiles *corelib.MaclawLLMProfiles) (corelib.MaclawLLMConfig, corelib.MaclawLLMProvider, error) {
	provider, model, err := effectiveMaclawLLMProfileSelection(profile, cfg, providers, current, profiles)
	if err != nil {
		return corelib.MaclawLLMConfig{}, corelib.MaclawLLMProvider{}, err
	}
	return a.materializeMaclawLLMSelectionWithThinking(profile, provider, model, cfg.MaclawLLMThinkingMode), provider, nil
}

// materializeMaclawLLMSelection builds a request config from a provider and
// model that were already chosen. Callers that have the selection skip a
// second lookup.
func (a *App) materializeMaclawLLMSelection(profile string, provider corelib.MaclawLLMProvider, model string) corelib.MaclawLLMConfig {
	resolved := a.materializeMaclawLLMProvider(provider)
	resolved.Model = model
	resolved.ContextLength, resolved.MaxOutputTokens = provider.EffectiveLimitsForModel(model)
	resolved.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, model)
	resolved.Profile = profile
	resolved.RouteSource = "base"
	resolved = applyOpenCodeResponsesWire(resolved)
	a.maybeProbeResolvedModelVisionAsync(provider, model, resolved)
	return resolved
}

func (a *App) materializeMaclawLLMSelectionWithThinking(profile string, provider corelib.MaclawLLMProvider, model, thinkingMode string) corelib.MaclawLLMConfig {
	resolved := a.materializeMaclawLLMProviderWithThinking(provider, thinkingMode)
	resolved.Model = model
	resolved.ContextLength, resolved.MaxOutputTokens = provider.EffectiveLimitsForModel(model)
	resolved.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, model)
	resolved.Profile = profile
	resolved.RouteSource = "base"
	resolved = applyOpenCodeResponsesWire(resolved)
	a.maybeProbeResolvedModelVisionAsync(provider, model, resolved)
	return resolved
}

// applyOpenCodeResponsesWire points models that reject Chat Completions at
// the Responses API. An explicit wire already chosen by the provider stays.
func applyOpenCodeResponsesWire(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	if strings.TrimSpace(cfg.WireAPI) == "" && corelib.OpenCodeUsesResponsesAPI(cfg.URL, cfg.Model) {
		cfg.WireAPI = "responses"
	}
	return cfg
}

func (a *App) GetMaclawLLMConfig() corelib.MaclawLLMConfig {
	cfg, err := a.ResolveMaclawLLMProfile(maclawLLMProfileAssistant)
	if err != nil {
		return corelib.MaclawLLMConfig{}
	}
	return cfg
}

// aiAssistantUpstreamLLMConfig is the upstream the interactive AI assistant
// calls. The chat loop resolves the foreground role first and falls back to
// the assistant profile; a skill proxy has to use that same snapshot.
func (a *App) aiAssistantUpstreamLLMConfig() corelib.MaclawLLMConfig {
	if a == nil {
		return corelib.MaclawLLMConfig{}
	}
	if cfg, err := a.ResolveMaclawLLMRole(maclawLLMRoleForeground); err == nil {
		if strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(cfg.Model) != "" {
			return cfg
		}
	}
	return a.GetMaclawLLMConfig()
}

// skillOpenAIProxyConfig builds the local skill proxy from the AI assistant's
// upstream. recordUsage attributes successful proxy calls to that provider.
func (a *App) skillOpenAIProxyConfig(recordUsage bool) corelib.OpenAIProxyConfig {
	llmCfg := corelib.MaclawLLMConfig{}
	if a != nil {
		llmCfg = a.aiAssistantUpstreamLLMConfig()
	}
	proxyCfg := corelib.OpenAIProxyConfigFromLLM(llmCfg)
	proxyCfg.DecorateUpstream = decorateSkillProxyLikeAssistant
	proxyCfg.BaseTransport = skillProxyUpstreamRoundTripper(llmCfg)
	if recordUsage && a != nil {
		providerName := maclawLLMUsageProviderName(a, llmCfg)
		proxyCfg.UsageCallback = func(usage corelib.OpenAIProxyUsage) {
			if providerName == "" {
				return
			}
			a.AccumulateLLMTokenUsageWithCache(providerName, usage.InputTokens, usage.OutputTokens, usage.CachedInputTokens, usage.CacheWriteTokens)
			a.AccumulateLLMProfileTokenUsageWithCache(llmCfg, usage.InputTokens, usage.OutputTokens, usage.CachedInputTokens, usage.CacheWriteTokens)
		}
	}
	return proxyCfg
}

func decorateSkillProxyLikeAssistant(req *http.Request, cfg corelib.MaclawLLMConfig) {
	llm.ApplyProviderAuthHeaders(req, cfg)
	llm.ApplyWorkloadHintHeaders(req, cfg)
}

// skillProxyUpstreamRoundTripper is the assistant's outbound pool, with the
// same provider body rewrite the assistant client installs. Providers that
// speak plain OpenAI keep the shared pool itself.
func skillProxyUpstreamRoundTripper(cfg corelib.MaclawLLMConfig) http.RoundTripper {
	client := llm.WrapAssistantHTTPClient(&http.Client{Transport: skillProxyUpstreamTransport}, cfg)
	if client == nil || client.Transport == nil {
		return skillProxyUpstreamTransport
	}
	return client.Transport
}

// GetCodingLLMConfig returns the assignment coding chain before the existing
// reasoning/vision router applies a final request-level override. The primary
// coding (implement) model wins; an empty slot follows the assistant. The
// review row follows that pair, so a review-first config migrated on read
// keeps serving the same model.
func (a *App) GetCodingLLMConfig() corelib.MaclawLLMConfig {
	if a == nil {
		return corelib.MaclawLLMConfig{}
	}
	layer, ok := a.codingAssignmentLayer()
	if !ok {
		return corelib.MaclawLLMConfig{}
	}
	return a.resolveCodingRoleConfig(codingModelRoleCoding, []CodingModelLayer{layer})
}

// GetCaptionLLMConfig returns the optional Computer Use caption model.
// Empty means unlabeled boxes stay on OCR/a11y/heuristic labels.
func (a *App) GetCaptionLLMConfig() corelib.MaclawLLMConfig {
	cfg, err := a.ResolveMaclawLLMProfile(maclawLLMProfileCaption)
	if err != nil {
		return corelib.MaclawLLMConfig{}
	}
	return cfg
}

func maclawLLMProfileAssigned(profile corelib.MaclawLLMProfile) bool {
	return strings.TrimSpace(profile.ProviderID) != "" || strings.TrimSpace(profile.Model) != ""
}

func validateMaclawLLMProfiles(profiles corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider) error {
	if profiles.Version > maclawLLMProfilesVersion {
		return fmt.Errorf("unsupported LLM profile version %d", profiles.Version)
	}
	if strings.TrimSpace(profiles.Assistant.ProviderID) == "" || strings.TrimSpace(profiles.Assistant.Model) == "" {
		return fmt.Errorf("assistant provider and model are required")
	}
	if _, ok := resolveMaclawLLMProviderByID(providers, profiles.Assistant.ProviderID); !ok {
		return fmt.Errorf("assistant references an unavailable provider")
	}
	if !profiles.Coding.InheritAssistant {
		if strings.TrimSpace(profiles.Coding.ProviderID) == "" || strings.TrimSpace(profiles.Coding.Model) == "" {
			return fmt.Errorf("review provider and model are required when it does not follow the coding model")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.Coding.ProviderID); !ok {
			return fmt.Errorf("coding references an unavailable provider")
		}
	}
	if maclawLLMProfileAssigned(profiles.CodingImplement) {
		if strings.TrimSpace(profiles.CodingImplement.ProviderID) == "" || strings.TrimSpace(profiles.CodingImplement.Model) == "" {
			return fmt.Errorf("coding model provider and model are required when a coding model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.CodingImplement.ProviderID); !ok {
			return fmt.Errorf("coding model references an unavailable provider")
		}
	}
	if maclawLLMProfileAssigned(profiles.Caption) {
		if strings.TrimSpace(profiles.Caption.ProviderID) == "" || strings.TrimSpace(profiles.Caption.Model) == "" {
			return fmt.Errorf("caption provider and model are required when a caption model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.Caption.ProviderID); !ok {
			return fmt.Errorf("caption references an unavailable provider")
		}
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		if strings.TrimSpace(profiles.Bubao.ProviderID) == "" || strings.TrimSpace(profiles.Bubao.Model) == "" {
			return fmt.Errorf("bubao provider and model are required when a bubao model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.Bubao.ProviderID); !ok {
			return fmt.Errorf("bubao references an unavailable provider")
		}
	}
	// Skydive validates the same shape as the coding pin: a row that claims a
	// pair must carry both sides on a resolvable provider; follow rows skip.
	if profiles.Skydive != nil && !profiles.Skydive.InheritAssistant && maclawLLMProfileAssigned(*profiles.Skydive) {
		if strings.TrimSpace(profiles.Skydive.ProviderID) == "" || strings.TrimSpace(profiles.Skydive.Model) == "" {
			return fmt.Errorf("skydive provider and model are required when a skydive model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.Skydive.ProviderID); !ok {
			return fmt.Errorf("skydive references an unavailable provider")
		}
	}
	if profiles.MBot != nil && !profiles.MBot.InheritAssistant && maclawLLMProfileAssigned(*profiles.MBot) {
		if strings.TrimSpace(profiles.MBot.ProviderID) == "" || strings.TrimSpace(profiles.MBot.Model) == "" {
			return fmt.Errorf("mbot provider and model are required when an mbot model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, profiles.MBot.ProviderID); !ok {
			return fmt.Errorf("mbot references an unavailable provider")
		}
	}
	// Cloud rows keep the pointer tri-state per kind: nil follows the parent
	// chain, InheritAssistant follows explicitly, an assigned row needs a
	// resolvable provider + model, and an unassigned non-inherit row is the
	// explicit MaClaw official pin.
	for _, row := range cloudProfileRows(&profiles) {
		if row == nil || row.InheritAssistant || !maclawLLMProfileAssigned(*row) {
			continue
		}
		if strings.TrimSpace(row.ProviderID) == "" || strings.TrimSpace(row.Model) == "" {
			return fmt.Errorf("cloud provider and model are required when a cloud model is selected")
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, row.ProviderID); !ok {
			return fmt.Errorf("cloud references an unavailable provider")
		}
	}
	for _, role := range []struct {
		name       string
		assignment corelib.MaclawLLMRoleAssignment
	}{
		{"foreground", profiles.Foreground},
		{"background", profiles.Background},
		{"computer use", profiles.ComputerUse},
		{"grounder", profiles.Grounder},
		{"decision", profiles.Decision},
	} {
		if err := validateMaclawLLMRoleAssignment(role.name, role.assignment, providers); err != nil {
			return err
		}
	}
	horizonOverrides := []struct {
		name    string
		profile corelib.MaclawLLMProfile
	}{
		{"horizon manager", profiles.Horizon.Manager},
		{"horizon auditor", profiles.Horizon.Auditor},
		{"horizon executor", profiles.Horizon.Executor},
	}
	for _, override := range horizonOverrides {
		if !maclawLLMProfileAssigned(override.profile) {
			continue
		}
		if strings.TrimSpace(override.profile.ProviderID) == "" || strings.TrimSpace(override.profile.Model) == "" {
			return fmt.Errorf("%s provider and model are required when a horizon role model is selected", override.name)
		}
		if _, ok := resolveMaclawLLMProviderByID(providers, override.profile.ProviderID); !ok {
			return fmt.Errorf("%s references an unavailable provider", override.name)
		}
	}
	return nil
}

// validateMaclawLLMProfileAssignments enforces the assignment surface's
// eligibility contract at the persistence boundary as well as in the UI. A
// stale window, bottom picker, or direct Wails caller must not be able to
// attach an execution profile to an untested provider.
//
// Keep this separate from validateMaclawLLMProfiles: provider management must
// still be able to save a legacy configuration whose existing profile predates
// connection-test tracking, so the user can repair it by testing a provider.
func validateMaclawLLMProfileAssignments(profiles, previous corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider, current string, app *App) error {
	if err := validateMaclawLLMProfiles(profiles, providers); err != nil {
		return err
	}
	requireTested := func(profile, providerID, previousProviderID string) error {
		provider, ok := resolveMaclawLLMProviderByID(providers, providerID)
		if !ok {
			return fmt.Errorf("%s provider has not passed a connection test; test and save it in provider management first", profile)
		}
		storedKey := ""
		if app != nil {
			storedKey = app.resolveProviderKeyFromStore(provider)
		}
		if !maclawLLMProviderEligibleForAssignment(provider, current, storedKey) && !sameMaclawLLMProfileProviderID(previousProviderID, providerID, providers) {
			return fmt.Errorf("%s provider has not passed a connection test; test and save it in provider management first", profile)
		}
		return nil
	}
	if err := requireTested("assistant", profiles.Assistant.ProviderID, previous.Assistant.ProviderID); err != nil {
		return err
	}
	if !profiles.Coding.InheritAssistant {
		previousCodingID := previous.Coding.ProviderID
		if previous.Coding.InheritAssistant {
			previousCodingID = previous.Assistant.ProviderID
			// The quick coding switch latches a following review row onto the
			// outgoing coding pair. That provider was already eligible as the
			// coding row's assignment, so it must not be re-tested through the
			// assistant fallback.
			if maclawLLMProfileAssigned(previous.CodingImplement) &&
				sameMaclawLLMProfileProviderID(previous.CodingImplement.ProviderID, profiles.Coding.ProviderID, providers) {
				previousCodingID = previous.CodingImplement.ProviderID
			}
		}
		if err := requireTested("coding", profiles.Coding.ProviderID, previousCodingID); err != nil {
			return err
		}
	}
	if maclawLLMProfileAssigned(profiles.CodingImplement) {
		if err := requireTested("coding model", profiles.CodingImplement.ProviderID, previous.CodingImplement.ProviderID); err != nil {
			return err
		}
	}
	if maclawLLMProfileAssigned(profiles.Caption) {
		if err := requireTested("caption", profiles.Caption.ProviderID, previous.Caption.ProviderID); err != nil {
			return err
		}
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		previousID := ""
		if previous.Bubao != nil {
			previousID = previous.Bubao.ProviderID
		}
		if err := requireTested("bubao", profiles.Bubao.ProviderID, previousID); err != nil {
			return err
		}
	}
	if profiles.Skydive != nil && !profiles.Skydive.InheritAssistant && maclawLLMProfileAssigned(*profiles.Skydive) {
		previousID := ""
		if previous.Skydive != nil {
			previousID = previous.Skydive.ProviderID
		}
		if err := requireTested("skydive", profiles.Skydive.ProviderID, previousID); err != nil {
			return err
		}
	}
	if profiles.MBot != nil && !profiles.MBot.InheritAssistant && maclawLLMProfileAssigned(*profiles.MBot) {
		previousID := ""
		if previous.MBot != nil {
			previousID = previous.MBot.ProviderID
		}
		if err := requireTested("mbot", profiles.MBot.ProviderID, previousID); err != nil {
			return err
		}
	}
	// A cloud custom push hands the provider's endpoint and key to the user's
	// own maclawsrv, so a hub-service row (this Hub's own API, no real key of
	// its own) can never serve it. Per kind: each row enforces the same rule
	// against its own previous pick.
	for _, row := range []struct {
		assign   *corelib.MaclawLLMProfile
		previous *corelib.MaclawLLMProfile
	}{
		{profiles.Cloud, previous.Cloud},
		{profiles.CloudChat, previous.CloudChat},
		{profiles.CloudCodingReview, previous.CloudCodingReview},
		{profiles.CloudCodingImplement, previous.CloudCodingImplement},
	} {
		if row.assign == nil || row.assign.InheritAssistant || !maclawLLMProfileAssigned(*row.assign) {
			continue
		}
		previousProviderID := ""
		if row.previous != nil {
			previousProviderID = row.previous.ProviderID
		}
		if err := requireTested("cloud", row.assign.ProviderID, previousProviderID); err != nil {
			return err
		}
		if provider, ok := resolveMaclawLLMProviderByID(providers, row.assign.ProviderID); ok &&
			(provider.IsHubService || isHubServiceProviderName(strings.TrimSpace(provider.Name))) {
			return fmt.Errorf("cloud provider cannot be a Hub service; pick a desktop provider with its own endpoint")
		}
	}
	for _, role := range []struct {
		name       string
		assignment corelib.MaclawLLMRoleAssignment
		previousID string
	}{
		{"foreground", profiles.Foreground, previous.Foreground.ProviderID},
		{"background", profiles.Background, previous.Background.ProviderID},
		{"computer use", profiles.ComputerUse, previous.ComputerUse.ProviderID},
		{"grounder", profiles.Grounder, previous.Grounder.ProviderID},
		{"decision", profiles.Decision, previous.Decision.ProviderID},
	} {
		if role.assignment.InheritsHub() || strings.TrimSpace(role.assignment.ProviderID) == "" {
			continue
		}
		if err := requireTested(role.name, role.assignment.ProviderID, role.previousID); err != nil {
			return err
		}
	}
	return nil
}

// remapLegacyProfileProviderIDs translates read-only IDs handed to a legacy
// config's UI into the durable IDs allocated during its first controlled save.
// It only changes exact legacy aliases, never an explicit persisted ID.
func remapLegacyProfileProviderIDs(profiles *corelib.MaclawLLMProfiles, before, after []corelib.MaclawLLMProvider) {
	if profiles == nil || len(before) == 0 || len(after) == 0 {
		return
	}
	durableByLegacyID := make(map[string]string, len(before))
	for _, oldProvider := range before {
		legacyID := maclawLLMProviderIDForRead(oldProvider)
		if strings.TrimSpace(oldProvider.ID) != "" {
			continue
		}
		for _, newProvider := range after {
			if strings.EqualFold(strings.TrimSpace(oldProvider.Name), strings.TrimSpace(newProvider.Name)) {
				durableByLegacyID[legacyID] = strings.TrimSpace(newProvider.ID)
				break
			}
		}
	}
	if mapped := durableByLegacyID[strings.TrimSpace(profiles.Assistant.ProviderID)]; mapped != "" {
		profiles.Assistant.ProviderID = mapped
	}
	if mapped := durableByLegacyID[strings.TrimSpace(profiles.Coding.ProviderID)]; mapped != "" {
		profiles.Coding.ProviderID = mapped
	}
	if mapped := durableByLegacyID[strings.TrimSpace(profiles.CodingImplement.ProviderID)]; mapped != "" {
		profiles.CodingImplement.ProviderID = mapped
	}
	if mapped := durableByLegacyID[strings.TrimSpace(profiles.Caption.ProviderID)]; mapped != "" {
		profiles.Caption.ProviderID = mapped
	}
	if profiles.Bubao != nil {
		if mapped := durableByLegacyID[strings.TrimSpace(profiles.Bubao.ProviderID)]; mapped != "" {
			profiles.Bubao.ProviderID = mapped
		}
	}
	for _, row := range cloudProfileRows(profiles) {
		if row == nil {
			continue
		}
		if mapped := durableByLegacyID[strings.TrimSpace(row.ProviderID)]; mapped != "" {
			row.ProviderID = mapped
		}
	}
	for _, role := range []*corelib.MaclawLLMRoleAssignment{
		&profiles.Foreground, &profiles.Background, &profiles.ComputerUse, &profiles.Grounder,
		&profiles.Decision,
	} {
		if mapped := durableByLegacyID[strings.TrimSpace(role.ProviderID)]; mapped != "" {
			role.ProviderID = mapped
		}
	}
}

func maclawLLMProfileRevision(cfg corelib.AppConfig) string {
	// This is intentionally derived only from the model-assignment contract and
	// stable provider identities. Editing an API key must not make an open
	// assignment draft stale, while provider/model changes must.
	type revisionProvider struct {
		ID                   string   `json:"id"`
		Name                 string   `json:"name"`
		Model                string   `json:"model"`
		Models               []string `json:"models,omitempty"`
		ConnectionTestPassed bool     `json:"connection_test_passed"`
	}
	payload := struct {
		Providers []revisionProvider         `json:"providers"`
		Profiles  *corelib.MaclawLLMProfiles `json:"profiles"`
		Current   string                     `json:"current"`
	}{
		Profiles: cfg.MaclawLLMProfiles,
		Current:  strings.TrimSpace(cfg.MaclawLLMCurrentProvider),
	}
	for _, provider := range cfg.MaclawLLMProviders {
		payload.Providers = append(payload.Providers, revisionProvider{
			ID: maclawLLMProviderIDForRead(provider), Name: strings.TrimSpace(provider.Name),
			Model: strings.TrimSpace(provider.Model), Models: append([]string(nil), provider.Models...),
			ConnectionTestPassed: provider.ConnectionTestPassed,
		})
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:16])
}

// maclawLLMProviderRevision covers the complete provider payload and the
// selected provider. A Test & Save receives the whole list from the UI, so a
// narrower connection-only revision could still overwrite a concurrent model
// catalog, capability, or selection update with its stale snapshot.
func maclawLLMProviderRevision(cfg corelib.AppConfig) string {
	payload := struct {
		Providers []corelib.MaclawLLMProvider `json:"providers"`
		Current   string                      `json:"current"`
	}{
		Providers: cfg.MaclawLLMProviders,
		Current:   cfg.MaclawLLMCurrentProvider,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:16])
}

func maclawLLMProfileHealthKey(profile, providerID, model string) string {
	return strings.ToLower(strings.TrimSpace(profile)) + "|" + strings.TrimSpace(providerID) + "|" + strings.TrimSpace(model)
}

func (a *App) maclawLLMProfileHealthFor(profile, providerID, model string) (maclawLLMProfileHealthRecord, bool) {
	key := maclawLLMProfileHealthKey(profile, providerID, model)
	a.llmProfileHealthMu.Lock()
	defer a.llmProfileHealthMu.Unlock()
	record, ok := a.llmProfileHealth[key]
	return record, ok
}

func (a *App) setMaclawLLMProfileHealth(profile, providerID, model string, record maclawLLMProfileHealthRecord) bool {
	key := maclawLLMProfileHealthKey(profile, providerID, model)
	a.llmProfileHealthMu.Lock()
	defer a.llmProfileHealthMu.Unlock()
	if a.llmProfileHealth == nil {
		a.llmProfileHealth = make(map[string]maclawLLMProfileHealthRecord)
	}
	// A successful real request is stronger evidence than an optional probe
	// endpoint. Keep that success through transient probe failures; the next
	// successful probe refreshes its timestamp, while configuration/auth errors
	// still replace it immediately.
	if previous, ok := a.llmProfileHealth[key]; ok && previous.Health == "configured" && record.Health == "unverified" {
		return false
	}
	// Repeated completed turns should not turn into a UI event storm. Once a
	// route is verified, its status is already current; the next regular probe
	// can refresh the timestamp without forcing every response to re-render the
	// sidebar.
	if previous, ok := a.llmProfileHealth[key]; ok && previous.Health == record.Health && previous.ReasonCode == record.ReasonCode {
		return false
	}
	a.llmProfileHealth[key] = record
	return true
}

// setMaclawLLMProfileHealthIfCurrent commits a probe only when the profile
// still resolves to the same provider/model snapshot. Profile health is an
// ephemeral cache, so discarding a raced result is safer than presenting the
// success/failure of a previous selection after a concurrent save.
func (a *App) setMaclawLLMProfileHealthIfCurrent(profile string, resolved corelib.MaclawLLMConfig, record maclawLLMProfileHealthRecord) bool {
	profile = strings.ToLower(strings.TrimSpace(profile))
	if profile != maclawLLMProfileAssistant && profile != maclawLLMProfileCoding && profile != maclawLLMProfileCaption {
		return false
	}
	current, err := a.ResolveMaclawLLMProfile(profile)
	if err != nil || strings.TrimSpace(current.ProviderID) != strings.TrimSpace(resolved.ProviderID) || strings.TrimSpace(current.Model) != strings.TrimSpace(resolved.Model) {
		return false
	}
	return a.setMaclawLLMProfileHealth(profile, resolved.ProviderID, resolved.Model, record)
}

// markMaclawLLMProfileHealthyIfCurrent promotes a completed real chat request
// to the strongest health evidence. Some compatible providers answer chat
// completions but reject or do not implement the optional /models probe, so
// relying on that probe alone leaves a working assistant marked offline.
//
// A request may finish after the user changes provider or model. The current
// profile check prevents such a stale response from changing the new route's
// status.
func (a *App) markMaclawLLMProfileHealthyIfCurrent(resolved corelib.MaclawLLMConfig) {
	profile := strings.ToLower(strings.TrimSpace(resolved.Profile))
	if !a.setMaclawLLMProfileHealthIfCurrent(profile, resolved, maclawLLMProfileHealthRecord{
		Health:    "configured",
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}) {
		return
	}
	if a.ctx != nil {
		a.emitEvent("llm-profile-health-changed", map[string]string{"profile": profile})
	}
}

// invalidateMaclawLLMProfileHealth is called after controlled model/provider
// writes. It clears all entries instead of attempting a fragile diff across
// credential and provider-management paths; the cache is tiny and an
// unverified summary is the safe immediate truth after any selection change.
func (a *App) invalidateMaclawLLMProfileHealth() {
	a.llmProfileHealthMu.Lock()
	a.llmProfileHealth = nil
	a.llmProfileHealthMu.Unlock()
}

func profileSummaryFromResolved(app *App, profile string, inherit bool, resolved corelib.MaclawLLMConfig, err error) MaclawLLMProfileEffectiveSummary {
	summary := MaclawLLMProfileEffectiveSummary{Profile: profile, InheritAssistant: inherit, RouteHint: "base"}
	if err != nil || strings.TrimSpace(resolved.ProviderName) == "" || strings.TrimSpace(resolved.Model) == "" || strings.TrimSpace(resolved.URL) == "" {
		summary.Health = "invalid"
		summary.ReasonCode = "invalid_configuration"
		return summary
	}
	summary.Configured = true
	summary.ProviderID = strings.TrimSpace(resolved.ProviderID)
	summary.ProviderName = strings.TrimSpace(resolved.ProviderName)
	summary.Model = strings.TrimSpace(resolved.Model)
	// A key may be provided by the Hub/OAuth credential store rather than the
	// profile resolver. Missing credentials are therefore unverified, not an
	// invalid selection.
	if app != nil {
		if record, ok := app.maclawLLMProfileHealthFor(profile, summary.ProviderID, summary.Model); ok {
			summary.Health = record.Health
			summary.CheckedAt = record.CheckedAt
			summary.ReasonCode = record.ReasonCode
			return summary
		}
	}
	summary.Health = "unverified"
	if strings.TrimSpace(resolved.Key) == "" && !isHubServiceProviderName(resolved.ProviderName) {
		summary.ReasonCode = "credentials_unverified"
	}
	return summary
}

// maclawLLMCloudProfileSummary is the read-model line for the 云端 Agent
// default card (settings → 云端 Agent). It resolves through the same
// selection the runtime applies (cloudAgentLLMDefaultSelection), so
// follow-assistant shows the assistant's live provider·model and an unusable
// row degrades to the official display instead of promising a broken
// endpoint. A stored custom pick keeps its ProviderID/Model visible even when
// it cannot resolve right now: the card shows what is configured, the
// runtime decides what actually serves the turn.
func maclawLLMCloudProfileSummary(cfg corelib.AppConfig, profiles corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider, current string) MaclawLLMProfileEffectiveSummary {
	return maclawLLMCloudKindSummary(cfg, profiles, providers, current, cloudAgentLLMKindChat, maclawLLMProfileCloud)
}

// maclawLLMCloudKindSummary is the read-model line for one per-kind cloud row
// (settings → 云端 Agent / 大模型配置). It resolves through the same
// selection the runtime applies, so a follow row shows the parent chain's
// live provider·model and an unusable row degrades to the official display
// instead of promising a broken endpoint. A stored custom pick keeps its
// ProviderID/Model visible even when it cannot resolve right now: the card
// shows what is configured, the runtime decides what actually serves the
// turn.
func maclawLLMCloudKindSummary(cfg corelib.AppConfig, profiles corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider, current string, kind cloudAgentLLMKind, profileLabel string) MaclawLLMProfileEffectiveSummary {
	summary := MaclawLLMProfileEffectiveSummary{Profile: profileLabel}
	row := cloudAgentLLMKindRow(profiles, kind)
	if row == nil {
		row = &corelib.MaclawLLMProfile{InheritAssistant: true}
	}
	summary.InheritAssistant = row.InheritAssistant
	if !row.InheritAssistant && maclawLLMProfileAssigned(*row) {
		summary.ProviderID = strings.TrimSpace(row.ProviderID)
		summary.Model = strings.TrimSpace(row.Model)
	}
	if provider, model, ok := cloudAgentLLMSelectionForKind(cfg, providers, current, kind); ok {
		summary.ProviderID = maclawLLMProviderIDForRead(provider)
		summary.ProviderName = strings.TrimSpace(provider.Name)
		summary.Model = strings.TrimSpace(model)
		summary.Configured = true
	}
	return summary
}

func profileSupportsVisionForModel(providers []corelib.MaclawLLMProvider, providerID, model string) bool {
	provider, ok := resolveMaclawLLMProviderByID(providers, providerID)
	return ok && corelib.ProviderSupportsVisionForModel(provider, model)
}

// maclawLLMAssignmentProviders returns saved providers in saved order, using
// the loader's normalized copy so official catalogs (xAI, 星辰) are visible
// before anyone fetches /models. Presets the loader inserted are left out.
func maclawLLMAssignmentProviders(saved, loaded []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	if len(saved) == 0 {
		if len(loaded) == 0 {
			return defaultMaclawLLMProviders()
		}
		return append([]corelib.MaclawLLMProvider(nil), loaded...)
	}
	used := make([]bool, len(loaded))
	find := func(match func(corelib.MaclawLLMProvider) bool) (corelib.MaclawLLMProvider, bool) {
		for i, provider := range loaded {
			if used[i] || !match(provider) {
				continue
			}
			used[i] = true
			return provider, true
		}
		return corelib.MaclawLLMProvider{}, false
	}
	out := make([]corelib.MaclawLLMProvider, 0, len(saved))
	for _, raw := range saved {
		name := canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(strings.TrimSpace(raw.Name)))
		var provider corelib.MaclawLLMProvider
		var ok bool
		if id := strings.TrimSpace(raw.ID); id != "" {
			// A durable ID that the loader dropped must not fall through to
			// the name. That would bind the row to a different provider.
			provider, ok = find(func(candidate corelib.MaclawLLMProvider) bool {
				return strings.TrimSpace(candidate.ID) == id
			})
		} else if name != "" {
			provider, ok = find(func(candidate corelib.MaclawLLMProvider) bool {
				return corelib.MaclawLLMProviderNameEqual(candidate.Name, name)
			})
		}
		if !ok {
			continue
		}
		out = append(out, provider)
	}
	return out
}

// GetMaclawLLMProfilePanelState returns both persistent profile drafts and
// their effective selections. It reads the configuration once and never
// exposes provider URLs, API keys, OAuth tokens, or raw health diagnostics.
func (a *App) GetMaclawLLMProfilePanelState() (MaclawLLMProfilePanelState, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return MaclawLLMProfilePanelState{}, err
	}
	loaded := a.maclawLLMProvidersFromConfig(&cfg)
	// Keep the user's saved rows, including read-time catalog backfill, but do
	// not offer built-in presets that exist only because the loader inserts
	// every default. An unsaved preset must not reappear just because it is
	// still the current name or a profile still holds its legacy id.
	providers := maclawLLMAssignmentProviders(cfg.MaclawLLMProviders, loaded.Providers)
	profiles, err := effectiveMaclawLLMProfiles(cfg, providers, cfg.MaclawLLMCurrentProvider)
	if err != nil {
		return MaclawLLMProfilePanelState{}, err
	}
	state := MaclawLLMProfilePanelState{Profiles: *profiles, HubRoleModels: cfg.HubRoleModels, Revision: maclawLLMProfileRevision(cfg)}
	state.LimitReasonCode = a.maclawLLMLimitReasonCode()
	for _, provider := range providers {
		// Assigning an unverified catalog endpoint to an execution profile can
		// make a working assistant silently switch to a broken service. Keep
		// provider management comprehensive, but expose only tested entries —
		// plus the live current provider and any provider already assigned.
		if !maclawLLMProviderEligibleForAssignment(provider, cfg.MaclawLLMCurrentProvider, a.resolveProviderKeyFromStore(provider)) &&
			!maclawLLMProviderReferencedByProfiles(*profiles, provider) {
			continue
		}
		state.Providers = append(state.Providers, MaclawLLMProfileProviderSummary{
			ID: maclawLLMProviderIDForRead(provider), Name: strings.TrimSpace(provider.Name),
			Model: strings.TrimSpace(provider.Model), Models: append([]string(nil), provider.Models...),
			ConnectionTestPassed: provider.ConnectionTestPassed,
			IsHubService:         provider.IsHubService, SupportsVision: corelib.ProviderSupportsVisionForModel(provider, provider.Model),
			VisionModels:       append([]string(nil), provider.VisionModels...),
			VisionTestedModels: append([]string(nil), provider.VisionTestedModels...),
			AuthType:           provider.AuthType,
		})
	}
	assistant, assistantErr := a.resolveMaclawLLMProfileFromConfig(maclawLLMProfileAssistant, cfg, loaded.Providers, loaded.Current)
	state.Assistant = profileSummaryFromResolved(a, maclawLLMProfileAssistant, false, assistant, assistantErr)
	state.Assistant.SupportsVision = profileSupportsVisionForModel(providers, state.Assistant.ProviderID, state.Assistant.Model)
	if state.Assistant.ProviderID == "" {
		state.Assistant.ProviderID = profiles.Assistant.ProviderID
	}
	coding, codingErr := a.resolveMaclawLLMProfileFromConfig(maclawLLMProfileCoding, cfg, loaded.Providers, loaded.Current)
	// The coding profile is the 编码 row: an empty CodingImplement follows the
	// assistant, a pinned one is the primary pick. Review rides along and is
	// surfaced inside the assignment panel, not as its own summary.
	codingFollowsAssistant := !maclawLLMProfileAssigned(profiles.CodingImplement)
	state.Coding = profileSummaryFromResolved(a, maclawLLMProfileCoding, codingFollowsAssistant, coding, codingErr)
	state.Coding.SupportsVision = profileSupportsVisionForModel(providers, state.Coding.ProviderID, state.Coding.Model)
	if codingFollowsAssistant {
		state.Coding.ProviderID = profiles.Assistant.ProviderID
		// Following is an alias of the assistant's effective selection, not a
		// second health probe. Preserve coding identity while copying only the
		// safe outcome fields.
		state.Coding.Configured = state.Assistant.Configured
		state.Coding.SupportsVision = state.Assistant.SupportsVision
		state.Coding.Health = state.Assistant.Health
		state.Coding.CheckedAt = state.Assistant.CheckedAt
		state.Coding.ReasonCode = state.Assistant.ReasonCode
	} else {
		if state.Coding.ProviderID == "" {
			state.Coding.ProviderID = profiles.CodingImplement.ProviderID
		}
	}
	if !maclawLLMProfileAssigned(profiles.Caption) {
		state.Caption = MaclawLLMProfileEffectiveSummary{Profile: maclawLLMProfileCaption}
	} else {
		caption, captionErr := a.resolveMaclawLLMProfileFromConfig(maclawLLMProfileCaption, cfg, loaded.Providers, loaded.Current)
		state.Caption = profileSummaryFromResolved(a, maclawLLMProfileCaption, false, caption, captionErr)
		state.Caption.SupportsVision = profileSupportsVisionForModel(providers, state.Caption.ProviderID, state.Caption.Model)
		if state.Caption.ProviderID == "" {
			state.Caption.ProviderID = profiles.Caption.ProviderID
		}
	}
	// Skydive follows the assistant until a pair is pinned; the summary shows
	// the pair that would actually serve the next request. A following row
	// borrows the assistant's live health outcome instead of probing twice,
	// the same way the coding-follow row does.
	skydiveFollows := profiles.Skydive == nil || profiles.Skydive.InheritAssistant || !maclawLLMProfileAssigned(*profiles.Skydive)
	skydive, skydiveErr := a.resolveMaclawLLMProfileFromConfig(maclawLLMProfileSkydive, cfg, loaded.Providers, loaded.Current)
	state.Skydive = profileSummaryFromResolved(a, maclawLLMProfileSkydive, skydiveFollows, skydive, skydiveErr)
	state.Skydive.SupportsVision = profileSupportsVisionForModel(providers, state.Skydive.ProviderID, state.Skydive.Model)
	if skydiveFollows {
		state.Skydive.ProviderID = profiles.Assistant.ProviderID
		state.Skydive.Configured = state.Assistant.Configured
		state.Skydive.SupportsVision = state.Assistant.SupportsVision
		state.Skydive.Health = state.Assistant.Health
		state.Skydive.CheckedAt = state.Assistant.CheckedAt
		state.Skydive.ReasonCode = state.Assistant.ReasonCode
	} else if state.Skydive.ProviderID == "" {
		state.Skydive.ProviderID = profiles.Skydive.ProviderID
	}
	mbotFollows := profiles.MBot == nil || profiles.MBot.InheritAssistant || !maclawLLMProfileAssigned(*profiles.MBot)
	mbot, mbotErr := a.resolveMaclawLLMProfileFromConfig(maclawLLMProfileMBot, cfg, loaded.Providers, loaded.Current)
	state.MBot = profileSummaryFromResolved(a, maclawLLMProfileMBot, mbotFollows, mbot, mbotErr)
	state.MBot.SupportsVision = profileSupportsVisionForModel(providers, state.MBot.ProviderID, state.MBot.Model)
	if mbotFollows {
		state.MBot.ProviderID = profiles.Assistant.ProviderID
		state.MBot.Configured = state.Assistant.Configured
		state.MBot.SupportsVision = state.Assistant.SupportsVision
		state.MBot.Health = state.Assistant.Health
		state.MBot.CheckedAt = state.Assistant.CheckedAt
		state.MBot.ReasonCode = state.Assistant.ReasonCode
	} else if state.MBot.ProviderID == "" {
		state.MBot.ProviderID = profiles.MBot.ProviderID
	}
	state.Cloud = maclawLLMCloudProfileSummary(cfg, *profiles, providers, cfg.MaclawLLMCurrentProvider)
	state.CloudChat = maclawLLMCloudKindSummary(cfg, *profiles, providers, cfg.MaclawLLMCurrentProvider, cloudAgentLLMKindChat, maclawLLMProfileCloudChat)
	state.CloudCoding = maclawLLMCloudKindSummary(cfg, *profiles, providers, cfg.MaclawLLMCurrentProvider, cloudAgentLLMKindCodingReview, maclawLLMProfileCloudCodingReview)
	state.CloudCodingImplement = maclawLLMCloudKindSummary(cfg, *profiles, providers, cfg.MaclawLLMCurrentProvider, cloudAgentLLMKindCodingImplement, maclawLLMProfileCloudCodingImplement)
	state.Foreground = a.maclawLLMRoleSummary(maclawLLMRoleForeground, profiles.Foreground, cfg, loaded.Providers, loaded.Current)
	state.Background = a.maclawLLMRoleSummary(maclawLLMRoleBackground, profiles.Background, cfg, loaded.Providers, loaded.Current)
	state.ComputerUse = a.maclawLLMRoleSummary(maclawLLMRoleComputerUse, profiles.ComputerUse, cfg, loaded.Providers, loaded.Current)
	state.Grounder = a.maclawLLMGrounderSummary(cfg, *profiles, loaded.Providers, loaded.Current)
	// The decision row is read back like every other role. Leaving it
	// empty made the settings panel show no decision model even when the
	// owner had pinned one (review 2026-12-13).
	state.Decision = a.maclawLLMRoleSummary(maclawLLMRoleDecision, profiles.Decision, cfg, loaded.Providers, loaded.Current)
	return state, nil
}

func applyAssistantProfileCompatibilityProjection(cfg *corelib.AppConfig, profiles corelib.MaclawLLMProfiles) error {
	return projectAssistantProfileCompatibility(cfg, profiles, true)
}

func projectAssistantProfileCompatibility(cfg *corelib.AppConfig, profiles corelib.MaclawLLMProfiles, overwriteProviderModel bool) error {
	provider, ok := resolveMaclawLLMProviderByID(cfg.MaclawLLMProviders, profiles.Assistant.ProviderID)
	if !ok {
		return fmt.Errorf("assistant references an unavailable provider")
	}
	for i := range cfg.MaclawLLMProviders {
		if cfg.MaclawLLMProviders[i].ID != provider.ID {
			continue
		}
		// Assignment saves project the assistant model onto the shared
		// provider.Model field for legacy readers. Provider management must
		// keep the ID that was just tested or edited, otherwise a custom
		// name is reverted to the assignment default and disappears from
		// the picker.
		if overwriteProviderModel {
			cfg.MaclawLLMProviders[i].Model = profiles.Assistant.Model
		}
		mergeProviderModelCatalog(&cfg.MaclawLLMProviders[i], profiles.Assistant.Model)
		provider = cfg.MaclawLLMProviders[i]
		break
	}
	cfg.MaclawLLMCurrentProvider = provider.Name
	cfg.MaclawLLMUrl = strings.TrimRight(strings.TrimSpace(provider.URL), "/")
	cfg.MaclawLLMKey = strings.TrimSpace(provider.Key)
	cfg.MaclawLLMModel = profiles.Assistant.Model
	cfg.MaclawLLMProtocol = provider.Protocol
	cfg.MaclawLLMContextLength = provider.ContextLength
	cfg.MaclawLLMTimeoutSec = provider.TimeoutSec
	return nil
}

func appendMissingModelIDs(existing, extras []string) []string {
	out := make([]string, 0, len(existing)+len(extras))
	seen := make(map[string]struct{}, cap(out))
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, value)
	}
	for _, value := range existing {
		add(value)
	}
	for _, value := range extras {
		add(value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isQoderLLMProvider(provider corelib.MaclawLLMProvider) bool {
	if _, ok := qoder.ProfileByName(provider.Name); ok {
		return true
	}
	return qoder.IsChatBaseURL(provider.URL)
}

func rewriteQoderName(value string) string {
	value = strings.TrimSpace(value)
	if label := qoder.CanonicalDisplayName(value); label != "" {
		return label
	}
	return value
}

func rewriteQoderNames(values []string) []string {
	if len(values) == 0 {
		return values
	}
	renamed := make([]string, 0, len(values))
	for _, value := range values {
		renamed = append(renamed, rewriteQoderName(value))
	}
	return appendMissingModelIDs(nil, renamed)
}

func rewriteQoderVision(rows []corelib.ModelVision) {
	for i := range rows {
		rows[i].Model = rewriteQoderName(rows[i].Model)
	}
}

// rewriteQoderAssignedModels replaces Qoder short keys with the catalog
// display names on the provider row and on every assignment that points at it.
func rewriteQoderAssignedModels(providers []corelib.MaclawLLMProvider, profiles *corelib.MaclawLLMProfiles) {
	qoderIDs := make(map[string]struct{})
	for i := range providers {
		if !isQoderLLMProvider(providers[i]) {
			continue
		}
		providers[i].Model = rewriteQoderName(providers[i].Model)
		providers[i].Models = rewriteQoderNames(providers[i].Models)
		providers[i].VisionModels = rewriteQoderNames(providers[i].VisionModels)
		providers[i].VisionTestedModels = rewriteQoderNames(providers[i].VisionTestedModels)
		rewriteQoderVision(providers[i].VisionByModel)
		if id := maclawLLMProviderIDForRead(providers[i]); id != "" {
			qoderIDs[id] = struct{}{}
		}
		if legacy := legacyMaclawLLMProviderID(providers[i].Name); legacy != "" {
			qoderIDs[legacy] = struct{}{}
		}
	}
	if profiles == nil || len(qoderIDs) == 0 {
		return
	}
	rewriteProfile := func(profile *corelib.MaclawLLMProfile) {
		if profile == nil {
			return
		}
		if _, ok := qoderIDs[strings.TrimSpace(profile.ProviderID)]; !ok {
			return
		}
		profile.Model = rewriteQoderName(profile.Model)
	}
	rewriteRole := func(role *corelib.MaclawLLMRoleAssignment) {
		if role == nil {
			return
		}
		if _, ok := qoderIDs[strings.TrimSpace(role.ProviderID)]; !ok {
			return
		}
		role.Model = rewriteQoderName(role.Model)
	}
	rewriteProfile(&profiles.Assistant)
	rewriteProfile(&profiles.Coding)
	rewriteProfile(&profiles.CodingImplement)
	rewriteProfile(&profiles.Caption)
	rewriteProfile(profiles.Bubao)
	rewriteProfile(&profiles.Horizon.Manager)
	rewriteProfile(&profiles.Horizon.Auditor)
	rewriteProfile(&profiles.Horizon.Executor)
	rewriteRole(&profiles.Foreground)
	rewriteRole(&profiles.Background)
	rewriteRole(&profiles.ComputerUse)
	rewriteRole(&profiles.Grounder)
	rewriteRole(&profiles.Decision)
}

func mergeProviderModelCatalog(provider *corelib.MaclawLLMProvider, extra ...string) {
	if provider == nil {
		return
	}
	merged := make([]string, 0, len(extra)+len(provider.Models)+1)
	seen := make(map[string]struct{}, cap(merged))
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		key := strings.ToLower(value)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		merged = append(merged, value)
	}
	for _, value := range extra {
		add(value)
	}
	for _, value := range provider.Models {
		add(value)
	}
	add(provider.Model)
	provider.Models = merged
}

func mergeProfileModelsIntoProviderCatalogs(providers []corelib.MaclawLLMProvider, profiles corelib.MaclawLLMProfiles) {
	add := func(providerID, model string) {
		providerID = strings.TrimSpace(providerID)
		model = strings.TrimSpace(model)
		if providerID == "" || model == "" {
			return
		}
		for i := range providers {
			if maclawLLMProviderIDForRead(providers[i]) != providerID &&
				corelib.MaclawLLMLegacyProviderID(providers[i].Name) != providerID {
				continue
			}
			mergeProviderModelCatalog(&providers[i], model)
			return
		}
	}
	add(profiles.Assistant.ProviderID, profiles.Assistant.Model)
	if !profiles.Coding.InheritAssistant {
		add(profiles.Coding.ProviderID, profiles.Coding.Model)
	}
	if maclawLLMProfileAssigned(profiles.CodingImplement) {
		add(profiles.CodingImplement.ProviderID, profiles.CodingImplement.Model)
	}
	if maclawLLMProfileAssigned(profiles.Caption) {
		add(profiles.Caption.ProviderID, profiles.Caption.Model)
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		add(profiles.Bubao.ProviderID, profiles.Bubao.Model)
	}
}

func (a *App) discoverMaclawLLMProviderModelIDs(provider corelib.MaclawLLMProvider) []string {
	if a == nil {
		return nil
	}
	if isACPLLMProvider(provider) {
		resolved := a.materializeMaclawLLMProvider(provider)
		cmd, args, cwd, err := resolveACPProviderSpec(resolved)
		if err != nil {
			return nil
		}
		var items []ProviderModelItem
		if isPiCLISpec(cmd, args) {
			items, err = listPiCLIModels(context.Background(), cmd, cwd)
		} else {
			items, err = listACPStdioModels(context.Background(), cmd, args, cwd)
		}
		if err != nil {
			log.Printf("[LLM] discover ACP/CLI models failed provider=%q: %v", provider.Name, err)
			return nil
		}
		ids := make([]string, 0, len(items))
		for _, item := range items {
			if id := strings.TrimSpace(item.ID); id != "" {
				ids = append(ids, id)
			}
		}
		return ids
	}
	resolved := a.materializeMaclawLLMProvider(provider)
	if strings.TrimSpace(resolved.URL) == "" {
		return nil
	}
	items, err := a.fetchProviderModels(resolved.URL, resolved.Key, resolved.Protocol, resolved.UserAgent(), provider.Name, true)
	if err != nil {
		log.Printf("[LLM] discover provider models failed provider=%q: %v", provider.Name, err)
		return nil
	}
	ids := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		key := strings.ToLower(id)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func containsStringFold(values []string, value string) bool {
	for _, candidate := range values {
		if strings.EqualFold(strings.TrimSpace(candidate), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

// SaveMaclawLLMProfiles persists the assistant, coding, and caption assignments atomically. The
// caller must provide the revision returned by GetMaclawLLMProfilePanelState;
// a stale draft is rejected rather than overwriting a newer settings change.
// It is deliberately separate from SaveMaclawLLMProviders so a coding-only
// change cannot clear the assistant's MoA session state or overwrite shared
// fields.
func uniqueAssignedProfileModels(profiles corelib.MaclawLLMProfiles) []assignedProfileModel {
	seen := make(map[string]struct{})
	var out []assignedProfileModel
	add := func(profile, providerID, model string) {
		providerID = strings.TrimSpace(providerID)
		model = strings.TrimSpace(model)
		if providerID == "" || model == "" {
			return
		}
		key := providerID + "\x00" + strings.ToLower(model)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, assignedProfileModel{profile: profile, providerID: providerID, model: model})
	}
	add(maclawLLMProfileAssistant, profiles.Assistant.ProviderID, profiles.Assistant.Model)
	if !profiles.Coding.InheritAssistant {
		add(maclawLLMProfileCoding, profiles.Coding.ProviderID, profiles.Coding.Model)
	}
	// The coding (implement) model is the primary programming pick, so its
	// untested vision capability must be resolved on save like any pin.
	if maclawLLMProfileAssigned(profiles.CodingImplement) {
		add(maclawLLMProfileCoding, profiles.CodingImplement.ProviderID, profiles.CodingImplement.Model)
	}
	if maclawLLMProfileAssigned(profiles.Caption) {
		add(maclawLLMProfileCaption, profiles.Caption.ProviderID, profiles.Caption.Model)
	}
	if profiles.Bubao != nil && maclawLLMProfileAssigned(*profiles.Bubao) {
		add("bubao", profiles.Bubao.ProviderID, profiles.Bubao.Model)
	}
	for _, row := range []struct {
		profile string
		assign  *corelib.MaclawLLMProfile
	}{
		{"cloud", profiles.Cloud},
		{"cloud chat", profiles.CloudChat},
		{"cloud coding review", profiles.CloudCodingReview},
		{"cloud coding implement", profiles.CloudCodingImplement},
	} {
		if row.assign != nil && !row.assign.InheritAssistant && maclawLLMProfileAssigned(*row.assign) {
			add(row.profile, row.assign.ProviderID, row.assign.Model)
		}
	}
	return out
}

type assignedProfileModel struct {
	profile    string
	providerID string
	model      string
}

type assignedModelVisionProbe struct {
	providerID string
	model      string
	supported  bool
}

func (a *App) probeUntestedAssignedProfileModels(profiles corelib.MaclawLLMProfiles, providers []corelib.MaclawLLMProvider) ([]assignedModelVisionProbe, error) {
	var outcomes []assignedModelVisionProbe
	for _, item := range uniqueAssignedProfileModels(profiles) {
		provider, ok := resolveMaclawLLMProviderByID(providers, item.providerID)
		if !ok || provider.IsHubService || !provider.ConnectionTestPassed {
			continue
		}
		if providerVisionTestStatus(provider, item.model) != "untested" {
			continue
		}
		// Moving the stored former default to grok-4.7 is not a new model the
		// user picked. A live vision probe would block that save when the
		// account cannot be reached.
		if xaiManagedDefaultMigration(provider, item.model) {
			continue
		}
		resolved := a.materializeMaclawLLMProvider(provider)
		resolved.Model = item.model
		resolved.ContextLength, resolved.MaxOutputTokens = provider.EffectiveLimitsForModel(item.model)
		resolved.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, item.model)
		result, err := a.TestMaclawLLM(resolved)
		if err != nil {
			return nil, fmt.Errorf("%s model %q failed its assignment test: %w", item.profile, item.model, err)
		}
		if result.VisionProbeStatus == string(visionProbeInconclusive) {
			continue
		}
		outcomes = append(outcomes, assignedModelVisionProbe{
			providerID: item.providerID,
			model:      item.model,
			supported:  result.SupportsVision,
		})
		markMaclawLLMProviderVisionTested(&provider, item.model, result.SupportsVision)
		for i := range providers {
			if maclawLLMProviderIDForRead(providers[i]) == maclawLLMProviderIDForRead(provider) {
				providers[i] = provider
				break
			}
		}
	}
	return outcomes, nil
}

func applyAssignedModelVisionProbes(providers []corelib.MaclawLLMProvider, outcomes []assignedModelVisionProbe) {
	for _, outcome := range outcomes {
		for i := range providers {
			if maclawLLMProviderIDForRead(providers[i]) != outcome.providerID &&
				corelib.MaclawLLMLegacyProviderID(providers[i].Name) != outcome.providerID {
				continue
			}
			markMaclawLLMProviderVisionTested(&providers[i], outcome.model, outcome.supported)
			break
		}
	}
}

func (a *App) SaveMaclawLLMProfiles(profiles corelib.MaclawLLMProfiles, revision string) error {
	profiles.Version = maclawLLMProfilesVersion
	profiles.Assistant.ProviderID = strings.TrimSpace(profiles.Assistant.ProviderID)
	profiles.Assistant.Model = strings.TrimSpace(profiles.Assistant.Model)
	profiles.Coding.ProviderID = strings.TrimSpace(profiles.Coding.ProviderID)
	profiles.Coding.Model = strings.TrimSpace(profiles.Coding.Model)
	profiles.CodingImplement.ProviderID = strings.TrimSpace(profiles.CodingImplement.ProviderID)
	profiles.CodingImplement.Model = strings.TrimSpace(profiles.CodingImplement.Model)
	profiles.CodingImplement.InheritAssistant = false
	profiles.Caption.ProviderID = strings.TrimSpace(profiles.Caption.ProviderID)
	profiles.Caption.Model = strings.TrimSpace(profiles.Caption.Model)
	profiles.Caption.InheritAssistant = false
	// Cloud rows keep their InheritAssistant as authored: unlike caption they
	// have a real follow state, and nil stays nil (the follow-chain default).
	// The legacy single row folded into cloud_chat on read; a save drops it so
	// the per-kind rows are the only persisted form.
	for _, row := range []*corelib.MaclawLLMProfile{
		profiles.Cloud, profiles.CloudChat, profiles.CloudCodingReview, profiles.CloudCodingImplement,
	} {
		if row != nil {
			row.ProviderID = strings.TrimSpace(row.ProviderID)
			row.Model = strings.TrimSpace(row.Model)
		}
	}
	profiles.Cloud = nil
	// Skydive has no official pin: nil is the canonical follow form, so every
	// row without a complete non-inherit pair collapses back to it on save.
	if profiles.Skydive != nil {
		profiles.Skydive.ProviderID = strings.TrimSpace(profiles.Skydive.ProviderID)
		profiles.Skydive.Model = strings.TrimSpace(profiles.Skydive.Model)
		if profiles.Skydive.InheritAssistant || profiles.Skydive.ProviderID == "" || profiles.Skydive.Model == "" {
			profiles.Skydive = nil
		}
	}
	if profiles.MBot != nil {
		profiles.MBot.ProviderID = strings.TrimSpace(profiles.MBot.ProviderID)
		profiles.MBot.Model = strings.TrimSpace(profiles.MBot.Model)
		if profiles.MBot.InheritAssistant || profiles.MBot.ProviderID == "" || profiles.MBot.Model == "" {
			profiles.MBot = nil
		}
	}
	normalizeMaclawLLMRoleAssignment(&profiles.Foreground)
	normalizeMaclawLLMRoleAssignment(&profiles.Background)
	normalizeMaclawLLMRoleAssignment(&profiles.ComputerUse)
	normalizeMaclawLLMRoleAssignment(&profiles.Grounder)
	revision = strings.TrimSpace(revision)
	if revision == "" {
		return fmt.Errorf("LLM profile revision is required")
	}

	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}
	previewProviders := cfg.MaclawLLMProviders
	if len(previewProviders) == 0 {
		previewProviders = defaultMaclawLLMProviders()
	}
	previewProviders = ensureMaclawLLMProviderIDs(normalizeMaclawLLMProviders(previewProviders), cfg.MaclawLLMProviders)
	remapLegacyProfileProviderIDs(&profiles, cfg.MaclawLLMProviders, previewProviders)
	remapLegacyZhipuCodingProfileModels(&profiles, previewProviders)
	remapOpenCodeProfileModels(&profiles, previewProviders)
	profiles.Bubao = normalizeBubaoProfile(profiles.Bubao, previewProviders)
	visionOutcomes, err := a.probeUntestedAssignedProfileModels(profiles, previewProviders)
	if err != nil {
		return err
	}

	assistantChanged := false
	var validationErr error
	var stale bool
	var previousCloudFingerprint, nextCloudFingerprint cloudAgentLLMDefaultFingerprint
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		if revision != maclawLLMProfileRevision(*cfg) {
			stale = true
			return false
		}
		providers := cfg.MaclawLLMProviders
		if len(providers) == 0 {
			providers = defaultMaclawLLMProviders()
		}
		beforeIDs := append([]corelib.MaclawLLMProvider(nil), providers...)
		providers = ensureMaclawLLMProviderIDs(normalizeMaclawLLMProviders(providers), cfg.MaclawLLMProviders)
		remapLegacyProfileProviderIDs(&profiles, beforeIDs, providers)
		remapLegacyZhipuCodingProfileModels(&profiles, providers)
		remapOpenCodeProfileModels(&profiles, providers)
		profiles.Bubao = normalizeBubaoProfile(profiles.Bubao, providers)
		if err := validateMaclawLLMProfiles(profiles, providers); err != nil {
			validationErr = err
			return false
		}
		previous, previousErr := effectiveMaclawLLMProfiles(*cfg, providers, cfg.MaclawLLMCurrentProvider)
		if previousErr != nil {
			validationErr = previousErr
			return false
		}
		if err := validateMaclawLLMProfileAssignments(profiles, *previous, providers, cfg.MaclawLLMCurrentProvider, a); err != nil {
			validationErr = err
			return false
		}
		// The 云端 Agent default is live under follow-assistant, so the
		// fingerprint resolves through the assistant selection on both sides;
		// a changed fingerprint is what re-applies the default to existing
		// instances after the commit. The next view swaps the incoming
		// profiles into the real config so the legacy cloud keys still seed a
		// nil Cloud row exactly like the saved state would.
		previousCloudFingerprint = computeCloudAgentLLMDefaultFingerprint(*cfg, providers, cfg.MaclawLLMCurrentProvider)
		nextCfg := *cfg
		nextCfg.MaclawLLMProfiles = &profiles
		nextCloudFingerprint = computeCloudAgentLLMDefaultFingerprint(nextCfg, providers, cfg.MaclawLLMCurrentProvider)
		applyAssignedModelVisionProbes(providers, visionOutcomes)
		assistantChanged = previous == nil || !sameMaclawLLMProfileProviderID(previous.Assistant.ProviderID, profiles.Assistant.ProviderID, providers) || previous.Assistant.Model != profiles.Assistant.Model
		cfg.MaclawLLMProviders = append([]corelib.MaclawLLMProvider(nil), providers...)
		cfg.MaclawLLMProfiles = &profiles
		if err := applyAssistantProfileCompatibilityProjection(cfg, profiles); err != nil {
			validationErr = err
			return false
		}
		// Projection copies the assistant model onto the provider row. A saved
		// choice of grok-4.6 would otherwise match the stored default and be
		// migrated again on the next read. Move the stored default forward.
		advanceStoredXAIDefault(cfg.MaclawLLMProviders)
		return true
	})
	if err != nil {
		return err
	}
	if stale {
		return fmt.Errorf("LLM profile settings changed elsewhere; refresh and try again")
	}
	if validationErr != nil {
		return validationErr
	}
	if !changed {
		return nil
	}
	a.invalidateMaclawLLMProfileHealth()
	if previousCloudFingerprint != nextCloudFingerprint {
		go applyCloudAgentLLMDefaultAfterProfilesChangeFn(a)
	}
	if assistantChanged {
		a.clearMoAStickyForAllUsers()
		if a.ctx != nil {
			a.emitEvent("moa-session-changed", nil)
		}
	}
	if a.ctx != nil {
		a.emitEvent("llm-profiles-changed", map[string]string{"changed": "profiles"})
		a.emitEvent("llm-token-usage-changed", "profiles")
	}
	a.refreshMemoryEvolutionLLM()
	go a.notifyHubLLMConfigChanged()
	return nil
}

// QuickSaveMaclawLLMProfile updates exactly one independently effective
// profile. It deliberately delegates to the same CAS-backed full save used by
// the settings form, so quick pickers cannot bypass validation or accidentally
// write a coding choice into the legacy assistant projection. The returned
// panel state is the authoritative post-save snapshot for a menu to render.
func (a *App) QuickSaveMaclawLLMProfile(profile, providerID, model, revision string) (MaclawLLMProfilePanelState, error) {
	profile = strings.TrimSpace(profile)
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if profile != maclawLLMProfileAssistant && profile != maclawLLMProfileCoding && profile != maclawLLMProfileCaption {
		return MaclawLLMProfilePanelState{}, fmt.Errorf("unknown LLM profile %q", profile)
	}
	if providerID == "" || model == "" {
		return MaclawLLMProfilePanelState{}, fmt.Errorf("provider and model are required")
	}

	state, err := a.GetMaclawLLMProfilePanelState()
	if err != nil {
		return MaclawLLMProfilePanelState{}, err
	}
	if strings.TrimSpace(revision) != state.Revision {
		return MaclawLLMProfilePanelState{}, fmt.Errorf("LLM profile settings changed elsewhere; refresh and try again")
	}
	profiles := state.Profiles
	switch profile {
	case maclawLLMProfileAssistant:
		profiles.Assistant.ProviderID = providerID
		profiles.Assistant.Model = model
	case maclawLLMProfileCoding:
		if !maclawLLMProfileAssigned(profiles.CodingImplement) {
			return MaclawLLMProfilePanelState{}, fmt.Errorf("coding profile follows assistant; change it in LLM settings")
		}
		// A quick coding switch latches a following review row: the review
		// model is pinned at the pair it was already resolving to (the
		// outgoing coding pair), so switching the coding model never moves
		// the review model with it. The assignment panel's follow checkbox
		// re-enables the follow. A review row that is already pinned stays
		// untouched. The latch needs a complete outgoing pair — every stored
		// state already guarantees one, but maclawLLMProfileAssigned is an
		// either-side check, so spell both sides out.
		if profiles.Coding.InheritAssistant &&
			strings.TrimSpace(profiles.CodingImplement.ProviderID) != "" &&
			strings.TrimSpace(profiles.CodingImplement.Model) != "" {
			profiles.Coding = corelib.MaclawLLMProfile{
				ProviderID: profiles.CodingImplement.ProviderID,
				Model:      profiles.CodingImplement.Model,
			}
		}
		profiles.CodingImplement.ProviderID = providerID
		profiles.CodingImplement.Model = model
		profiles.CodingImplement.InheritAssistant = false
	case maclawLLMProfileCaption:
		profiles.Caption.ProviderID = providerID
		profiles.Caption.Model = model
		profiles.Caption.InheritAssistant = false
	}
	if err := a.SaveMaclawLLMProfiles(profiles, state.Revision); err != nil {
		return MaclawLLMProfilePanelState{}, err
	}
	return a.GetMaclawLLMProfilePanelState()
}

// TestMaclawLLMProfile tests an effective profile selection without persisting
// the assignment. The explicit test always repeats the text call and the image
// probe, so a corrected model capability replaces an earlier result. A
// conclusive image result is recorded on the provider.
func (a *App) TestMaclawLLMProfile(profile, providerID, model string) (MaclawLLMProfileProbeResult, error) {
	profile = strings.ToLower(strings.TrimSpace(profile))
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if profile != maclawLLMProfileAssistant && profile != maclawLLMProfileCoding && profile != maclawLLMProfileCaption {
		return MaclawLLMProfileProbeResult{}, fmt.Errorf("unknown LLM profile %q", profile)
	}
	result := MaclawLLMProfileProbeResult{Profile: profile, ProviderID: providerID, Model: model}
	if providerID == "" || model == "" {
		result.Health = "invalid"
		result.ReasonCode = "invalid_configuration"
		return result, nil
	}
	providerState := a.GetMaclawLLMProviders()
	provider, found := resolveMaclawLLMProviderByID(providerState.Providers, providerID)
	if !found || strings.TrimSpace(provider.URL) == "" {
		result.Health = "invalid"
		result.ReasonCode = "invalid_configuration"
		return result, nil
	}
	model = constrainOpenCodeModel(provider, corelib.MigrateZhipuCodingModel(provider.Name, model))
	result.Model = model
	// Build from the caller's selection rather than the persisted profile: this
	// diagnostic must be usable before the user clicks Save.
	resolved := a.materializeMaclawLLMProvider(provider)
	resolved.Model = model
	resolved.ContextLength, resolved.MaxOutputTokens = provider.EffectiveLimitsForModel(model)
	resolved.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, model)
	resolved.Profile = profile
	resolved.RouteSource = "base"
	var status MaclawLLMStatus
	if err := a.ensureOAuthTokenForProvider(resolved.ProviderID); err != nil {
		status = MaclawLLMStatus{Configured: true, Error: err.Error()}
	} else if err := a.ensureCodeGenTokenForProvider(resolved.ProviderID); err != nil {
		status = MaclawLLMStatus{Configured: true, Error: err.Error()}
	} else {
		// materialize again after a possible token refresh, keeping the draft
		// model independent from the provider's legacy default model.
		if refreshedProvider, refreshedFound := resolveMaclawLLMProviderByID(a.GetMaclawLLMProviders().Providers, providerID); refreshedFound {
			provider = refreshedProvider
			resolved = a.materializeMaclawLLMProvider(provider)
			resolved.Model = model
			resolved.ContextLength, resolved.MaxOutputTokens = provider.EffectiveLimitsForModel(model)
			resolved.SupportsVision = corelib.ProviderSupportsVisionForModel(provider, model)
			resolved.Profile = profile
			resolved.RouteSource = "base"
		}
		status = a.probeAssignedProfileSelection(&result, provider, resolved)
	}
	health := maclawLLMProfileHealthFromPing(status)
	result.Health = health.Health
	result.CheckedAt = health.CheckedAt
	result.ReasonCode = health.ReasonCode
	return result, nil
}

func (a *App) probeAssignedProfileSelection(result *MaclawLLMProfileProbeResult, provider corelib.MaclawLLMProvider, resolved corelib.MaclawLLMConfig) MaclawLLMStatus {
	if result == nil {
		return MaclawLLMStatus{Configured: true, Error: "invalid_configuration"}
	}
	visionStatus := providerVisionTestStatus(provider, result.Model)
	if provider.IsHubService {
		result.VisionProbeStatus = visionStatus
		result.SupportsVision = visionStatus == "supported"
		return a.pingResolvedMaclawLLMConfigWithAuthStatus(resolved, true)
	}
	testResult, err := a.TestMaclawLLM(resolved)
	if err != nil {
		return MaclawLLMStatus{Configured: true, Error: err.Error()}
	}
	result.SupportsVision = testResult.SupportsVision
	result.VisionProbeStatus = testResult.VisionProbeStatus
	if testResult.VisionProbeStatus != string(visionProbeInconclusive) {
		if err := a.saveVisionProbeResult(maclawLLMProviderIDForRead(provider), provider.Name, result.Model, testResult.SupportsVision); err != nil {
			log.Printf("[LLM] persist assignment vision probe failed provider=%s model=%s: %v", provider.Name, result.Model, err)
			result.VisionPersistFailed = true
		}
	}
	return MaclawLLMStatus{Online: true, Configured: true}
}

// isMaclawLLMConfigured returns true if the current MaClaw LLM selection
// resolves to a usable URL and model.
func (a *App) isMaclawLLMConfigured() bool {
	cfg := a.GetMaclawLLMConfig()
	return strings.TrimSpace(cfg.URL) != "" && strings.TrimSpace(cfg.Model) != ""
}

// SetMaclawLLMCurrentModel updates the legacy single-provider model
// selection. Dual-profile configurations must use QuickSaveMaclawLLMProfile
// or SaveMaclawLLMProfiles so the assistant and coding selections stay
// revision-protected and independently scoped.
func (a *App) SetMaclawLLMCurrentModel(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return fmt.Errorf("model is required")
	}
	profilesManaged := false
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		if cfg.MaclawLLMProfiles != nil {
			profilesManaged = true
			return false
		}
		currentRaw := strings.TrimSpace(cfg.MaclawLLMCurrentProvider)
		currentCanon := canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(currentRaw))
		for i := range cfg.MaclawLLMProviders {
			pName := strings.TrimSpace(cfg.MaclawLLMProviders[i].Name)
			pCanon := canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(pName))
			if !corelib.MaclawLLMProviderNameEqual(pName, currentRaw) && (currentCanon == "" || pCanon != currentCanon) {
				continue
			}
			model = constrainOpenCodeModel(cfg.MaclawLLMProviders[i], corelib.MigrateZhipuCodingModel(pName, model))
			cfg.MaclawLLMProviders[i].Model = model
			has := false
			for _, m := range cfg.MaclawLLMProviders[i].Models {
				if strings.TrimSpace(m) == model {
					has = true
					break
				}
			}
			if !has {
				cfg.MaclawLLMProviders[i].Models = append(cfg.MaclawLLMProviders[i].Models, model)
			}
			break
		}
		// Always keep the legacy flat field aligned (used by some status paths).
		cfg.MaclawLLMModel = corelib.MigrateZhipuCodingModel(currentRaw, model)
		return true
	})
	if err != nil {
		return err
	}
	if profilesManaged {
		return fmt.Errorf("LLM profiles are enabled; update the assistant profile through model assignments")
	}
	if !changed {
		return nil
	}
	if a.ctx != nil {
		a.emitEvent("llm-token-usage-changed", model)
	}
	a.refreshMemoryEvolutionLLM()
	return nil
}

// isProMode returns true if the UI is in "pro" mode (full coding tools).
// In lite/simple mode, coding session tools are not available because the
// user has not configured coding LLM providers.
func (a *App) isProMode() bool {
	cfg, err := a.LoadConfig()
	if err != nil {
		return true
	}
	return normalizeUIModeKind(cfg.UIMode).IsProDefault()
}

// SaveMaclawLLMConfig persists a legacy, single-provider MaClaw LLM
// configuration. It is intentionally unavailable after migration to model
// profiles: raw flat-field writes could otherwise disagree with the effective
// assistant profile and silently leave the coding profile stale.
func (a *App) SaveMaclawLLMConfig(llm corelib.MaclawLLMConfig) error {
	profilesManaged := false
	changed, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		if cfg.MaclawLLMProfiles != nil {
			profilesManaged = true
			return false
		}
		cfg.MaclawLLMUrl = strings.TrimRight(strings.TrimSpace(llm.URL), "/")
		cfg.MaclawLLMKey = strings.TrimSpace(llm.Key)
		cfg.MaclawLLMModel = corelib.MigrateZhipuCodingModel(cfg.MaclawLLMCurrentProvider, strings.TrimSpace(llm.Model))
		cfg.MaclawLLMProtocol = llm.Protocol
		cfg.MaclawLLMContextLength = llm.ContextLength
		cfg.MaclawLLMTimeoutSec = normalizeLLMTimeoutSec(llm.TimeoutSec)
		return true
	})
	if err != nil {
		return err
	}
	if profilesManaged {
		return fmt.Errorf("LLM profiles are enabled; manage providers and model assignments separately")
	}
	if !changed {
		return nil
	}
	a.refreshMemoryEvolutionLLM()
	a.notifyHubLLMConfigChanged()
	return nil
}

// beginOAuthFlow makes browser OAuth single-flight. Starting a new provider
// login cancels the prior one, and the generation guard prevents an older flow
// from clearing the newer flow's cancellation handle or persisting a late token.
// The returned claim function atomically establishes that a completed flow owns
// its result before configuration is written. The commit callback runs while the
// flow lock is held, so a newly started login cannot cause an already accepted
// result to overwrite that newer provider configuration out of order.
func (a *App) beginOAuthFlow(timeout time.Duration) (context.Context, func(), func(func() error) error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	a.oauthMu.Lock()
	if a.oauthCancel != nil {
		a.oauthCancel()
	}
	a.oauthGeneration++
	generation := a.oauthGeneration
	a.oauthCancel = cancel
	a.oauthMu.Unlock()

	finish := func() {
		cancel()
		a.oauthMu.Lock()
		if a.oauthGeneration == generation {
			a.oauthCancel = nil
		}
		a.oauthMu.Unlock()
	}
	claimResult := func(commit func() error) error {
		a.oauthMu.Lock()
		defer a.oauthMu.Unlock()
		if a.oauthGeneration != generation || a.oauthCancel == nil || ctx.Err() != nil {
			return fmt.Errorf("OAuth 登录已取消或被新的登录请求替代")
		}
		// A successful claim is the linearization point: a later cancel applies
		// only to a subsequent OAuth flow, never to an already accepted token.
		a.oauthCancel = nil
		if commit == nil {
			return nil
		}
		return commit()
	}
	return ctx, finish, claimResult
}

// cancelOAuthFlow cancels the active browser OAuth flow, if any.
func (a *App) cancelOAuthFlow() {
	a.oauthMu.Lock()
	a.oauthGeneration++
	if a.oauthCancel != nil {
		a.oauthCancel()
		a.oauthCancel = nil
	}
	a.oauthMu.Unlock()
}

// StartOpenAIOAuth starts the OpenAI OAuth PKCE flow. On success, it updates
// the OpenAI provider config with the obtained tokens and persists the change.
// The flow can be cancelled via CancelOpenAIOAuth.
func (a *App) StartOpenAIOAuth() (string, error) {
	ctx, finish, claimResult := a.beginOAuthFlow(300 * time.Second)
	defer finish()

	cfg := oauth.DefaultConfig()
	result, err := oauth.RunOAuthFlowCtx(ctx, cfg)
	if err != nil {
		return "", fmt.Errorf("OAuth 登录失败: %w", err)
	}
	if err := claimResult(func() error {
		// Update the OpenAI provider with the obtained tokens and sync config.
		data := a.GetMaclawLLMProviders()
		defaults := defaultMaclawLLMProviders()
		var defaultOpenAI *corelib.MaclawLLMProvider
		for i := range defaults {
			if defaults[i].Name == "OpenAI" && normalizeMaclawLLMAuthTypeKind(defaults[i].AuthType).IsOAuth() {
				defaultOpenAI = &defaults[i]
				break
			}
		}
		for i, p := range data.Providers {
			if p.Name == "OpenAI" && normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
				data.Providers[i] = oauth.ApplyTokenResult(p, result)
				// Sync URL, Model, WireAPI to latest defaults so stale config doesn't linger.
				if defaultOpenAI != nil {
					data.Providers[i].URL = defaultOpenAI.URL
					data.Providers[i].Model = defaultOpenAI.Model
					data.Providers[i].WireAPI = defaultOpenAI.WireAPI
				}
				// A refreshed OAuth credential changes the tested connection. The
				// post-login probe below restores this only after a real request
				// succeeds, so a failed refresh cannot leave a stale eligible entry.
				data.Providers[i].ConnectionTestPassed = false
				if err := a.SaveMaclawLLMProviders(data.Providers, "OpenAI"); err != nil {
					return fmt.Errorf("保存 OAuth 配置失败: %w", err)
				}
				// Also save to independent credential store (Pi-aligned).
				a.saveOAuthResultToStore("OpenAI", result)
				return nil
			}
		}
		return fmt.Errorf("未找到 OpenAI provider")
	}); err != nil {
		return "", err
	}
	return a.oauthLoginSuccessMessage("OpenAI", "OpenAI OAuth 登录成功")
}

// StartXAIOAuth signs in with xAI's device grant. The browser only shows the
// approval page; this process polls until the user allows it. A deployment
// without that endpoint falls back to the loopback authorization-code flow.
func (a *App) StartXAIOAuth() (string, error) {
	if cfg, err := a.LoadConfig(); err == nil {
		oauth.ApplyProxyFromAppConfig(cfg)
	}
	ctx, finish, claimResult := a.beginOAuthFlow(15 * time.Minute)
	// Device grant: the browser only talks to accounts.x.ai, and MaClaw polls
	// until the user approves. That finishes without a loopback fetch, which
	// Chrome often blocks from the accounts page.
	result, err := oauth.RunXAIDeviceFlowCtx(ctx)
	if errors.Is(err, oauth.ErrXAIDeviceFlowUnavailable) {
		log.Printf("[OAuth] xAI device login is unavailable, using the browser callback")
		result, err = oauth.RunXAIOAuthFlowCtx(ctx)
	}
	if err != nil {
		finish()
		return "", fmt.Errorf("xAI OAuth 登录失败: %w", err)
	}
	defer finish()
	if err := claimResult(func() error {
		data := a.GetMaclawLLMProviders()
		defaults := defaultMaclawLLMProviders()
		var defaultXAI *corelib.MaclawLLMProvider
		for i := range defaults {
			if defaults[i].Name == "xAI-Grok" {
				defaultXAI = &defaults[i]
				break
			}
		}
		for i, p := range data.Providers {
			if p.Name != "xAI-Grok" || !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
				continue
			}
			data.Providers[i] = oauth.ReplaceLoginCredential(p, result)
			if defaultXAI != nil {
				data.Providers[i].URL = defaultXAI.URL
				data.Providers[i].Model = defaultXAI.Model
				data.Providers[i].Protocol = defaultXAI.Protocol
				data.Providers[i].AuthType = defaultXAI.AuthType
				data.Providers[i].WireAPI = defaultXAI.WireAPI
				data.Providers[i].ContextLength = defaultXAI.ContextLength
			}
			// This token/default refresh requires a fresh post-login probe.
			data.Providers[i].ConnectionTestPassed = false
			if err := a.SaveMaclawLLMProviders(data.Providers, "xAI-Grok"); err != nil {
				return fmt.Errorf("保存 xAI OAuth 配置失败: %w", err)
			}
			a.saveOAuthResultToStore("xAI-Grok", result)
			return nil
		}
		return fmt.Errorf("未找到 xAI-Grok provider")
	}); err != nil {
		return "", err
	}
	return a.oauthLoginSuccessMessage("xAI-Grok", "xAI-Grok OAuth 登录成功")
}

// oauthLoginSuccessMessage verifies that the newly saved OAuth credentials can
// actually call the configured model, then records whether image input works.
// Authentication remains successful even when the best-effort capability check
// fails: the user can retry it later from the LLM settings panel.
func (a *App) oauthLoginSuccessMessage(providerName, successMessage string) (string, error) {
	result, err := a.testAndSaveOAuthProviderCapability(providerName)
	if err != nil {
		log.Printf("[OAuth] provider=%s post-login model/vision check failed: %v", providerName, err)
		// A failed probe must not keep an older verified flag. Save treats
		// matching OAuth endpoints as the same connection and would otherwise
		// restore that flag.
		a.markOAuthProviderConnectionUnverified(providerName)
		return successMessage + "；模型连通性和图片能力检测失败，请在设置中重试", nil
	}

	if result.SupportsVision {
		return successMessage + "；模型测试通过，图片理解：支持", nil
	}
	if result.VisionProbeStatus == string(visionProbeInconclusive) {
		return successMessage + "；模型测试通过，图片能力未确认，请在设置中重试", nil
	}
	return successMessage + "；模型测试通过，图片理解：不支持", nil
}

func (a *App) markOAuthProviderConnectionUnverified(providerName string) {
	providerName = strings.TrimSpace(providerName)
	if a == nil || providerName == "" {
		return
	}
	if _, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		changed := false
		for i := range cfg.MaclawLLMProviders {
			if !strings.EqualFold(strings.TrimSpace(cfg.MaclawLLMProviders[i].Name), providerName) {
				continue
			}
			if !cfg.MaclawLLMProviders[i].ConnectionTestPassed {
				continue
			}
			cfg.MaclawLLMProviders[i].ConnectionTestPassed = false
			changed = true
		}
		return changed
	}); err != nil {
		log.Printf("[OAuth] provider=%s clear connection test failed: %v", providerName, err)
	}
}

// testAndSaveOAuthProviderCapability runs the normal text and image probe with
// the provider's persisted OAuth credentials. It deliberately uses a named
// provider rather than the current selection so switching tabs during login
// cannot store the result on another provider.
func (a *App) testAndSaveOAuthProviderCapability(providerName string) (corelib.MaclawLLMTestResult, error) {
	llmCfg, err := a.MaterializeProviderByName(providerName)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("load OAuth provider %q: %w", providerName, err)
	}
	result, err := a.TestMaclawLLM(llmCfg)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	if err := a.markMaclawLLMProviderConnectionTestPassed(providerName, llmCfg); err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	if result.VisionProbeStatus != string(visionProbeInconclusive) {
		if err := a.saveVisionProbeResultForProvider(providerName, llmCfg.Model, result.SupportsVision); err != nil {
			return corelib.MaclawLLMTestResult{}, err
		}
	}
	return result, nil
}

// ProbeMaclawLLMProviderModel tests one catalog model on a saved provider.
// Share-dialog probes use this so a row such as "default-model" is the model
// under test. The provider's saved model and the rest of the provider list
// stay unchanged: Test & Save would persist the probed model and replace the
// list with whatever slice the caller passed.
func (a *App) ProbeMaclawLLMProviderModel(providerName, model string) (corelib.MaclawLLMTestResult, error) {
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	if providerName == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("provider name is required")
	}
	if model == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("model name is not configured")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("load config: %w", err)
	}
	var provider corelib.MaclawLLMProvider
	found := false
	for _, candidate := range cfg.MaclawLLMProviders {
		if strings.EqualFold(strings.TrimSpace(candidate.Name), providerName) {
			provider = candidate
			found = true
			break
		}
	}
	if !found {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("provider %q not found", providerName)
	}
	prepared, _, err := a.prepareManagedAuthForConnectionTest(provider, maclawLLMProviderIDForRead(provider))
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	tested := a.materializeMaclawLLMProvider(prepared)
	tested.Model = model
	tested.SupportsVision = corelib.ProviderSupportsVisionForModel(prepared, model)
	return a.TestMaclawLLM(tested)
}

// TestAndSaveMaclawLLMProviders is the authoritative provider-management
// workflow. It tests the exact candidate configuration, then persists it only
// if no connection-relevant provider data changed while the request was in
// flight. The backend, rather than a frontend boolean, is the sole authority
// that can make a provider eligible for model assignment.
func (a *App) TestAndSaveMaclawLLMProviders(providers []corelib.MaclawLLMProvider, current, providerName string) (corelib.MaclawLLMTestResult, error) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("provider name is required")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("load config: %w", err)
	}
	providers = normalizeMaclawLLMProviders(providers)
	for i := range providers {
		providers[i] = markHubServiceProvider(normalizeMaclawLLMProvider(providers[i]))
		providers[i] = corelib.NormalizeCodeGenSSOProvider(providers[i])
	}
	providers = preserveManagedAuthSecrets(providers, cfg.MaclawLLMProviders)
	providers = ensureMaclawLLMProviderIDs(providers, cfg.MaclawLLMProviders)

	providerIndex := -1
	for i := range providers {
		if strings.EqualFold(strings.TrimSpace(providers[i].Name), providerName) {
			if providerIndex >= 0 {
				return corelib.MaclawLLMTestResult{}, fmt.Errorf("provider name %q is ambiguous; choose or create a uniquely named provider", providerName)
			}
			providerIndex = i
		}
	}
	if providerIndex < 0 {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("provider %q not found", providerName)
	}

	providerID := maclawLLMProviderIDForRead(providers[providerIndex])
	refreshID := persistedMaclawLLMProviderReadID(cfg.MaclawLLMProviders, providerName, providerID)
	prepared, configChanged, err := a.prepareManagedAuthForConnectionTest(providers[providerIndex], refreshID)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	providers[providerIndex] = prepared
	if configChanged {
		// Legacy no-store OAuth/SSO refresh may dual-write config.json.
		// Adopt that write only when the revision actually changed; a no-op
		// refresh must not pick up a concurrent provider edit.
		after, loadErr := a.LoadConfig()
		if loadErr != nil {
			return corelib.MaclawLLMTestResult{}, fmt.Errorf("load config: %w", loadErr)
		}
		if maclawLLMProviderRevision(after) != maclawLLMProviderRevision(cfg) {
			cfg = after
		}
	}

	// Materialization hydrates managed credentials from their protected store,
	// so OAuth/SSO tests exercise exactly the runtime request path.
	tested := a.materializeMaclawLLMProvider(providers[providerIndex])
	result, err := a.TestMaclawLLM(tested)
	if err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	// Persist the live catalog so Model assignments can offer every name the
	// provider actually supports, not only the single ID that was just tested.
	// Qoder settings store the catalog display names (Qwen3.8-Max), not the
	// short wire keys (qmodel_38max, auto). A successful catalog replaces the
	// previous list so a lone default cannot keep hiding the rest.
	discovered := a.discoverMaclawLLMProviderModelIDs(providers[providerIndex])
	if isQoderLLMProvider(providers[providerIndex]) && len(discovered) > 0 {
		providers[providerIndex].Models = nil
		if label := qoder.CanonicalDisplayName(providers[providerIndex].Model); label != "" {
			providers[providerIndex].Model = label
		}
	}
	mergeProviderModelCatalog(&providers[providerIndex], discovered...)
	if result.VisionProbeStatus != string(visionProbeInconclusive) {
		markMaclawLLMProviderVisionTested(&providers[providerIndex], providers[providerIndex].Model, result.SupportsVision)
	}
	if err := a.saveMaclawLLMProviders(providers, current, maclawLLMProviderRevision(cfg), providerID); err != nil {
		return corelib.MaclawLLMTestResult{}, err
	}
	return result, nil
}

func persistedMaclawLLMProviderReadID(providers []corelib.MaclawLLMProvider, name, fallback string) string {
	name = strings.TrimSpace(name)
	for _, provider := range providers {
		if strings.EqualFold(strings.TrimSpace(provider.Name), name) {
			return maclawLLMProviderIDForRead(provider)
		}
	}
	return fallback
}

// prepareManagedAuthForConnectionTest refreshes the candidate provider's
// managed credentials before Test & Save. Ping only refreshes the current
// assistant provider, so an expired Grok token would otherwise be sent as-is.
//
// Store-backed OAuth refresh stays out of config.json. That keeps the original
// provider revision, so a concurrent catalog edit during refresh is still
// rejected, and the refreshed secret is persisted only after the probe succeeds.
func (a *App) prepareManagedAuthForConnectionTest(provider corelib.MaclawLLMProvider, persistedID string) (corelib.MaclawLLMProvider, bool, error) {
	persistedID = strings.TrimSpace(persistedID)
	if persistedID == "" {
		persistedID = maclawLLMProviderIDForRead(provider)
	}
	authKind := normalizeMaclawLLMAuthTypeKind(provider.AuthType)
	if !authKind.IsOAuth() && provider.AuthType != "sso" {
		return provider, false, nil
	}
	useStore := authKind.IsOAuth() && a.credentialStore != nil && credentialStoreProviderID(provider) != ""
	if useStore {
		// Refresh the candidate itself. Looking up a persisted ID can miss
		// legacy name-hash aliases after ensureMaclawLLMProviderIDs assigns a
		// durable ID, which would skip refresh and replay the expired token.
		if err := a.ensureOAuthTokenViaStoreMaybeSync(provider, 0, false); err != nil {
			return provider, false, err
		}
		return a.applyStoredOAuthCredential(provider), false, nil
	}
	if err := a.ensureOAuthTokenForProvider(persistedID); err != nil {
		return provider, false, err
	}
	if err := a.ensureCodeGenTokenForProvider(persistedID); err != nil {
		return provider, true, err
	}
	data := a.GetMaclawLLMProviders()
	return overlayManagedAuthFromList(provider, data.Providers), true, nil
}

// markMaclawLLMProviderConnectionTestPassed records that a full text request
// succeeded for the provider's current saved connection configuration. It is
// intentionally separate from temporary assignment health, which is not
// persistent and can change because of a transient network failure.
func (a *App) markMaclawLLMProviderConnectionTestPassed(providerName string, tested corelib.MaclawLLMConfig) error {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return fmt.Errorf("provider name is required")
	}
	// Legacy entries receive a durable ID only on a controlled write. The
	// post-login capability probe may therefore hold their deterministic
	// read-only alias while the stored provider still has no ID; compare IDs
	// with that alias as well as the later durable ID. Connection fields are
	// compared after the same read-time defaults the probe used, so filling
	// empty xAI protocol/wire/model on GetMaclawLLMProviders is not a race.
	found := false
	stale := false
	_, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		for i := range cfg.MaclawLLMProviders {
			if !strings.EqualFold(strings.TrimSpace(cfg.MaclawLLMProviders[i].Name), providerName) {
				continue
			}
			found = true
			// The probe ran outside the configuration transaction. Do not mark a
			// provider eligible if a concurrent save changed any connection field
			// that shapes the request while that probe was in flight. Credentials
			// are deliberately excluded: managed OAuth/SSO credentials can live
			// outside this config record and are materialized separately.
			provider := cfg.MaclawLLMProviders[i]
			if !maclawLLMProviderMatchesTestedConnection(provider, tested) {
				stale = true
				return false
			}
			if cfg.MaclawLLMProviders[i].ConnectionTestPassed {
				return false
			}
			cfg.MaclawLLMProviders[i].ConnectionTestPassed = true
			return true
		}
		return false
	})
	if err != nil {
		return fmt.Errorf("save connection test result: %w", err)
	}
	if !found {
		return fmt.Errorf("provider %q not found", providerName)
	}
	if stale {
		return fmt.Errorf("provider %q changed while its connection test was running; test it again", providerName)
	}
	return nil
}

// CancelOpenAIOAuth cancels an in-progress OAuth flow, unblocking StartOpenAIOAuth.
func (a *App) CancelOpenAIOAuth() {
	a.cancelOAuthFlow()
}

// CancelXAIOAuth cancels an in-progress xAI OAuth flow.
func (a *App) CancelXAIOAuth() {
	a.cancelOAuthFlow()
}

// ImportCodexAuth imports credentials from Codex CLI's ~/.codex/auth.json.
// It supports two modes:
//  1. Direct API key: reads OPENAI_API_KEY field
//  2. ChatGPT OAuth tokens: reads tokens.id_token and exchanges it for an API key
//     via OpenAI's token exchange endpoint (same as Codex CLI's obtain_api_key)
//
// This is a fallback for users who can login via Codex but not via maclaw's OAuth
// (e.g. due to network/proxy issues with auth.openai.com).
func (a *App) ImportCodexAuth() (string, error) {
	auth, err := configfile.ReadCodexAuth()
	if err != nil {
		return "", fmt.Errorf("读取 Codex 认证信息失败: %w", err)
	}
	if auth == nil {
		return "", fmt.Errorf("未找到 Codex 认证信息，请先在 Codex CLI 中执行 codex login")
	}

	var apiKey string
	var source string
	var rawOAuthToken string

	// Strategy 1: Direct API key
	if key, _ := auth["OPENAI_API_KEY"].(string); key != "" {
		apiKey = key
		source = "API Key"
	}

	// Strategy 2: ChatGPT OAuth tokens → 直接使用 access_token（Responses API 接受 OAuth token）
	if apiKey == "" {
		if tokens, ok := auth["tokens"].(map[string]interface{}); ok {
			if accessToken, _ := tokens["access_token"].(string); accessToken != "" {
				apiKey = accessToken
				rawOAuthToken = accessToken
				source = "ChatGPT access_token"
			}
		}
	}

	if apiKey == "" {
		return "", fmt.Errorf("Codex auth.json 中未找到可用的认证信息（无 API Key 也无 OAuth tokens）")
	}

	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if p.Name == "OpenAI" && normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
			data.Providers[i].Key = apiKey
			data.Providers[i].OAuthAccessToken = rawOAuthToken
			if err := a.SaveMaclawLLMProviders(data.Providers, "OpenAI"); err != nil {
				return "", fmt.Errorf("保存配置失败: %w", err)
			}
			// A credential-store value takes precedence over config when OAuth is
			// materialized. Update it before probing so an older token cannot make
			// the just-imported credentials appear to fail capability detection.
			if a.credentialStore != nil {
				err := a.credentialStore.Modify("openai", func(_ *oauth.StoredCredential) (*oauth.StoredCredential, error) {
					return &oauth.StoredCredential{
						Type:           "oauth",
						AccessToken:    apiKey,
						RawAccessToken: rawOAuthToken,
					}, nil
				})
				if err != nil {
					return "", fmt.Errorf("保存 Codex 凭据失败: %w", err)
				}
			}
			return a.oauthLoginSuccessMessage("OpenAI", fmt.Sprintf("已从 Codex CLI 导入（%s）", source))
		}
	}
	return "", fmt.Errorf("未找到 OpenAI provider")
}

// GetOpenAIUsage queries OpenAI organization costs for the current provider
// when it has an Admin API key. ChatGPT/Codex OAuth and other providers are
// rejected locally so their tokens are never sent to api.openai.com.
func (a *App) GetOpenAIUsage() (*oauth.UsageInfo, error) {
	data := a.GetMaclawLLMProviders()
	for _, p := range data.Providers {
		if corelib.MaclawLLMProviderNameEqual(p.Name, data.Current) {
			return oauth.QueryOrganizationCosts(p)
		}
	}
	return nil, fmt.Errorf("当前 provider 不支持用量查询")
}

// ensureOAuthTokenForProvider refreshes the exact resolved provider when it
// uses OAuth. Profile-based probes must never refresh whichever provider is
// currently projected into the legacy assistant fields.
func (a *App) ensureOAuthTokenForProvider(providerID string) error {
	return a.ensureOAuthTokenForProviderMaybeForce(context.Background(), providerID, false)
}

func (a *App) forceRefreshOAuthToken() error {
	return a.forceRefreshOAuthTokenCtx(context.Background())
}

func (a *App) forceRefreshOAuthTokenCtx(ctx context.Context) error {
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		if corelib.MaclawLLMProviderNameEqual(provider.Name, data.Current) {
			return a.ensureOAuthTokenForProviderMaybeForce(ctx, maclawLLMProviderIDForRead(provider), true)
		}
	}
	return nil
}

// refreshLLMConfigAfterAuthErrorCtx performs a single reactive OAuth/SSO
// credential refresh for cfg after an upstream 401/token-validation failure.
//
// Fast path: if background keep-alive or a concurrent request already rotated
// the stored access token past cfg.Key, it adopts the newer credential directly
// without spending a single-use refresh token a second time.
func (a *App) refreshLLMConfigAfterAuthErrorCtx(ctx context.Context, cfg corelib.MaclawLLMConfig) (corelib.MaclawLLMConfig, bool) {
	if a == nil {
		return cfg, false
	}
	prev := cfg
	id := strings.TrimSpace(cfg.ProviderID)
	resolvedID := id
	if resolvedID == "" {
		resolvedID = a.resolveProviderIDForAuthRefresh(cfg)
	}
	lookupCfg := cfg
	if strings.TrimSpace(lookupCfg.ProviderID) == "" && resolvedID != "" {
		lookupCfg.ProviderID = resolvedID
	}
	if key, authType, found := a.oauthAccessTokenForConfig(lookupCfg); found &&
		strings.TrimSpace(key) != "" &&
		strings.TrimSpace(key) != strings.TrimSpace(cfg.Key) {
		updated := applyRefreshedProviderKey(cfg, key, authType, found, corelib.MaclawLLMConfig{})
		updated = a.reattachVendorAccountForConfig(updated)
		return updated, llmAuthKeyRotated(prev, updated)
	}
	refreshCtx := withFailedOAuthAccessToken(ctx, cfg.Key)
	var err error
	if resolvedID != "" {
		err = a.ensureOAuthTokenForProviderMaybeForce(refreshCtx, resolvedID, true)
	} else {
		err = a.forceRefreshOAuthTokenCtx(refreshCtx)
	}
	if err != nil {
		log.Printf("[LLM] OAuth force refresh after token-validation error: %v", err)
	}
	key, authType, found := a.oauthAccessTokenForConfig(lookupCfg)
	fallback := corelib.MaclawLLMConfig{}
	if id == "" && resolvedID == "" {
		fallback = a.GetMaclawLLMConfig()
	}
	updated := applyRefreshedProviderKey(cfg, key, authType, found, fallback)
	updated = a.reattachVendorAccountForConfig(updated)
	return updated, llmAuthKeyRotated(prev, updated)
}

func (a *App) resolveProviderIDForAuthRefresh(cfg corelib.MaclawLLMConfig) string {
	if a == nil {
		return ""
	}
	data := a.GetMaclawLLMProviders()
	name := strings.TrimSpace(cfg.ProviderName)
	if name != "" {
		for _, p := range data.Providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, name) {
				return maclawLLMProviderIDForRead(p)
			}
		}
	}
	if wbProfile, ok := workbuddy.ProfileByURL(cfg.URL); ok {
		for _, p := range data.Providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, wbProfile.Name) {
				return maclawLLMProviderIDForRead(p)
			}
		}
	}
	if traeProfile, ok := trae.ProfileByChatHost(cfg.URL); ok {
		for _, p := range data.Providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, traeProfile.Name) {
				return maclawLLMProviderIDForRead(p)
			}
		}
	}
	return ""
}

func (a *App) oauthRuntimeKey(p corelib.MaclawLLMProvider) string {
	if !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
		return strings.TrimSpace(p.Key)
	}
	if a != nil {
		if storeKey := strings.TrimSpace(a.resolveProviderKeyFromStore(p)); storeKey != "" {
			return storeKey
		}
	}
	if p.OAuthAccessToken != "" && !strings.HasPrefix(p.Key, "sk-") {
		return strings.TrimSpace(p.OAuthAccessToken)
	}
	return strings.TrimSpace(p.Key)
}

func isXAIGrokOAuthProvider(p corelib.MaclawLLMProvider) bool {
	if !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
		return false
	}
	if corelib.MaclawLLMProviderNameEqual(p.Name, "xAI-Grok") {
		return true
	}
	endpoint, err := url.Parse(strings.TrimSpace(p.URL))
	if err != nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(endpoint.Hostname())) {
	case "api.x.ai", "x.ai":
		return true
	default:
		return false
	}
}

func (a *App) oauthAccessTokenForConfig(cfg corelib.MaclawLLMConfig) (key, authType string, ok bool) {
	if a == nil {
		return "", "", false
	}
	data := a.GetMaclawLLMProviders()
	id := strings.TrimSpace(cfg.ProviderID)
	name := strings.TrimSpace(cfg.ProviderName)
	match := func(p corelib.MaclawLLMProvider) (string, string, bool) {
		resolved := a.oauthRuntimeKey(p)
		if resolved == "" {
			return "", "", false
		}
		return resolved, p.AuthType, true
	}
	if id != "" {
		for _, p := range data.Providers {
			if maclawLLMProviderIDForRead(p) == id {
				return match(p)
			}
		}
	}
	if name != "" {
		for _, p := range data.Providers {
			if corelib.MaclawLLMProviderNameEqual(p.Name, name) {
				return match(p)
			}
		}
	}
	return "", "", false
}

func (a *App) ensureOAuthTokenForProviderMaybeForce(ctx context.Context, providerID string, force bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	data := a.GetMaclawLLMProviders()
	for i, p := range data.Providers {
		if maclawLLMProviderIDForRead(p) == strings.TrimSpace(providerID) &&
			(normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() || strings.EqualFold(strings.TrimSpace(p.AuthType), "sso")) {
			// Primary path: use CredentialStore (serialized, independent of configMu)
			if a.credentialStore != nil && credentialStoreProviderID(p) != "" {
				if force {
					return a.ensureOAuthTokenViaStoreForced(ctx, p, i)
				}
				return a.ensureOAuthTokenViaStore(p, i)
			}
			if !normalizeMaclawLLMAuthTypeKind(p.AuthType).IsOAuth() {
				break
			}
			// Fallback path: legacy config.json-based refresh. Endpoint match
			// covers a custom row pointed at the coding API, which the srv and
			// the cloud token sync also treat as a managed Kimi Code login.
			if kimicode.Matches(corelib.MaclawLLMConfig{ProviderName: p.Name, URL: p.URL, AuthType: p.AuthType}) && (force || oauth.NeedsRefresh(p)) {
				if strings.TrimSpace(p.RefreshToken) == "" {
					if force && !oauth.NeedsRefresh(p) {
						return nil
					}
					return fmt.Errorf("refresh_token is empty, please re-login (Kimi Code OAuth)")
				}
				token, err := kimicode.Refresh(ctx, p.RefreshToken, p.URL)
				if err != nil {
					return fmt.Errorf("token refresh failed: %w", err)
				}
				data.Providers[i] = oauth.ApplyTokenResult(p, kimiCodeTokenResult(token))
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				a.kickCloudKimiTokenSync()
				a.kickDesktopBotOAuthSync()
				return nil
			}
			if devecocode.Matches(p.Name, p.URL) && (force || oauth.NeedsRefresh(p)) {
				if strings.TrimSpace(p.RefreshToken) == "" {
					if force && !oauth.NeedsRefresh(p) {
						return nil
					}
					return fmt.Errorf("refresh_token is empty, please re-login (DevEco Code OAuth)")
				}
				token, err := devecocode.Refresh(ctx, p.RefreshToken)
				if err != nil {
					return fmt.Errorf("token refresh failed: %w", err)
				}
				data.Providers[i] = oauth.ApplyTokenResult(p, devEcoTokenResult(token))
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				return nil
			}
			if googleaiultra.Matches(p.Name, p.Protocol, p.URL) && (force || oauth.NeedsRefresh(p)) {
				if strings.TrimSpace(p.RefreshToken) == "" {
					if force && !oauth.NeedsRefresh(p) {
						return nil
					}
					return fmt.Errorf("refresh_token is empty, please re-login (Gemini Ultra OAuth)")
				}
				var storedCred *oauth.StoredCredential
				if a.credentialStore != nil {
					if stored, err := a.credentialStore.Read(googleaiultra.StoreID); err == nil && stored != nil {
						storedCred = stored
					}
				}
				dpopKey := ""
				dpopNonce := ""
				if storedCred != nil {
					dpopKey = storedCred.DPoPPrivateKey
					dpopNonce = storedCred.DPoPNonce
				}
				// The refresh token is bound to the client that minted it, so
				// the client saved with the login wins over the provider row.
				clientID, clientSecret := geminiUltraRefreshClient(storedCred, p)
				token, err := googleaiultra.Refresh(ctx, clientID, clientSecret, p.RefreshToken, dpopKey, dpopNonce)
				if err != nil {
					return fmt.Errorf("token refresh failed: %w", err)
				}
				data.Providers[i] = oauth.ApplyTokenResult(p, geminiUltraTokenResult(token))
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				if a.credentialStore != nil {
					updatedCred := &oauth.StoredCredential{
						Type:           "oauth",
						AccessToken:    token.AccessToken,
						RawAccessToken: token.AccessToken,
						RefreshToken:   token.RefreshToken,
						ExpiresAt:      data.Providers[i].TokenExpiresAt,
						DPoPPrivateKey: dpopKey,
						DPoPNonce:      token.DPoPNonce,
						ClientID:       token.ClientID,
						ClientSecret:   token.ClientSecret,
						Scopes:         token.Scope,
					}
					if err := a.credentialStore.Modify(googleaiultra.StoreID, func(old *oauth.StoredCredential) (*oauth.StoredCredential, error) {
						if old != nil {
							if updatedCred.Scopes == "" {
								updatedCred.Scopes = old.Scopes
							}
							updatedCred.UserID = old.UserID
							updatedCred.Email = old.Email
						}
						return updatedCred, nil
					}); err != nil {
						log.Printf("[gemini-ultra] credential store update after refresh failed: %v", err)
					}
				}
				return nil
			}
			if profile, ok := minimaxcode.ProfileFor(p.Name, p.URL); ok &&
				minimaxcode.Matches(corelib.MaclawLLMConfig{ProviderName: p.Name, URL: p.URL, AuthType: p.AuthType}) &&
				(force || oauth.NeedsRefresh(p)) {
				if strings.TrimSpace(p.RefreshToken) == "" {
					if force && !oauth.NeedsRefresh(p) {
						return nil
					}
					return fmt.Errorf("refresh_token is empty, please re-login (MiniMax Code OAuth)")
				}
				token, err := minimaxcode.Refresh(ctx, profile, p.RefreshToken)
				if err != nil {
					return fmt.Errorf("token refresh failed: %w", err)
				}
				data.Providers[i] = oauth.ApplyTokenResult(p, minimaxCodeTokenResult(token))
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				a.kickCloudMiniMaxTokenSync()
				a.kickDesktopBotOAuthSync()
				return nil
			}
			saveVendorRefresh := func(accessToken, refreshToken string, expiresAt int64) error {
				if strings.TrimSpace(accessToken) == "" {
					return fmt.Errorf("token refresh failed: empty access_token")
				}
				p.Key = accessToken
				p.OAuthAccessToken = accessToken
				if strings.TrimSpace(refreshToken) != "" {
					p.RefreshToken = refreshToken
				}
				if expiresAt > 0 {
					p.TokenExpiresAt = expiresAt
				}
				data.Providers[i] = p
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				a.kickDesktopBotOAuthSync()
				return nil
			}
			wbProfile, wbOK := workbuddy.ProfileByName(p.Name)
			if !wbOK {
				wbProfile, wbOK = workbuddy.ProfileByURL(p.URL)
			}
			if wbOK {
				if force || oauth.NeedsRefresh(p) {
					if strings.TrimSpace(p.RefreshToken) == "" {
						if force && !oauth.NeedsRefresh(p) {
							return nil
						}
						return fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", wbProfile.Name)
					}
					refreshed, err := workbuddy.Refresh(ctx, wbProfile, workbuddy.AccountCredential{
						AccessToken:  p.Key,
						RefreshToken: p.RefreshToken,
						ExpiresAt:    p.TokenExpiresAt,
					}, llmOrEnvProxy)
					if err != nil {
						return fmt.Errorf("token refresh failed: %w", err)
					}
					return saveVendorRefresh(refreshed.AccessToken, refreshed.RefreshToken, refreshed.ExpiresAt)
				}
				return nil
			}
			if cursorcode.IsProviderName(p.Name) {
				if force || oauth.NeedsRefresh(p) {
					if strings.TrimSpace(p.RefreshToken) == "" {
						if force && !oauth.NeedsRefresh(p) {
							return nil
						}
						return fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", cursorcode.Name)
					}
					refreshed, err := cursorcode.Refresh(ctx, p.RefreshToken)
					if err != nil {
						return fmt.Errorf("token refresh failed: %w", err)
					}
					return saveVendorRefresh(refreshed.AccessToken, refreshed.RefreshToken, refreshed.ExpiresAt)
				}
				return nil
			}
			if profile, ok := qoder.ProfileByName(p.Name); ok {
				if force || oauth.NeedsRefresh(p) {
					if strings.TrimSpace(p.RefreshToken) == "" {
						if force && !oauth.NeedsRefresh(p) {
							return nil
						}
						return fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", profile.Name)
					}
					refreshed, err := qoder.Refresh(ctx, profile, p.RefreshToken, qoder.MachineID())
					if err != nil {
						return fmt.Errorf("token refresh failed: %w", err)
					}
					return saveVendorRefresh(refreshed.AccessToken, refreshed.RefreshToken, refreshed.ExpiresAt)
				}
				return nil
			}
			traeProfile, traeOK := trae.ProfileByName(p.Name)
			if !traeOK {
				traeProfile, traeOK = trae.ProfileByChatHost(p.URL)
			}
			if traeOK {
				if force || oauth.NeedsRefresh(p) {
					if strings.TrimSpace(p.RefreshToken) == "" {
						if force && !oauth.NeedsRefresh(p) {
							return nil
						}
						return fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", traeProfile.Name)
					}
					refreshed, err := trae.Refresh(ctx, traeProfile, p.RefreshToken, "", "")
					if err != nil {
						return fmt.Errorf("token refresh failed: %w", err)
					}
					if refreshed == nil {
						return fmt.Errorf("token refresh failed: empty response")
					}
					return saveVendorRefresh(refreshed.AccessToken, refreshed.RefreshToken, refreshed.ExpiresAt)
				}
				return nil
			}
			if lobsterai.Matches(p.Name, p.URL) {
				if force || oauth.NeedsRefresh(p) {
					if strings.TrimSpace(p.RefreshToken) == "" {
						if force && !oauth.NeedsRefresh(p) {
							return nil
						}
						return fmt.Errorf("refresh_token is empty, please re-login (%s OAuth)", lobsterai.Name)
					}
					refreshed, err := lobsterai.Refresh(ctx, p.RefreshToken, "", "", "")
					if err != nil {
						return fmt.Errorf("token refresh failed: %w", err)
					}
					if refreshed == nil {
						return fmt.Errorf("token refresh failed: empty response")
					}
					return saveVendorRefresh(refreshed.AccessToken, refreshed.RefreshToken, refreshed.ExpiresAt)
				}
				return nil
			}
			if isXAIGrokOAuthProvider(p) && (force || oauth.NeedsRefresh(p)) {
				if p.RefreshToken == "" {
					if force && !oauth.NeedsRefresh(p) {
						return nil
					}
					return fmt.Errorf("refresh_token is empty, please re-login (xAI-Grok OAuth)")
				}
				result, err := oauth.RefreshXAIToken(ctx, p.RefreshToken)
				if err != nil {
					return fmt.Errorf("token refresh failed: %w", err)
				}
				updated := oauth.ApplyTokenResult(p, result)
				data.Providers[i] = updated
				if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
					return err
				}
				// Legacy path (no credential store): the rotated grant still
				// has to reach the MBot model settings; the delivery loop
				// dedupes by signature.
				a.kickDesktopBotOAuthSync()
				return nil
			}
			cfg := oauth.DefaultConfig()
			saveFn := func(up corelib.MaclawLLMProvider) error {
				data.Providers[i] = up
				return a.SaveMaclawLLMProviders(data.Providers, data.Current)
			}
			var (
				updated corelib.MaclawLLMProvider
				err     error
			)
			if force {
				updated, err = oauth.ForceRefreshTokenCtx(ctx, p, cfg, saveFn)
			} else {
				updated, err = oauth.EnsureValidToken(p, cfg, saveFn)
			}
			if err != nil {
				return err
			}
			data.Providers[i] = updated
			a.kickDesktopBotOAuthSync()
			break
		}
	}
	return nil
}

// ensureOAuthToken preserves the legacy assistant-current behavior for older
// callers. New profile-aware paths must use ensureOAuthTokenForProvider.
func (a *App) ensureOAuthToken() error {
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		if provider.Name == data.Current {
			return a.ensureOAuthTokenForProvider(maclawLLMProviderIDForRead(provider))
		}
	}
	return nil
}

// TestMaclawLLM sends a "hello" message to the configured LLM endpoint
// using the OpenAI-compatible or Anthropic Messages API and returns the response.
// After a successful text test, it also probes vision support synchronously.
func (a *App) TestMaclawLLM(llm corelib.MaclawLLMConfig) (corelib.MaclawLLMTestResult, error) {
	// A connectivity check only needs a few tokens. Copying the global thinking
	// setting onto it makes a non-streaming Grok call wait for a medium
	// reasoning summary before the settings dialog can close. Chat requests
	// still use that setting. Always-on models keep thinking: they reject off.
	llm = quietConnectionProbe(llm)
	if isACPLLMConfig(llm) {
		return a.testACPProviderLLM(llm)
	}
	log.Printf("[LLM] TestMaclawLLM: agent_type=%q user_agent=%q", llm.AgentType, llm.UserAgent())
	url := strings.TrimRight(strings.TrimSpace(llm.URL), "/")
	if url == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("LLM URL is not configured")
	}
	key := strings.TrimSpace(llm.Key)
	if normalizeMaclawLLMAuthTypeKind(llm.AuthType).IsOAuth() && key == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("OAuth token is missing; please complete OAuth login")
	}
	if strings.EqualFold(strings.TrimSpace(llm.AuthType), "sso") && key == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("SSO token is missing; please complete enterprise SSO login")
	}
	model := strings.TrimSpace(llm.Model)
	if model == "" {
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("model name is not configured")
	}

	protocol := strings.TrimSpace(llm.Protocol)
	llm.URL = url
	llm.Key = key
	llm.Model = model
	llm = applyOpenCodeResponsesWire(llm)
	llm.Protocol = protocol
	if cursorcode.Matches(llm.ProviderName, url) {
		// The access token is a Cursor account JWT. This host does not speak
		// OpenAI chat, so a generic probe would report a false failure of the
		// login itself. The login is already stored; the probe stays unverified.
		return corelib.MaclawLLMTestResult{}, fmt.Errorf("Cursor 登录已保存。这里的连通检测还不能代替 Cursor 自己的对话接口")
	}
	// The settings dialog waits on both checks. Run the image probe beside
	// the text probe, and drop it if the text probe fails.
	visionCtx, stopVision := context.WithCancel(context.Background())
	defer stopVision()
	visionDone := make(chan visionProbeResult, 1)
	go func() {
		if llm.IsResponsesAPI() {
			visionDone <- probeVisionResponsesAPIContext(visionCtx, llm)
			return
		}
		visionDone <- probeVisionSupportContext(visionCtx, llm)
	}()
	var textResult string
	var err error
	if qoder.IsChatBaseURL(url) {
		// Qoder speaks the /algo signed wire (wasm COSY envelope), not the
		// OpenAI front — the generic OpenAI probe 401s for every edition.
		textResult, err = a.testQoderLLM(llm)
	} else if llm.IsResponsesAPI() {
		textResult, err = a.testResponsesAPILLM(llm)
	} else if protocol == "anthropic" {
		textResult, err = a.testAnthropicLLM(llm)
	} else {
		textResult, err = a.testOpenAILLM(llm)
	}
	if err != nil {
		stopVision()
		return corelib.MaclawLLMTestResult{}, formatMaclawLLMTestError(err, llm)
	}

	log.Printf("[LLM] TestMaclawLLM text_test_ok model=%s protocol=%s", model, protocol)
	visionStatus := <-visionDone
	vision := visionStatus == visionProbeSupported
	log.Printf("[LLM] vision probe for %s: status=%s supports_vision=%v", model, visionStatus, vision)

	return corelib.MaclawLLMTestResult{
		Message:           textResult,
		SupportsVision:    vision,
		VisionProbeStatus: string(visionStatus),
	}, nil
}

func formatMaclawLLMTestError(err error, cfg corelib.MaclawLLMConfig) error {
	if err == nil {
		return nil
	}
	provider := strings.TrimSpace(cfg.ProviderName)
	if provider == "" {
		provider = strings.TrimSpace(cfg.AgentType)
	}
	msg := strings.TrimSpace(llm.UserFacingErrorWithProvider(err, provider))
	msg = strings.TrimPrefix(msg, "HTTP 500: ")
	msg = strings.TrimPrefix(msg, "llm error: ")
	msg = strings.TrimPrefix(msg, "parse response: ")
	if runes := []rune(msg); len(runes) > 512 {
		msg = string(runes[:512]) + "..."
	}
	if msg == "" {
		return err
	}
	return fmt.Errorf("%s", msg)
}

// quietConnectionProbe turns reasoning off for a connectivity or vision check.
// Models that reject off are put on their cheapest legal effort instead.
func quietConnectionProbe(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	cfg.ThinkingMode = "disabled"
	cfg.ReasoningEffort = ""
	return corelib.CoerceAlwaysOnThinkingMode(cfg)
}

// capConnectionProbeOutput shortens the text connection probe. The vision
// probe keeps the provider cap: it classifies a short colour answer, and
// cutting that reply at the text-probe limit marks a working model inconclusive.
func capConnectionProbeOutput(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	limit := corelib.LLMProbeMaxOutputTokens
	if corelib.ProbeNeedsReasoningRoom(cfg) {
		limit = corelib.LLMProbeAlwaysOnMaxOutputTokens
	}
	if cfg.MaxOutputTokens <= 0 || cfg.MaxOutputTokens > limit {
		cfg.MaxOutputTokens = limit
	}
	return cfg
}

// testOpenAILLM tests an OpenAI-compatible endpoint.
func (a *App) testOpenAILLM(cfg corelib.MaclawLLMConfig) (string, error) {
	cfg = capConnectionProbeOutput(cfg)
	messages := []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}
	client := a.llmHTTPClient(corelib.LLMProbeTotalTimeout)

	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{Caller: "provider-test"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, corelib.LLMProbeTotalTimeout)
	if err != nil {
		return "", err
	}
	if resp == nil || resp.Content == "" {
		return "", fmt.Errorf("no response from model")
	}
	return stripFunctionCalls(stripThinkTags(resp.Content)), nil
}

// testAnthropicLLM tests an Anthropic Messages API endpoint.
func (a *App) testAnthropicLLM(cfg corelib.MaclawLLMConfig) (string, error) {
	cfg = capConnectionProbeOutput(cfg)
	cfg.Protocol = "anthropic"
	messages := []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}
	client := a.llmHTTPClient(corelib.LLMProbeTotalTimeout)

	ctx := llm.WithRequestTrace(context.Background(), llm.RequestTrace{Caller: "provider-test"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, corelib.LLMProbeTotalTimeout)
	if err != nil {
		return "", err
	}
	if resp == nil || resp.Content == "" {
		return "", fmt.Errorf("no response from model")
	}
	return stripFunctionCalls(stripThinkTags(resp.Content)), nil
}

// testResponsesAPILLM tests an OpenAI Responses API endpoint.
func (a *App) testResponsesAPILLM(cfg corelib.MaclawLLMConfig) (string, error) {
	cfg = capConnectionProbeOutput(cfg)
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	cfg.Key = strings.TrimSpace(cfg.Key)
	cfg.Model = strings.TrimSpace(cfg.Model)
	cfg.WireAPI = "responses"
	messages := []interface{}{map[string]interface{}{"role": "user", "content": "hello"}}
	client := a.llmHTTPClient(corelib.LLMProbeTotalTimeout)

	ctx, cancel := context.WithTimeout(context.Background(), corelib.LLMProbeTotalTimeout)
	defer cancel()
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "provider-test"})
	lease, trace, acquireErr := acquireLLMSchedulerLease(ctx)
	if acquireErr != nil {
		return "", acquireErr
	}
	defer lease.Release()
	scheduledCtx, scheduledCancel := context.WithCancel(ctx)
	lease.SetCancel(scheduledCancel)
	defer scheduledCancel()

	for attempt := 0; attempt < 2; attempt++ {
		text, err := postResponsesConnectionProbe(scheduledCtx, client, cfg, messages, trace)
		if err == nil {
			return text, nil
		}
		if attempt == 0 {
			if next, ok := llm.ConfigAfterThinkingRejection(cfg, err); ok {
				cfg = next
				continue
			}
		}
		return "", err
	}
	return "", fmt.Errorf("no response from model")
}

// responsesProbeHTTPError is a Responses probe failure whose text is the
// classified dialog sentence and whose cause still carries the response body.
type responsesProbeHTTPError struct {
	msg string
	*llm.HTTPStatusError
}

func (e *responsesProbeHTTPError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

func (e *responsesProbeHTTPError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.HTTPStatusError
}

// postResponsesConnectionProbe sends one Responses connectivity check.
// A thinking-off refusal is returned with its response body still attached
// so the caller can retry once at the legal effort.
func postResponsesConnectionProbe(ctx context.Context, client *http.Client, cfg corelib.MaclawLLMConfig, messages []interface{}, trace llm.RequestTrace) (string, error) {
	if corelib.OpenCodeUsesResponsesAPI(cfg.URL, cfg.Model) {
		streamed, streamErr := llm.DoResponsesAPIRequestStream(ctx, cfg, messages, nil, client, nil, nil)
		globalLLMScheduler.ObserveResult(trace, streamErr)
		if streamErr != nil {
			return "", streamErr
		}
		text := ""
		if streamed != nil && len(streamed.Choices) > 0 {
			text = streamed.Choices[0].Message.Content
			if strings.TrimSpace(text) == "" {
				text = streamed.Choices[0].Message.ReasoningContent
			}
		}
		if strings.TrimSpace(text) == "" {
			return "", fmt.Errorf("no response from model")
		}
		return stripFunctionCalls(stripThinkTags(text)), nil
	}
	req, data, endpoint, err := llm.NewResponsesAPIRequest(ctx, cfg, messages, llm.ResponsesAPIRequestOptions{
		Stream: false,
	})
	if err != nil {
		return "", err
	}
	log.Printf("[LLM] TestResponsesAPI POST %s model=%s", endpoint, cfg.Model)

	resp, err := llm.DoWithGzipFallback(client, req, data)
	globalLLMScheduler.ObserveResult(trace, err)
	if err != nil {
		log.Printf("[LLM] TestResponsesAPI request failed endpoint=%s model=%s err=%v", endpoint, cfg.Model, err)
		return "", fmt.Errorf("[%s] %w", endpoint, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		msg := classifyResponsesAPIHTTPError(resp.StatusCode, body, endpoint, cfg.Model, cfg.ProviderName)
		log.Printf("[LLM] TestResponsesAPI http_error status=%d endpoint=%s model=%s msg=%s", resp.StatusCode, endpoint, cfg.Model, msg)
		httpErr := &llm.HTTPStatusError{StatusCode: resp.StatusCode, Body: append([]byte(nil), body...)}
		// The dialog keeps the classified sentence. The body stays on the
		// unwrap chain so a thinking-off refusal can be retried once.
		probeErr := &responsesProbeHTTPError{msg: msg, HTTPStatusError: httpErr}
		globalLLMScheduler.ObserveResult(trace, probeErr)
		return "", probeErr
	}

	parsed, err := llm.ParseNonStreamResponsesAPIResponse(resp)
	globalLLMScheduler.ObserveResult(trace, err)
	if err != nil {
		log.Printf("[LLM] TestResponsesAPI parse failed endpoint=%s model=%s err=%v", endpoint, cfg.Model, err)
		return "", err
	}
	if len(parsed.Choices) == 0 || parsed.Choices[0].Message.Content == "" {
		return "", fmt.Errorf("no response from model")
	}
	return stripFunctionCalls(stripThinkTags(parsed.Choices[0].Message.Content)), nil
}

type visionProbeResult string

const (
	visionProbeSupported    visionProbeResult = "supported"
	visionProbeUnsupported  visionProbeResult = "unsupported"
	visionProbeInconclusive visionProbeResult = "inconclusive"
)

// probeVisionSupportResult sends the red probe PNG with the configured provider
// identity and authentication mode intact. Transport failures remain inconclusive
// so a transient error cannot erase a previously confirmed capability.
func probeVisionSupportResult(probeCfg corelib.MaclawLLMConfig) visionProbeResult {
	return probeVisionSupportContext(context.Background(), probeCfg)
}

func probeVisionSupportContext(ctx context.Context, probeCfg corelib.MaclawLLMConfig) visionProbeResult {
	// The probe speaks the OpenAI chat or Anthropic messages wire. Native
	// Gemini wires and ACP/CLI providers cannot answer this request shape, so
	// report inconclusive instead of sending an unparseable request.
	if isACPLLMConfig(probeCfg) || probeCfg.IsGoogleProtocol() || probeCfg.IsGoogleInteractionsProtocol() {
		return visionProbeInconclusive
	}
	if probeCfg.Protocol == "anthropic" {
		return probeVisionAnthropicContext(ctx, probeCfg, visionProbeRedPNG)
	}
	return probeVisionOpenAIContext(ctx, probeCfg, visionProbeRedPNG)
}

func probeVisionSupport(probeCfg corelib.MaclawLLMConfig) bool {
	return probeVisionSupportResult(probeCfg) == visionProbeSupported
}

// visionProbeRedPNG is a 64x64 solid red (#FF0000) PNG used by all vision probes.
// A tiny image can be rejected or described vaguely by otherwise vision-capable
// models. In particular, this used to cause false negatives for Grok models.
const visionProbeRedPNG = "iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAYAAACqaXHeAAAAY0lEQVR42u3QMREAAAgAoe9fWnN4MlCApuazBAgQIECAAAECBAgQIECAAAECBAgQIECAAAECBAgQIECAAAECBAgQIECAAAECBAgQIECAAAECBAgQIECAAAECBAgQIECAgPsBC0OI4dLW/6NFAAAAAElFTkSuQmCC"

const visionProbeRedPNGSHA256 = "4531ed25a470b38525b3a3ffd65c0fbeda0ab4c1527ac79783b197382a44315b"

func validVisionProbeImage(imgB64 string) bool {
	decoded, err := base64.StdEncoding.DecodeString(imgB64)
	if err != nil {
		return false
	}
	return fmt.Sprintf("%x", sha256.Sum256(decoded)) == visionProbeRedPNGSHA256
}

func visionProbePrompt() string {
	return "What color is this image? Reply with one color word. If you cannot see the image, say exactly: no image"
}

func probeVisionOpenAI(cfg corelib.MaclawLLMConfig, imgB64 string) bool {
	return probeVisionOpenAIResult(cfg, imgB64) == visionProbeSupported
}

func probeVisionOpenAIResult(cfg corelib.MaclawLLMConfig, imgB64 string) visionProbeResult {
	return probeVisionOpenAIContext(context.Background(), cfg, imgB64)
}

func probeVisionOpenAIContext(ctx context.Context, cfg corelib.MaclawLLMConfig, imgB64 string) visionProbeResult {
	messages := []interface{}{
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": visionProbePrompt()},
				map[string]interface{}{
					"type": "image_url",
					"image_url": map[string]interface{}{
						"url": "data:image/png;base64," + imgB64,
					},
				},
			},
		},
	}
	client := maclawLLMSharedClient(35 * time.Second)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "vision-probe"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, 30*time.Second)
	if err != nil {
		log.Printf("[LLM] vision probe OpenAI error: %v", err)
		return classifyVisionProbeError(err)
	}
	if resp == nil {
		return visionProbeInconclusive
	}
	result := classifyVisionProbeResponse(resp.Content)
	if result != visionProbeSupported && resp.Content != "" {
		log.Printf("[LLM] vision probe OpenAI: model replied %q, looksLikeVision=false", truncateForLog(resp.Content, 120))
	}
	return result
}

// looksLikeVisionResponse checks whether the model's reply indicates it actually
// "saw" the test image.  The probe sends a solid-red image and asks for the colour.
//
// Two-layer detection:
//  1. Positive signal: the reply identifies a colour or a red colour value → the
//     model perceived the image and attempted to describe it. Some models use a
//     hex/RGB value or a shade name instead of the word "red".
//  2. Negative signal: the reply says "no image" / "can't see" / "没有图片" etc.
//     → the model did NOT receive or process the image data.
//
// Result: positive && !negative → true (supports vision).
func looksLikeVisionResponse(content string) bool {
	if reportsNoImage(content) {
		return false
	}
	lower := strings.ToLower(content)

	// Positive signals: model names the red probe colour or a close red shade.
	// Restrict this to red-family answers: accepting arbitrary colour words can
	// turn a hallucinated answer (for example "blue") into a false positive.
	colours := []string{
		"red", "scarlet", "crimson", "vermilion", "maroon", "ruby", "burgundy",
		"红", "赤", "朱",
	}
	for _, c := range colours {
		if strings.Contains(lower, c) {
			return true
		}
	}

	// Some vision models (notably Grok) answer in a technical form such as
	// "#FF0000" or "RGB(255, 0, 0)" rather than spelling out the colour name.
	// These are strong positive signals for this known pure-red probe image.
	for _, value := range []string{
		"#ff0000", "ff0000", "rgb(255,0,0)", "rgb(255, 0, 0)", "rgb(255, 0, 0,", "255,0,0", "255, 0, 0",
	} {
		if strings.Contains(lower, value) {
			return true
		}
	}

	return false
}

func reportsNoImage(content string) bool {
	lower := strings.ToLower(content)
	negatives := []string{
		"no image", "don't see", "can't see", "cannot see",
		"not see", "no picture", "not provided", "not attached",
		"don't view", "can't view", "cannot view", "text-only model", "text only model",
		"没有图片", "看不到", "无法看到", "未提供", "没有提供",
		"no visual", "not visible",
	}
	for _, neg := range negatives {
		if strings.Contains(lower, neg) {
			return true
		}
	}
	return false
}

func classifyVisionProbeResponse(content string) visionProbeResult {
	if looksLikeVisionResponse(content) {
		return visionProbeSupported
	}
	if reportsNoImage(content) {
		return visionProbeUnsupported
	}
	return visionProbeInconclusive
}

// classifyVisionProbeError distinguishes an explicit upstream image rejection
// from a retryable transport/protocol failure. Only the former may clear a
// previously saved SupportsVision value.
func classifyVisionProbeError(err error) visionProbeResult {
	var httpErr *llm.HTTPStatusError
	if !errors.As(err, &httpErr) || httpErr == nil {
		return visionProbeInconclusive
	}
	return classifyVisionProbeHTTPFailure(httpErr.StatusCode, httpErr.Body)
}

func classifyVisionProbeHTTPFailure(statusCode int, body []byte) visionProbeResult {
	// Authentication, permission, quota and routing failures can mention images
	// while still being unrelated to the model's capability. Only request-shape
	// statuses are safe to interpret as an explicit image-input rejection.
	if statusCode != http.StatusBadRequest && statusCode != http.StatusUnprocessableEntity {
		return visionProbeInconclusive
	}
	// A thinking-off refusal is not an image-capability answer. Gateways echo
	// the request, so image_url plus 不支持 would otherwise clear SupportsVision.
	if _, rejected := corelib.ThinkingOffRejectedEffort(string(body)); rejected {
		return visionProbeInconclusive
	}
	message := strings.ToLower(string(body))
	// Require both an image/vision reference and an explicit capability rejection
	// so ordinary malformed-request errors are still treated as inconclusive.
	hasImageReference := strings.Contains(message, "image") || strings.Contains(message, "vision") ||
		strings.Contains(message, "图片") || strings.Contains(message, "图像")
	hasRejection := strings.Contains(message, "not support") || strings.Contains(message, "unsupported") ||
		strings.Contains(message, "does not support") || strings.Contains(message, "doesn't support") ||
		strings.Contains(message, "cannot process") || strings.Contains(message, "not enabled") ||
		strings.Contains(message, "disabled") || strings.Contains(message, "unavailable") ||
		strings.Contains(message, "不支持") || strings.Contains(message, "无法处理")
	if hasImageReference && hasRejection {
		return visionProbeUnsupported
	}
	return visionProbeInconclusive
}

func probeVisionAnthropic(cfg corelib.MaclawLLMConfig, imgB64 string) bool {
	return probeVisionAnthropicResult(cfg, imgB64) == visionProbeSupported
}

func probeVisionAnthropicResult(cfg corelib.MaclawLLMConfig, imgB64 string) visionProbeResult {
	return probeVisionAnthropicContext(context.Background(), cfg, imgB64)
}

func probeVisionAnthropicContext(ctx context.Context, cfg corelib.MaclawLLMConfig, imgB64 string) visionProbeResult {
	cfg.Protocol = "anthropic"
	messages := []interface{}{
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": visionProbePrompt()},
				map[string]interface{}{
					"type": "image",
					"source": map[string]interface{}{
						"type":       "base64",
						"media_type": "image/png",
						"data":       imgB64,
					},
				},
			},
		},
	}
	client := maclawLLMSharedClient(35 * time.Second)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "vision-probe"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, 30*time.Second)
	if err != nil {
		log.Printf("[LLM] vision probe Anthropic error: %v", err)
		return classifyVisionProbeError(err)
	}
	if resp == nil {
		return visionProbeInconclusive
	}
	result := classifyVisionProbeResponse(resp.Content)
	if result != visionProbeSupported && resp.Content != "" {
		log.Printf("[LLM] vision probe Anthropic: model replied %q, looksLikeVision=false", truncateForLog(resp.Content, 120))
	}
	return result
}

// probeVisionResponsesAPI sends the red probe PNG via the Responses API format
// and returns true if the model responds with a vision-aware answer.
func probeVisionResponsesAPI(baseURL, key, model, userAgent string) bool {
	return probeVisionResponsesAPIWithConfig(corelib.MaclawLLMConfig{
		URL: baseURL, Key: key, Model: model, AgentType: userAgent, WireAPI: "responses",
	})
}

func probeVisionResponsesAPIWithConfig(probeCfg corelib.MaclawLLMConfig) bool {
	return probeVisionResponsesAPIResult(probeCfg) == visionProbeSupported
}

func probeVisionResponsesAPIResult(probeCfg corelib.MaclawLLMConfig) visionProbeResult {
	return probeVisionResponsesAPIContext(context.Background(), probeCfg)
}

func probeVisionResponsesAPIContext(ctx context.Context, probeCfg corelib.MaclawLLMConfig) visionProbeResult {
	client := maclawLLMSharedClient(35 * time.Second)
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ctx = llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "vision-probe"})
	lease, trace, acquireErr := acquireLLMSchedulerLease(ctx)
	if acquireErr != nil {
		log.Printf("[LLM] vision probe ResponsesAPI scheduler error: %v", acquireErr)
		return visionProbeInconclusive
	}
	defer lease.Release()
	scheduledCtx, scheduledCancel := context.WithCancel(ctx)
	lease.SetCancel(scheduledCancel)
	defer scheduledCancel()

	messages := []interface{}{map[string]interface{}{
		"role": "user",
		"content": []interface{}{
			map[string]interface{}{"type": "text", "text": visionProbePrompt()},
			map[string]interface{}{"type": "image_url", "image_url": map[string]interface{}{"url": "data:image/png;base64," + visionProbeRedPNG}},
		},
	}}
	// Text and vision probes run together, so a floor remembered by the text
	// probe is not yet visible to this request. Retry the refusal once here,
	// on the same lease, before the result is saved.
	for attempt := 0; attempt < 2; attempt++ {
		result, err := postVisionResponsesProbe(scheduledCtx, client, probeCfg, messages, trace)
		if err == nil {
			return result
		}
		if attempt == 0 {
			if next, ok := llm.ConfigAfterThinkingRejection(probeCfg, err); ok {
				probeCfg = next
				continue
			}
		}
		return result
	}
	return visionProbeInconclusive
}

// postVisionResponsesProbe sends one Responses vision check. A non-2xx
// response is returned with its body so a thinking-off refusal can be
// retried before the caller treats it as an image-capability answer.
func postVisionResponsesProbe(ctx context.Context, client *http.Client, probeCfg corelib.MaclawLLMConfig, messages []interface{}, trace llm.RequestTrace) (visionProbeResult, error) {
	if corelib.OpenCodeUsesResponsesAPI(probeCfg.URL, probeCfg.Model) {
		streamed, streamErr := llm.DoResponsesAPIRequestStream(ctx, probeCfg, messages, nil, client, nil, nil)
		globalLLMScheduler.ObserveResult(trace, streamErr)
		if streamErr != nil {
			var httpErr *llm.HTTPStatusError
			if errors.As(streamErr, &httpErr) && httpErr != nil {
				return classifyVisionProbeHTTPFailure(httpErr.StatusCode, httpErr.Body), streamErr
			}
			log.Printf("[LLM] vision probe ResponsesAPI error: %v", streamErr)
			return visionProbeInconclusive, nil
		}
		content := ""
		if streamed != nil && len(streamed.Choices) > 0 {
			content = streamed.Choices[0].Message.Content
		}
		return classifyVisionProbeResponse(content), nil
	}
	req, data, _, err := llm.NewResponsesAPIRequest(ctx, probeCfg, messages, llm.ResponsesAPIRequestOptions{
		Stream:    false,
		ExtraBody: map[string]interface{}{"store": false},
	})
	if err != nil {
		log.Printf("[LLM] vision probe ResponsesAPI request error: %v", err)
		return visionProbeInconclusive, nil
	}

	resp, err := llm.DoWithGzipFallback(client, req, data)
	globalLLMScheduler.ObserveResult(trace, err)
	if err != nil {
		log.Printf("[LLM] vision probe ResponsesAPI error: %v", err)
		return visionProbeInconclusive, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		log.Printf("[LLM] vision probe ResponsesAPI: HTTP %d request=%s", resp.StatusCode, llm.SummarizeOpenAIChatRequestBody(data))
		httpErr := &llm.HTTPStatusError{StatusCode: resp.StatusCode, Body: append([]byte(nil), body...)}
		globalLLMScheduler.ObserveResult(trace, httpErr)
		return classifyVisionProbeHTTPFailure(resp.StatusCode, body), httpErr
	}

	parsed, err := llm.ParseNonStreamResponsesAPIResponse(resp)
	globalLLMScheduler.ObserveResult(trace, err)
	if err != nil || len(parsed.Choices) == 0 {
		return visionProbeInconclusive, nil
	}
	content := parsed.Choices[0].Message.Content
	result := classifyVisionProbeResponse(content)
	if result != visionProbeSupported && content != "" {
		log.Printf("[LLM] vision probe ResponsesAPI: model replied %q, looksLikeVision=false", truncateForLog(content, 120))
	}
	return result, nil
}

// saveVisionProbeResultForProvider persists a vision probe result for the
// provider that was tested, regardless of which provider is currently selected.
func (a *App) saveVisionProbeResultForProvider(providerName, model string, supportsVision bool) error {
	return a.saveVisionProbeResult("", providerName, model, supportsVision)
}

func canonicalMaclawLLMProviderDisplayName(name string) string {
	return strings.TrimSpace(canonicalVolcengineTokenPlanProviderName(canonicalHubServiceProviderName(name)))
}

func visionProbeProviderMatchID(provider corelib.MaclawLLMProvider, providerID string) bool {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return false
	}
	if maclawLLMProviderIDForRead(provider) == providerID {
		return true
	}
	if corelib.MaclawLLMLegacyProviderID(provider.Name) == providerID {
		return true
	}
	canonical := canonicalMaclawLLMProviderDisplayName(provider.Name)
	return canonical != "" && corelib.MaclawLLMLegacyProviderID(canonical) == providerID
}

func visionProbeProviderMatchName(provider corelib.MaclawLLMProvider, providerName string) bool {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(provider.Name), providerName) {
		return true
	}
	canonical := canonicalMaclawLLMProviderDisplayName(provider.Name)
	return canonical != "" && strings.EqualFold(canonical, providerName)
}

func (a *App) saveVisionProbeResult(providerID, providerName, model string, supportsVision bool) error {
	providerID = strings.TrimSpace(providerID)
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	if providerID == "" && providerName == "" {
		return fmt.Errorf("provider is required")
	}
	if model == "" {
		return fmt.Errorf("model is required")
	}
	providerFound := false
	_, err := a.PatchConfigIfChanged(func(cfg *corelib.AppConfig) bool {
		idx := -1
		if providerID != "" {
			for i := range cfg.MaclawLLMProviders {
				if visionProbeProviderMatchID(cfg.MaclawLLMProviders[i], providerID) {
					idx = i
					break
				}
			}
		}
		if idx < 0 && providerName != "" {
			for i := range cfg.MaclawLLMProviders {
				if visionProbeProviderMatchName(cfg.MaclawLLMProviders[i], providerName) {
					idx = i
					break
				}
			}
		}
		if idx < 0 {
			return false
		}
		providerFound = true
		provider := &cfg.MaclawLLMProviders[idx]
		beforeTested := append([]string(nil), provider.VisionTestedModels...)
		beforeVision := append([]string(nil), provider.VisionModels...)
		beforeSupports := provider.SupportsVision
		markMaclawLLMProviderVisionTested(provider, model, supportsVision)
		if reflect.DeepEqual(provider.VisionTestedModels, beforeTested) &&
			reflect.DeepEqual(provider.VisionModels, beforeVision) &&
			provider.SupportsVision == beforeSupports {
			return false
		}
		return true
	})
	if err != nil {
		return fmt.Errorf("save vision probe result: %w", err)
	}
	if !providerFound {
		label := providerName
		if label == "" {
			label = providerID
		}
		return fmt.Errorf("provider %q not found", label)
	}
	if supportsVision {
		// A fresh positive verdict re-arms runtime-rejection recording for
		// this model; the dedupe entry from an earlier refusal must not
		// silence it forever.
		clearVisionRuntimeEvidencePending(providerID, providerName, model)
	}
	return nil
}

// normalizeThinkingModeSetting normalizes a user-supplied thinking level to
// the persisted spelling: "" (auto), "low", "high", "max", or "none".
func normalizeThinkingModeSetting(v string) string {
	return corelib.NormalizeGlobalThinkingMode(v)
}

// effectiveThinkingModeSetting is the level the settings UI shows.
func effectiveThinkingModeSetting(setting string) string {
	return corelib.EffectiveGlobalThinkingMode(setting)
}

// withGlobalThinkingMode applies the global thinking level to a materialized
// LLM config. Auto leaves ordinary providers alone. Always-on models that
// reject thinking off are coerced to their cheapest legal effort.
func (a *App) withGlobalThinkingMode(cfg corelib.MaclawLLMConfig) corelib.MaclawLLMConfig {
	appCfg, err := a.peekOrLoadConfig()
	if err != nil {
		return cfg
	}
	return corelib.ApplyGlobalThinkingLevel(cfg, appCfg.MaclawLLMThinkingMode)
}

// maclawLLMConfigForMutation returns the complete current configuration. It
// uses the established mutation-side clone path rather than the deliberately
// slim public snapshot, which is important during early startup and tests.
func (a *App) maclawLLMConfigForMutation() (corelib.AppConfig, error) {
	a.configMu.Lock()
	cfg, err := a.getConfigForMutationLocked()
	a.unlockConfigAbort(cfg)
	return cfg, err
}

// GetMaclawLLMThinkingMode returns the global thinking level: auto, low,
// high, max, or none. Unset is auto.
func (a *App) GetMaclawLLMThinkingMode() string {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return "auto"
	}
	return effectiveThinkingModeSetting(cfg.MaclawLLMThinkingMode)
}

// SetMaclawLLMThinkingMode persists the global thinking level. auto stores
// unset. Legacy enabled/on stores high, and disabled/off stores none.
func (a *App) SetMaclawLLMThinkingMode(mode string) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"maclaw_llm_thinking_mode": normalizeThinkingModeSetting(mode)})
	return err
}

// GetMaclawAgentMaxIterations returns the configured max agent iterations.
//   - positive value: use that as the limit
//   - -1 or 0 (not configured): unlimited → return 0
func (a *App) GetMaclawAgentMaxIterations() int {
	cfg, err := a.peekOrLoadConfig()
	if err != nil || cfg.MaclawAgentMaxIterations <= 0 {
		return config.MaxAgentIterationsCap // not configured → default 300
	}
	return cfg.MaclawAgentMaxIterations
}

// SetMaclawAgentMaxIterations persists the max agent iterations setting.
//   - n > 0: fixed limit
//   - n == 0: unlimited (stored as -1 internally)
//   - n < 0: also unlimited (stored as 0 internally, treated same as not configured)
func (a *App) SetMaclawAgentMaxIterations(n int) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"maclaw_agent_max_iterations": n})
	return err
}

func (a *App) GetSubAgentConcurrency() int {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return corelib.DefaultSubAgentConcurrency
	}
	return corelib.NormalizeSubAgentConcurrency(cfg.SubAgentConcurrency)
}

func (a *App) SetSubAgentConcurrency(n int) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"subagent_concurrency": n})
	return err
}

// MaclawLLMStatus represents the online/offline status of the MaClaw LLM agent.
type MaclawLLMStatus struct {
	Online     bool   `json:"online"`
	Configured bool   `json:"configured"`
	Error      string `json:"error,omitempty"`
}

type MobileLLMQRCodeSession struct {
	Status    string `json:"status"`
	SessionID string `json:"session_id"`
	ExpiresAt string `json:"expires_at"`
	QRPayload string `json:"qr_payload"`
}

// maclawLLMPingClient is a shared HTTP client for lightweight LLM pings.
// Reusing the client enables TCP connection pooling across periodic pings.
var maclawLLMPingClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		Proxy:               llmOrEnvProxy,
		TLSHandshakeTimeout: 8 * time.Second,
	},
}

// PingMaclawLLM performs a lightweight connectivity check against the
// configured LLM endpoint.  It first tries GET /models (free, no tokens
// consumed).  If that fails it falls back to a HEAD request on the
// chat completions path.
//
// All requests carry the configured User-Agent so LLM providers can recognise
// the client for coding-plan eligibility.
func (a *App) PingMaclawLLM() MaclawLLMStatus {
	if err := a.ensureOAuthToken(); err != nil {
		return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}
	}
	cfg := a.GetMaclawLLMConfig()
	if err := a.ensureCodeGenTokenForProvider(cfg.ProviderID); err != nil {
		return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}
	}

	return a.pingResolvedMaclawLLMConfig(a.GetMaclawLLMConfig())
}

// pingResolvedMaclawLLMConfig is the compatibility probe implementation for
// one already-resolved profile. Unlike PingMaclawLLM it does not select a
// profile or refresh an unrelated provider's credentials.
func (a *App) pingResolvedMaclawLLMConfig(llmCfg corelib.MaclawLLMConfig) MaclawLLMStatus {
	return a.pingResolvedMaclawLLMConfigWithAuthStatus(llmCfg, false)
}

// pingResolvedMaclawLLMConfigWithAuthStatus keeps PingMaclawLLM's legacy
// reachability semantics (a 4xx endpoint is reachable) while allowing the
// profile-health surface to classify explicit authentication rejection as
// unavailable. Network and 5xx failures remain retryable in both paths.
func (a *App) pingResolvedMaclawLLMConfigWithAuthStatus(llmCfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) MaclawLLMStatus {
	baseURL := strings.TrimRight(strings.TrimSpace(llmCfg.URL), "/")
	model := strings.TrimSpace(llmCfg.Model)
	if baseURL == "" || model == "" {
		return MaclawLLMStatus{Online: false, Configured: false}
	}

	key := strings.TrimSpace(llmCfg.Key)
	protocol := strings.TrimSpace(llmCfg.Protocol)
	if isACPLLMConfig(llmCfg) {
		if _, _, _, err := resolveACPProviderSpec(llmCfg); err != nil {
			return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}
		}
		return MaclawLLMStatus{Online: true, Configured: true}
	}
	ua := llmCfg.UserAgent()
	log.Printf("[LLM] PingMaclawLLM: agent_type=%q user_agent=%q", llmCfg.AgentType, ua)

	if protocol == "anthropic" {
		probeCfg := llmCfg
		probeCfg.URL = baseURL
		probeCfg.Key = key
		probeCfg.Model = model
		probeCfg.Protocol = "anthropic"
		probeCfg.AgentType = ua
		online, err := maclawAnthropicProbe(probeCfg)
		if err == nil {
			return MaclawLLMStatus{Online: online, Configured: true}
		}
		if authenticationFailuresAreOffline && isMaclawLLMAuthenticationError(err) {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}
	}

	if workbuddy.Matches(llmCfg) {
		return a.pingWithOAuth401Retry(llmCfg, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
			return pingWorkBuddyAttempt(cfg, authenticationFailuresAreOffline)
		})
	}

	if profile, ok := trae.ProfileByName(llmCfg.ProviderName); ok {
		return a.pingWithOAuth401Retry(llmCfg, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
			return pingTraeAttempt(profile, cfg, authenticationFailuresAreOffline)
		})
	}
	if profile, ok := trae.ProfileByChatHost(llmCfg.URL); ok {
		return a.pingWithOAuth401Retry(llmCfg, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
			return pingTraeAttempt(profile, cfg, authenticationFailuresAreOffline)
		})
	}
	if devecocode.Matches(llmCfg.ProviderName, baseURL) {
		return a.pingWithOAuth401Retry(llmCfg, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
			return pingDevEcoCodeAttempt(cfg, authenticationFailuresAreOffline)
		})
	}
	if googleaiultra.Matches(llmCfg.ProviderName, llmCfg.Protocol, baseURL) {
		return a.pingGeminiUltra(llmCfg)
	}
	if lobsterai.IsProviderName(llmCfg.ProviderName) || lobsterai.IsAPIBase(llmCfg.URL) {
		return a.pingWithOAuth401Retry(llmCfg, func(cfg corelib.MaclawLLMConfig) (MaclawLLMStatus, bool) {
			return pingLobsterAIAttempt(cfg, authenticationFailuresAreOffline)
		})
	}
	if cursorcode.Matches(llmCfg.ProviderName, baseURL) {
		return MaclawLLMStatus{Online: false, Configured: true, Error: llm.CursorChatUnsupportedMessage}
	}

	probeBaseURL := normalizeOpenAIProbeBaseURL(baseURL, ua)
	probeCfg := llmCfg
	probeCfg.URL = probeBaseURL
	probeCfg.Key = key
	probeCfg.Model = model
	probeCfg.Protocol = protocol
	var err2 error
	for _, endpoint := range openAIModelsEndpointCandidates(probeBaseURL, protocol) {
		statusCode, body, probeErr := maclawLLMProbeStatusBody(http.MethodGet, endpoint, probeCfg)
		if probeErr == nil {
			if authenticationFailuresAreOffline {
				if status, ok := maclawLLMLimitStatus(statusCode, body); ok {
					return status
				}
				if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
					return MaclawLLMStatus{Online: false, Configured: true, Error: fmt.Sprintf("HTTP %d", statusCode)}
				}
			}
			return MaclawLLMStatus{Online: true, Configured: true}
		}
		err2 = probeErr
	}

	statusCode, body, err2 := maclawLLMProbeStatusBody(http.MethodHead, llm.BuildOpenAIChatCompletionsEndpoint(probeBaseURL), probeCfg)
	if err2 == nil {
		if authenticationFailuresAreOffline {
			if status, ok := maclawLLMLimitStatus(statusCode, body); ok {
				return status
			}
			if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
				return MaclawLLMStatus{Online: false, Configured: true, Error: fmt.Sprintf("HTTP %d", statusCode)}
			}
		}
		return MaclawLLMStatus{Online: true, Configured: true}
	}

	return MaclawLLMStatus{Online: false, Configured: true, Error: err2.Error()}
}

func (a *App) pingWithOAuth401Retry(cfg corelib.MaclawLLMConfig, probe func(corelib.MaclawLLMConfig) (MaclawLLMStatus, bool)) MaclawLLMStatus {
	status, authErr := probe(cfg)
	if !authErr || a == nil || !isOAuthOrSSOLlmConfig(cfg) {
		return status
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	refreshed, rotated := a.refreshLLMConfigAfterAuthErrorCtx(ctx, cfg)
	if !rotated {
		return status
	}
	status, _ = probe(refreshed)
	return status
}

// pingTrae probes the realm catalog endpoint: the chat host has no OpenAI
// /models route, so the SOLO catalog answers "online" the way pingWorkBuddy
// reads the WorkBuddy /v3/config.
func pingTrae(profile trae.Profile, cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) MaclawLLMStatus {
	status, _ := pingTraeAttempt(profile, cfg, authenticationFailuresAreOffline)
	return status
}

func pingTraeAttempt(profile trae.Profile, cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) (MaclawLLMStatus, bool) {
	if strings.TrimSpace(cfg.Key) == "" {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, false
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: "missing access token"}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	models, err := trae.ProbeModels(ctx, profile, cfg.Key, cfg.TraeMachineID, cfg.TraeDeviceID)
	if err == nil && len(models) > 0 {
		return MaclawLLMStatus{Online: true, Configured: true}, false
	}
	if err == nil {
		err = fmt.Errorf("%s 模型目录为空", profile.Name)
	}
	if isMaclawLLMAuthenticationError(err) {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
		}
		return MaclawLLMStatus{Online: true, Configured: true}, true
	}
	return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}, false
}

// pingDevEcoCode probes the account model catalog; auth failures stay
// "online" under the same convention pingLobsterAI uses.
func pingDevEcoCode(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) MaclawLLMStatus {
	status, _ := pingDevEcoCodeAttempt(cfg, authenticationFailuresAreOffline)
	return status
}

func pingDevEcoCodeAttempt(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) (MaclawLLMStatus, bool) {
	if strings.TrimSpace(cfg.Key) == "" {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, false
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: "missing access token"}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	models, err := devecocode.ListModels(ctx, cfg.Key)
	if err == nil && len(models) > 0 {
		return MaclawLLMStatus{Online: true, Configured: true}, false
	}
	if err == nil {
		err = fmt.Errorf("%s 模型目录为空", devecocode.Name)
	}
	if isMaclawLLMAuthenticationError(err) {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
		}
		return MaclawLLMStatus{Online: true, Configured: true}, true
	}
	return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}, false
}

// pingLobsterAI probes the remote model catalog; auth failures stay "online"
// under the same convention pingWorkBuddy uses.
func pingLobsterAI(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) MaclawLLMStatus {
	status, _ := pingLobsterAIAttempt(cfg, authenticationFailuresAreOffline)
	return status
}

func pingLobsterAIAttempt(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) (MaclawLLMStatus, bool) {
	if strings.TrimSpace(cfg.Key) == "" {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, false
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: "missing access token"}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	models, err := lobsterai.ListModels(ctx, cfg.Key)
	if err == nil && len(models) > 0 {
		return MaclawLLMStatus{Online: true, Configured: true}, false
	}
	if err == nil {
		err = fmt.Errorf("%s 模型目录为空", lobsterai.Name)
	}
	if isMaclawLLMAuthenticationError(err) {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
		}
		return MaclawLLMStatus{Online: true, Configured: true}, true
	}
	return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}, false
}

func pingWorkBuddy(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) MaclawLLMStatus {
	status, _ := pingWorkBuddyAttempt(cfg, authenticationFailuresAreOffline)
	return status
}

func pingWorkBuddyAttempt(cfg corelib.MaclawLLMConfig, authenticationFailuresAreOffline bool) (MaclawLLMStatus, bool) {
	profile, ok := workbuddy.ProfileByName(cfg.ProviderName)
	if !ok {
		profile, ok = workbuddy.ProfileByURL(cfg.URL)
	}
	if !ok {
		return MaclawLLMStatus{Online: false, Configured: true, Error: "unknown WorkBuddy provider"}, false
	}
	if strings.TrimSpace(cfg.Key) == "" {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, false
		}
		return MaclawLLMStatus{Online: false, Configured: true, Error: "missing access token"}, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_, err := workbuddy.FetchModels(ctx, profile, workbuddy.AccountCredential{
		AccessToken:  cfg.Key,
		RefreshToken: cfg.WorkBuddyRefreshToken,
		UserID:       cfg.WorkBuddyUserID,
		EnterpriseID: cfg.WorkBuddyEnterpriseID,
		Domain:       cfg.WorkBuddyDomain,
	}, llmOrEnvProxy)
	if err == nil {
		return MaclawLLMStatus{Online: true, Configured: true}, false
	}
	if isWorkBuddyAuthError(err) {
		if authenticationFailuresAreOffline {
			return MaclawLLMStatus{Online: false, Configured: true, Error: "authentication failed"}, true
		}
		return MaclawLLMStatus{Online: true, Configured: true}, true
	}
	return MaclawLLMStatus{Online: false, Configured: true, Error: err.Error()}, false
}

func isWorkBuddyAuthError(err error) bool {
	message := strings.ToLower(fmt.Sprint(err))
	return strings.Contains(message, "http 401") || strings.Contains(message, "http 403") || strings.Contains(message, "missing access token")
}

func isMaclawLLMAuthenticationError(err error) bool {
	message := strings.ToLower(fmt.Sprint(err))
	return strings.Contains(message, "401") || strings.Contains(message, "403") || strings.Contains(message, "unauthorized") || strings.Contains(message, "forbidden")
}

// maclawLLMProfileHealthFromPing converts compatibility ping output into the
// intentionally small UI contract. Raw endpoint errors must not cross this
// boundary because the panel/sidebar are broadly visible UI surfaces.
func maclawLLMProfileHealthFromPing(status MaclawLLMStatus) maclawLLMProfileHealthRecord {
	record := maclawLLMProfileHealthRecord{CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	if !status.Configured {
		record.Health = "invalid"
		record.ReasonCode = "invalid_configuration"
		return record
	}
	if status.Online {
		record.Health = "configured"
		return record
	}
	// A limit is checked before the authentication check: a Hub quota
	// denial answers 403, and a reader that only looks at the status would
	// tell the person their key is broken while the real cause is an empty
	// quota.
	if reason, ok := llmreason.ClassifyText(status.Error); ok {
		record.Health = "unverified"
		record.ReasonCode = reason.Code
		return record
	}
	message := strings.ToLower(status.Error)
	if strings.Contains(message, "401") || strings.Contains(message, "403") || strings.Contains(message, "auth") || strings.Contains(message, "token") {
		record.Health = "unavailable"
		record.ReasonCode = "authentication_failed"
		return record
	}
	// Timeouts, DNS errors and transient upstream failures are deliberately not
	// called unavailable. The user can retry without being told their other
	// profile is broken.
	record.Health = "unverified"
	record.ReasonCode = "probe_retryable"
	return record
}

// RefreshMaclawLLMProfileHealth probes assistant and independent coding
// selections and returns the same non-sensitive panel state used by the UI.
// Coding that follows assistant never sends a duplicate request: its health is
// projected from assistant by GetMaclawLLMProfilePanelState.
func (a *App) RefreshMaclawLLMProfileHealth() (MaclawLLMProfilePanelState, error) {
	if a == nil {
		return MaclawLLMProfilePanelState{}, fmt.Errorf("app is unavailable")
	}
	// A profile probe can perform token refresh plus a 10-second network check
	// for each independent profile. Serialize it so a quick-save refresh and
	// the periodic poll do not issue the same requests concurrently.
	a.llmProfileHealthProbeMu.Lock()
	defer a.llmProfileHealthProbeMu.Unlock()

	assistant, assistantErr := a.ResolveMaclawLLMProfile(maclawLLMProfileAssistant)
	if assistantErr != nil {
		// The read model can still safely present invalid/unverified summaries
		// for a broken assistant selection; do not make the whole sidebar vanish.
		return a.GetMaclawLLMProfilePanelState()
	}
	// Resolve first, probe second. A concurrent save changes the effective key,
	// so its new summary remains unverified rather than receiving this stale
	// result when we read the state again below.
	if err := a.ensureOAuthTokenForProvider(assistant.ProviderID); err != nil {
		a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileAssistant, assistant, maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: err.Error()}))
	} else if err := a.ensureCodeGenTokenForProvider(assistant.ProviderID); err != nil {
		a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileAssistant, assistant, maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: err.Error()}))
	} else {
		// Re-resolve the assistant rather than using GetMaclawLLMConfig so this
		// helper remains correct even if the legacy projection changes mid-probe.
		if refreshed, resolveErr := a.ResolveMaclawLLMProfile(maclawLLMProfileAssistant); resolveErr == nil {
			assistant = refreshed
		}
		assistantStatus := a.pingResolvedMaclawLLMConfigWithAuthStatus(assistant, true)
		a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileAssistant, assistant, maclawLLMProfileHealthFromPing(assistantStatus))
	}
	// The assistant probe may take seconds. Re-read the profile shape before
	// deciding whether coding is independent, otherwise a just-saved switch to
	// "follow assistant" can trigger an unnecessary duplicate probe (and the
	// inverse switch would wait an extra polling cycle for coding health).
	state, err := a.GetMaclawLLMProfilePanelState()
	if err != nil {
		return MaclawLLMProfilePanelState{}, err
	}
	if maclawLLMProfileAssigned(state.Profiles.CodingImplement) {
		coding, err := a.ResolveMaclawLLMProfile(maclawLLMProfileCoding)
		if err == nil {
			if err := a.ensureOAuthTokenForProvider(coding.ProviderID); err != nil {
				a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileCoding, coding, maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: err.Error()}))
			} else if err := a.ensureCodeGenTokenForProvider(coding.ProviderID); err != nil {
				a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileCoding, coding, maclawLLMProfileHealthFromPing(MaclawLLMStatus{Configured: true, Error: err.Error()}))
			} else {
				// Re-resolve after a possible OAuth refresh so the probe uses the
				// refreshed credential store value for this profile only.
				if refreshed, resolveErr := a.ResolveMaclawLLMProfile(maclawLLMProfileCoding); resolveErr == nil {
					coding = refreshed
				}
				codingStatus := a.pingResolvedMaclawLLMConfigWithAuthStatus(coding, true)
				a.setMaclawLLMProfileHealthIfCurrent(maclawLLMProfileCoding, coding, maclawLLMProfileHealthFromPing(codingStatus))
			}
		}
	}
	// Health is returned directly to the probing caller. Do not broadcast an
	// event here: App owns the periodic refresh, and an event fan-out on every
	// probe creates needless runtime traffic without changing any assignment.
	return a.GetMaclawLLMProfilePanelState()
}

func normalizeOpenAIProbeBaseURL(baseURL, userAgent string) string {
	return corelib.NormalizeGLMCodingPlanOpenAIBaseURL(baseURL, userAgent)
}

func (a *App) CreateMobileLLMDesktopQRSession(name, providerURL, key, model string, models []string, protocol string) (MobileLLMQRCodeSession, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return MobileLLMQRCodeSession{}, err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
	viewerToken := strings.TrimSpace(cfg.RemoteViewerToken)
	if hubURL == "" || viewerToken == "" {
		return MobileLLMQRCodeSession{}, fmt.Errorf("MaClaw Hub login is required before creating a mobile LLM QR code")
	}
	body, err := json.Marshal(map[string]any{
		"name":     strings.TrimSpace(name),
		"url":      strings.TrimSpace(providerURL),
		"key":      strings.TrimSpace(key),
		"model":    strings.TrimSpace(model),
		"models":   models,
		"protocol": strings.TrimSpace(protocol),
	})
	if err != nil {
		return MobileLLMQRCodeSession{}, err
	}
	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/mobile/llm/desktop-qr-sessions", bytes.NewReader(body))
	if err != nil {
		return MobileLLMQRCodeSession{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp, err := maclawLLMPingClient.Do(req)
	if err != nil {
		return MobileLLMQRCodeSession{}, fmt.Errorf("create mobile LLM QR session failed: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return MobileLLMQRCodeSession{}, fmt.Errorf("create mobile LLM QR session failed: HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var session MobileLLMQRCodeSession
	if err := json.Unmarshal(data, &session); err != nil {
		return MobileLLMQRCodeSession{}, fmt.Errorf("decode mobile LLM QR session: %w", err)
	}
	if strings.TrimSpace(session.QRPayload) == "" {
		return MobileLLMQRCodeSession{}, fmt.Errorf("Hub did not return a mobile LLM QR payload")
	}
	return session, nil
}

func (a *App) CreateMobileAuthDesktopQRSession() (MobileLLMQRCodeSession, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return MobileLLMQRCodeSession{}, err
	}
	hubURL := strings.TrimRight(strings.TrimSpace(cfg.RemoteHubURL), "/")
	viewerToken := strings.TrimSpace(cfg.RemoteViewerToken)
	// No bound-phone requirement here: the QR logs the mobile app into this
	// already-registered Hub account, which works for email-only accounts too.
	if hubURL == "" || viewerToken == "" || strings.TrimSpace(cfg.RemoteMachineID) == "" || strings.TrimSpace(cfg.RemoteMachineToken) == "" {
		return MobileLLMQRCodeSession{}, fmt.Errorf("MaClaw Hub registration is required before creating a mobile authentication QR code")
	}

	req, err := http.NewRequest(http.MethodPost, hubURL+"/api/mobile/auth/desktop-qr-sessions", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		return MobileLLMQRCodeSession{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+viewerToken)
	resp, err := maclawLLMPingClient.Do(req)
	if err != nil {
		return MobileLLMQRCodeSession{}, fmt.Errorf("create mobile authentication QR session failed: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return MobileLLMQRCodeSession{}, mobileAuthDesktopQRSessionHTTPError(resp.StatusCode, data)
	}
	var session MobileLLMQRCodeSession
	if err := json.Unmarshal(data, &session); err != nil {
		return MobileLLMQRCodeSession{}, fmt.Errorf("decode mobile authentication QR session: %w", err)
	}
	if strings.TrimSpace(session.QRPayload) == "" {
		return MobileLLMQRCodeSession{}, fmt.Errorf("Hub did not return a mobile authentication QR payload")
	}
	return session, nil
}

func mobileAuthDesktopQRSessionHTTPError(status int, body []byte) error {
	raw := strings.TrimSpace(string(body))
	switch {
	case status == http.StatusUnauthorized:
		return fmt.Errorf("MaClaw Hub login is required before creating a mobile authentication QR code")
	case status == http.StatusForbidden && strings.Contains(raw, "PHONE_IDENTITY_REQUIRED"):
		return fmt.Errorf("mobile authentication QR code requires a bound phone number")
	case status == http.StatusNotFound:
		return fmt.Errorf("create mobile authentication QR session failed: Hub does not support mobile authentication QR (HTTP 404). Update/redeploy Hub and try again")
	default:
		if raw == "" {
			return fmt.Errorf("create mobile authentication QR session failed: HTTP %d", status)
		}
		return fmt.Errorf("create mobile authentication QR session failed: HTTP %d %s", status, raw)
	}
}

func openAIModelsEndpointCandidates(baseURL, protocol string) []string {
	return llm.BuildOpenAIModelsEndpointCandidates(baseURL, protocol)
}

func dedupeStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

// maclawLLMProbe sends a GET request to endpoint and returns true when the
// server responds with any 2xx/4xx status (proving it is reachable and the
// credentials are accepted or at least the server is alive).  Only network
// errors and 5xx are treated as "offline".
func maclawLLMProbe(endpoint string, cfg corelib.MaclawLLMConfig) (bool, error) {
	statusCode, err := maclawLLMProbeStatus(http.MethodGet, endpoint, cfg)
	if err != nil {
		return false, err
	}
	return statusCode < 500, nil
}

// maclawLLMProbeStatus retains the response classification needed by profile
// health without exposing raw responses or headers to callers.
func maclawLLMProbeStatus(method, endpoint string, cfg corelib.MaclawLLMConfig) (int, error) {
	statusCode, _, err := maclawLLMProbeStatusBody(method, endpoint, cfg)
	return statusCode, err
}

// maclawLLMProbeStatusBody keeps the response body so a refusal can be
// classified. A gateway that answers 429 has not run out of credit, it has
// refused the request, and the body says why. The body is read for the
// classification only: it is never logged, returned or persisted.
func maclawLLMProbeStatusBody(method, endpoint string, cfg corelib.MaclawLLMConfig) (int, []byte, error) {
	req, err := http.NewRequest(method, endpoint, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", cfg.UserAgent())
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	llm.ApplyProviderAuthHeaders(req, cfg)
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
	corelib.ApplyOpenCodeSessionHeader(req, cfg)

	resp, err := maclawLLMPingClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096)) // drain for conn reuse

	// 2xx or 4xx → server is alive (4xx = auth issue but reachable).
	// 5xx → server error, treat as offline.
	if resp.StatusCode < 500 {
		return resp.StatusCode, body, nil
	}
	return resp.StatusCode, body, fmt.Errorf("HTTP %d", resp.StatusCode)
}

// maclawLLMLimitStatus turns a refusal into a status the health surface can
// read. The cause travels in the error text, so one place classifies it and
// the reason code never has to be guessed from a status code alone.
func maclawLLMLimitStatus(statusCode int, body []byte) (MaclawLLMStatus, bool) {
	reason, ok := llm.LimitReasonFromResponse(statusCode, body)
	if !ok {
		return MaclawLLMStatus{}, false
	}
	return MaclawLLMStatus{Online: false, Configured: true, Error: fmt.Sprintf("HTTP %d: %s", statusCode, reason.Detail)}, true
}

// maclawAnthropicProbe verifies the configured Anthropic-compatible endpoint.
// It first tries GET {base}/v1/models — free, no tokens consumed — and only
// falls back to a tiny billable Messages request when the catalog route is
// absent or unusable, so a healthy endpoint costs the probe nothing.
func maclawAnthropicProbe(cfg corelib.MaclawLLMConfig) (bool, error) {
	// Strip any message-route suffix first: configs keep full endpoints like
	// ".../v1/messages", and appending /v1/models to that hits nothing.
	base := corelib.AnthropicBaseURL(cfg.URL)
	if base != "" {
		// AnthropicBaseURL already strips a trailing /v1, so the catalog
		// route is always {base}/v1/models.
		modelsEndpoint := base + "/v1/models"
		if req, reqErr := http.NewRequest(http.MethodGet, modelsEndpoint, nil); reqErr == nil {
			req.Header.Set("User-Agent", cfg.UserAgent())
			req.Header.Set("anthropic-version", "2023-06-01")
			corelib.SetAnthropicAuthHeaders(req, strings.TrimSpace(cfg.Key))
			llm.ApplyProviderAuthHeaders(req, cfg)
			corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, cfg.UserAgent())
			if resp, doErr := maclawLLMPingClient.Do(req); doErr == nil {
				code := resp.StatusCode
				_, _ = io.ReadAll(io.LimitReader(resp.Body, 1024)) // drain for conn reuse
				_ = resp.Body.Close()
				// Any non-auth <500 answer proves reachability (4xx = auth or
				// routing issue but the server is alive). 401/403 and 5xx fall
				// through to the Messages probe so the result keeps the same
				// authentication/server-failure signal it had before.
				if code != http.StatusUnauthorized && code != http.StatusForbidden && code < 500 {
					return true, nil
				}
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := llm.DoAnthropicRequestWithOptions(ctx, cfg, []interface{}{
		map[string]interface{}{"role": "user", "content": "ping"},
	}, nil, maclawLLMPingClient, llm.AnthropicMessagesRequestOptions{MaxTokens: 8})
	if err != nil {
		return false, fmt.Errorf("request failed: %w", err)
	}
	return resp != nil, nil
}

// GetLLMTrajectoryLogging returns the current trajectory logging toggle state.
func (a *App) GetLLMTrajectoryLogging() bool {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return false
	}
	return cfg.LLMTrajectoryLogging
}

// SetLLMTrajectoryLogging enables or disables LLM trajectory logging.
func (a *App) SetLLMTrajectoryLogging(enabled bool) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"llm_trajectory_logging": enabled})
	return err
}

// GetTrialReflectEnabled returns whether the assistant should use trial-and-reflect mode.
func (a *App) GetTrialReflectEnabled() bool {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return false
	}
	return cfg.TrialReflectEnabled
}

// SetTrialReflectEnabled enables or disables the assistant's trial-and-reflect mode.
func (a *App) SetTrialReflectEnabled(enabled bool) error {
	_, err := a.PatchConfigFields(map[string]interface{}{"trial_reflect_enabled": enabled})
	return err
}

// ---------------------------------------------------------------------------
// LLM Token Usage Statistics
// ---------------------------------------------------------------------------

// AccumulateLLMTokenUsage adds token counts for the given provider.
// Called internally after each LLM API call. Thread-safe via tokenUsageMu.
func (a *App) AccumulateLLMTokenUsage(providerName string, inputTokens, outputTokens int) {
	a.AccumulateLLMTokenUsageWithCache(providerName, inputTokens, outputTokens, 0, 0)
}

func maclawLLMUsageProviderName(app *App, llmCfg corelib.MaclawLLMConfig) string {
	if providerName := strings.TrimSpace(llmCfg.ProviderName); providerName != "" {
		return providerName
	}
	if app == nil {
		return ""
	}
	providers := app.GetMaclawLLMProviders()
	return strings.TrimSpace(providers.Current)
}

func maclawLLMUsagePricesFromConfig(cfg *corelib.AppConfig, providerName string) (float64, float64) {
	inputPrice, outputPrice, _, _ := maclawLLMUsagePricesWithCacheFromConfig(cfg, providerName)
	return inputPrice, outputPrice
}

func maclawLLMUsagePricesWithCacheFromConfig(cfg *corelib.AppConfig, providerName string) (float64, float64, float64, float64) {
	inputPrice := corelib.DefaultLLMInputPricePerMTokensRMB
	outputPrice := corelib.DefaultLLMOutputPricePerMTokensRMB
	cacheReadPrice := inputPrice / 10
	cacheWritePrice := inputPrice
	if cfg == nil {
		return inputPrice, outputPrice, cacheReadPrice, cacheWritePrice
	}
	providerName = strings.TrimSpace(providerName)
	for _, provider := range normalizeMaclawLLMProviders(cfg.MaclawLLMProviders) {
		if strings.EqualFold(strings.TrimSpace(provider.Name), providerName) {
			inputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.InputPricePerMTokensRMB, inputPrice)
			outputPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.OutputPricePerMTokensRMB, outputPrice)
			cacheReadPrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.CacheReadPricePerMTokensRMB, inputPrice/10)
			cacheWritePrice = corelib.NormalizeLLMTokenPricePerMTokensRMB(provider.CacheWritePricePerMTokensRMB, inputPrice)
			return inputPrice, outputPrice, cacheReadPrice, cacheWritePrice
		}
	}
	return inputPrice, outputPrice, cacheReadPrice, cacheWritePrice
}

// pendingLLMTokenDelta batches per-provider usage deltas so high-frequency LLM
// calls do not PatchConfig+AtomicWrite on every completion (was a major source
// of configMu / disk write storms that froze skills and settings UI).
type pendingLLMTokenDelta struct {
	IsProfile           bool
	IsTask              bool
	TaskKey             string
	Profile             string
	ProviderID          string
	ProviderDisplayName string
	FinalModel          string
	RouteSource         string
	InputTokens         int64
	OutputTokens        int64
	CachedInputTokens   int64
	CacheWriteTokens    int64
	Requests            int64
	CachedRequests      int64
	LocalCacheRequests  int64
	LocalCacheHits      int64
}

func maclawLLMProfileUsageKey(cfg corelib.MaclawLLMConfig) string {
	profile := strings.TrimSpace(cfg.Profile)
	providerID := strings.TrimSpace(cfg.ProviderID)
	model := strings.TrimSpace(cfg.Model)
	if profile == "" || providerID == "" || model == "" {
		return ""
	}
	return profile + "|" + providerID + "|" + model
}

// AccumulateLLMProfileTokenUsageWithCache records a request with immutable
// profile/provider/final-model attribution. It intentionally does not guess
// identity for legacy call sites; those continue to populate LLMTokenUsage.
func (a *App) AccumulateLLMProfileTokenUsageWithCache(cfg corelib.MaclawLLMConfig, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens int) {
	if inputTokens == 0 && outputTokens == 0 && cachedInputTokens == 0 && cacheWriteTokens == 0 {
		return
	}
	key := maclawLLMProfileUsageKey(cfg)
	if key == "" || isRemoteToolTokenUsageProvider(cfg.ProviderName) {
		return
	}
	a.tokenUsageMu.Lock()
	if a.tokenUsagePending == nil {
		a.tokenUsagePending = make(map[string]*pendingLLMTokenDelta)
	}
	key = "profile:" + key
	delta := a.tokenUsagePending[key]
	if delta == nil {
		delta = &pendingLLMTokenDelta{
			IsProfile: true,
			Profile:   strings.TrimSpace(cfg.Profile), ProviderID: strings.TrimSpace(cfg.ProviderID),
			ProviderDisplayName: strings.TrimSpace(cfg.ProviderName), FinalModel: strings.TrimSpace(cfg.Model),
			RouteSource: strings.TrimSpace(cfg.RouteSource),
		}
		a.tokenUsagePending[key] = delta
	}
	delta.InputTokens += int64(inputTokens)
	delta.OutputTokens += int64(outputTokens)
	delta.CachedInputTokens += int64(cachedInputTokens)
	delta.CacheWriteTokens += int64(cacheWriteTokens)
	delta.Requests++
	if cachedInputTokens > 0 {
		delta.CachedRequests++
	}
	a.scheduleTokenUsageFlushLocked()
	a.tokenUsageMu.Unlock()
	if a.ctx != nil {
		a.emitEvent("llm-token-usage-changed", key)
	}
}

const tokenUsageFlushInterval = 5 * time.Second

func pendingTaskTokenKey(taskKey string) string {
	return "task:" + taskKey
}

// AccumulateLLMTaskTokenUsageWithCache adds provider-reported token counts to
// the lifetime counter for one task (identified by projectPath). Deltas are
// coalesced in memory alongside provider stats and flushed by
// flushPendingTokenUsage. ResetLLMTokenUsage intentionally does not clear
// these rows.
func (a *App) AccumulateLLMTaskTokenUsageWithCache(projectPath string, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens, requests int) {
	if a == nil {
		return
	}
	if inputTokens == 0 && outputTokens == 0 && cachedInputTokens == 0 && cacheWriteTokens == 0 {
		return
	}
	taskKey := normalizeProjectSessionPath(projectPath)
	if taskKey == "" {
		return
	}
	if requests <= 0 {
		requests = 1
	}
	pendingKey := pendingTaskTokenKey(taskKey)
	a.tokenUsageMu.Lock()
	if a.tokenUsagePending == nil {
		a.tokenUsagePending = make(map[string]*pendingLLMTokenDelta)
	}
	delta := a.tokenUsagePending[pendingKey]
	if delta == nil {
		delta = &pendingLLMTokenDelta{
			IsTask:  true,
			TaskKey: taskKey,
		}
		a.tokenUsagePending[pendingKey] = delta
	}
	delta.InputTokens += int64(inputTokens)
	delta.OutputTokens += int64(outputTokens)
	delta.CachedInputTokens += int64(cachedInputTokens)
	delta.CacheWriteTokens += int64(cacheWriteTokens)
	delta.Requests += int64(requests)
	if cachedInputTokens > 0 {
		delta.CachedRequests++
	}
	a.scheduleTokenUsageFlushLocked()
	a.tokenUsageMu.Unlock()
}

// AccumulateLLMTokenUsageWithCache adds token counts plus provider-reported
// prompt-cache read/write tokens for the given provider.
// Deltas are coalesced in memory and flushed to config.json on a short timer.
func (a *App) AccumulateLLMTokenUsageWithCache(providerName string, inputTokens, outputTokens, cachedInputTokens, cacheWriteTokens int) {
	if inputTokens == 0 && outputTokens == 0 && cachedInputTokens == 0 && cacheWriteTokens == 0 {
		return
	}
	providerName = strings.TrimSpace(providerName)
	if providerName == "" {
		return
	}
	if isRemoteToolTokenUsageProvider(providerName) {
		log.Printf("[LLM] ignoring remote-tool token usage for %q; remote coding tools are session diagnostics, not Maclaw usage", providerName)
		return
	}
	a.tokenUsageMu.Lock()
	if a.tokenUsagePending == nil {
		a.tokenUsagePending = make(map[string]*pendingLLMTokenDelta)
	}
	delta := a.tokenUsagePending[providerName]
	if delta == nil {
		delta = &pendingLLMTokenDelta{}
		a.tokenUsagePending[providerName] = delta
	}
	delta.InputTokens += int64(inputTokens)
	delta.OutputTokens += int64(outputTokens)
	delta.CachedInputTokens += int64(cachedInputTokens)
	delta.CacheWriteTokens += int64(cacheWriteTokens)
	delta.Requests++
	if cachedInputTokens > 0 {
		delta.CachedRequests++
	}
	a.scheduleTokenUsageFlushLocked()
	a.tokenUsageMu.Unlock()
	if a.ctx != nil {
		a.emitEvent("llm-token-usage-changed", providerName)
	}
}

// AccumulateLLMLocalCacheRequest records local LLM response-cache request counts
// for the sidebar cache hit-rate display. Token counts remain provider-reported.
func (a *App) AccumulateLLMLocalCacheRequest(providerName string, hit bool) {
	providerName = strings.TrimSpace(providerName)
	if providerName == "" || isRemoteToolTokenUsageProvider(providerName) {
		return
	}
	a.tokenUsageMu.Lock()
	if a.tokenUsagePending == nil {
		a.tokenUsagePending = make(map[string]*pendingLLMTokenDelta)
	}
	delta := a.tokenUsagePending[providerName]
	if delta == nil {
		delta = &pendingLLMTokenDelta{}
		a.tokenUsagePending[providerName] = delta
	}
	delta.LocalCacheRequests++
	if hit {
		delta.LocalCacheHits++
	}
	a.scheduleTokenUsageFlushLocked()
	a.tokenUsageMu.Unlock()
	if a.ctx != nil {
		a.emitEvent("llm-token-usage-changed", providerName)
	}
}

// scheduleTokenUsageFlushLocked starts a single delayed flush if none is pending.
// Caller must hold tokenUsageMu.
func (a *App) scheduleTokenUsageFlushLocked() {
	if a.tokenUsageFlushScheduled {
		return
	}
	a.tokenUsageFlushScheduled = true
	time.AfterFunc(tokenUsageFlushInterval, func() {
		a.flushPendingTokenUsage()
	})
}

// tokenUsageConfigFields are the backend-owned, append-only config fields the
// token usage flush may change. Persisting only these avoids re-encoding the
// whole AppConfig (including skills) on every timer tick.
var tokenUsageConfigFields = []string{
	"llm_token_usage",
	"llm_profile_token_usage",
	"llm_token_usage_by_day",
	"llm_task_token_usage",
}

// flushPendingTokenUsage applies coalesced token deltas with one config
// mutation and a partial config write limited to the usage fields.
func (a *App) flushPendingTokenUsage() {
	a.tokenUsageMu.Lock()
	pending := a.tokenUsagePending
	a.tokenUsagePending = nil
	a.tokenUsageFlushScheduled = false
	a.tokenUsageMu.Unlock()
	if len(pending) == 0 {
		return
	}
	if err := a.mutateConfig(func(cfg *corelib.AppConfig) {
		if cfg.LLMTokenUsage == nil {
			cfg.LLMTokenUsage = make(map[string]*corelib.TokenUsageStat)
		}
		if cfg.LLMProfileTokenUsage == nil {
			cfg.LLMProfileTokenUsage = make(map[string]*corelib.TokenUsageStat)
		}
		usageDay := time.Now()
		for providerName, delta := range pending {
			if delta == nil {
				continue
			}
			if delta.IsTask {
				if delta.TaskKey == "" {
					continue
				}
				if cfg.LLMTaskTokenUsage == nil {
					cfg.LLMTaskTokenUsage = make(map[string]*corelib.TokenUsageStat)
				}
				taskStat := cfg.LLMTaskTokenUsage[delta.TaskKey]
				if taskStat == nil {
					taskStat = &corelib.TokenUsageStat{}
					cfg.LLMTaskTokenUsage[delta.TaskKey] = taskStat
				}
				taskStat.InputTokens += delta.InputTokens
				taskStat.OutputTokens += delta.OutputTokens
				taskStat.TotalTokens = taskStat.InputTokens + taskStat.OutputTokens
				taskStat.CachedInputTokens += delta.CachedInputTokens
				taskStat.CacheWriteTokens += delta.CacheWriteTokens
				taskStat.Requests += delta.Requests
				taskStat.CachedRequests += delta.CachedRequests
				continue
			}
			if delta.IsProfile {
				profileStat := cfg.LLMProfileTokenUsage[providerName]
				if profileStat == nil {
					profileStat = &corelib.TokenUsageStat{
						Profile: delta.Profile, ProviderID: delta.ProviderID, ProviderDisplayName: delta.ProviderDisplayName,
						FinalModel: delta.FinalModel, RouteSource: delta.RouteSource,
					}
					cfg.LLMProfileTokenUsage[providerName] = profileStat
				}
				profileStat.InputTokens += delta.InputTokens
				profileStat.OutputTokens += delta.OutputTokens
				profileStat.TotalTokens = profileStat.InputTokens + profileStat.OutputTokens
				profileStat.CachedInputTokens += delta.CachedInputTokens
				profileStat.CacheWriteTokens += delta.CacheWriteTokens
				profileStat.Requests += delta.Requests
				profileStat.CachedRequests += delta.CachedRequests
				profileStat.LocalCacheRequests += delta.LocalCacheRequests
				profileStat.LocalCacheHits += delta.LocalCacheHits
				inputPrice, outputPrice, cacheReadPrice, cacheWritePrice := maclawLLMUsagePricesWithCacheFromConfig(cfg, delta.ProviderDisplayName)
				profileStat.InputPricePerMTokensRMB = inputPrice
				profileStat.OutputPricePerMTokensRMB = outputPrice
				profileStat.CacheReadPricePerMTokensRMB = cacheReadPrice
				profileStat.CacheWritePricePerMTokensRMB = cacheWritePrice
				profileStat.InputCostRMB, profileStat.OutputCostRMB, profileStat.CacheReadCostRMB, profileStat.CacheWriteCostRMB, profileStat.TotalCostRMB = corelib.CalculateLLMCostRMBWithCache(profileStat.InputTokens, profileStat.OutputTokens, profileStat.CachedInputTokens, profileStat.CacheWriteTokens, inputPrice, outputPrice, cacheReadPrice, cacheWritePrice)
				recordTokenUsageDay(cfg, usageDay, providerName, delta)
				continue
			}
			stat, ok := cfg.LLMTokenUsage[providerName]
			if !ok || stat == nil {
				stat = &corelib.TokenUsageStat{}
				cfg.LLMTokenUsage[providerName] = stat
			}
			stat.InputTokens += delta.InputTokens
			stat.OutputTokens += delta.OutputTokens
			stat.TotalTokens = stat.InputTokens + stat.OutputTokens
			stat.CachedInputTokens += delta.CachedInputTokens
			stat.CacheWriteTokens += delta.CacheWriteTokens
			stat.Requests += delta.Requests
			stat.CachedRequests += delta.CachedRequests
			stat.LocalCacheRequests += delta.LocalCacheRequests
			stat.LocalCacheHits += delta.LocalCacheHits
			inputPrice, outputPrice, cacheReadPrice, cacheWritePrice := maclawLLMUsagePricesWithCacheFromConfig(cfg, providerName)
			stat.InputPricePerMTokensRMB = inputPrice
			stat.OutputPricePerMTokensRMB = outputPrice
			stat.CacheReadPricePerMTokensRMB = cacheReadPrice
			stat.CacheWritePricePerMTokensRMB = cacheWritePrice
			stat.InputCostRMB, stat.OutputCostRMB, stat.CacheReadCostRMB, stat.CacheWriteCostRMB, stat.TotalCostRMB = corelib.CalculateLLMCostRMBWithCache(stat.InputTokens, stat.OutputTokens, stat.CachedInputTokens, stat.CacheWriteTokens, inputPrice, outputPrice, cacheReadPrice, cacheWritePrice)
			recordTokenUsageDay(cfg, usageDay, providerName, delta)
		}
		pruneTokenUsageByDay(cfg.LLMTokenUsageByDay, usageDay)
	}, configMutateOpts{
		caller:        "flushPendingTokenUsage",
		persistFields: tokenUsageConfigFields,
	}); err != nil {
		log.Printf("[LLM] flushPendingTokenUsage: save config: %v", err)
		// Re-queue failed deltas so usage is not permanently lost.
		a.tokenUsageMu.Lock()
		if a.tokenUsagePending == nil {
			a.tokenUsagePending = pending
		} else {
			for name, delta := range pending {
				if delta == nil {
					continue
				}
				exist := a.tokenUsagePending[name]
				if exist == nil {
					a.tokenUsagePending[name] = delta
					continue
				}
				exist.InputTokens += delta.InputTokens
				exist.OutputTokens += delta.OutputTokens
				exist.CachedInputTokens += delta.CachedInputTokens
				exist.CacheWriteTokens += delta.CacheWriteTokens
				exist.Requests += delta.Requests
				exist.CachedRequests += delta.CachedRequests
				exist.LocalCacheRequests += delta.LocalCacheRequests
				exist.LocalCacheHits += delta.LocalCacheHits
			}
		}
		a.scheduleTokenUsageFlushLocked()
		a.tokenUsageMu.Unlock()
	}
}

// GetLLMTokenUsage returns the token usage stats for a specific provider.
// If provider is empty, returns stats for the current provider.
// Pending debounced deltas are merged so UI is not up to 2s stale.
func (a *App) GetLLMTokenUsage(provider string) *corelib.TokenUsageStat {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return &corelib.TokenUsageStat{}
	}
	if provider == "" {
		provider = cfg.MaclawLLMCurrentProvider
	}
	if isRemoteToolTokenUsageProvider(provider) {
		return &corelib.TokenUsageStat{}
	}
	stat := &corelib.TokenUsageStat{}
	if cfg.LLMTokenUsage != nil {
		if existing, ok := cfg.LLMTokenUsage[provider]; ok && existing != nil {
			cp := *existing
			stat = &cp
		}
	}
	// A newly accumulated provider can be present only in the debounced delta.
	// Give that transient snapshot the same pricing metadata as a persisted row;
	// otherwise the sidebar reports zero cost for up to the first flush interval.
	if stat.InputPricePerMTokensRMB == 0 && stat.OutputPricePerMTokensRMB == 0 {
		stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB, stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB = maclawLLMUsagePricesWithCacheFromConfig(cfg, provider)
	} else {
		if stat.CacheReadPricePerMTokensRMB == 0 {
			stat.CacheReadPricePerMTokensRMB = stat.InputPricePerMTokensRMB / 10
		}
		if stat.CacheWritePricePerMTokensRMB == 0 {
			stat.CacheWritePricePerMTokensRMB = stat.InputPricePerMTokensRMB
		}
	}
	pending := map[string]int64{provider: a.mergePendingTokenUsageInto(provider, stat)}
	recalculateLLMTokenUsageCosts(stat)
	applyTokenUsageWindows(map[string]*corelib.TokenUsageStat{provider: stat}, cfg.LLMTokenUsageByDay, pending, time.Now())
	return stat
}

// GetAllLLMTokenUsage returns token usage stats for all providers.
// Pending debounced deltas are merged so UI is not up to 2s stale.
func (a *App) GetAllLLMTokenUsage() map[string]*corelib.TokenUsageStat {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return map[string]*corelib.TokenUsageStat{}
	}
	out := map[string]*corelib.TokenUsageStat{}
	if cfg.LLMTokenUsage != nil {
		for k, v := range corelib.FilterRemoteCodingToolTokenUsage(cfg.LLMTokenUsage) {
			if v == nil {
				out[k] = &corelib.TokenUsageStat{}
				continue
			}
			cp := *v
			out[k] = &cp
		}
	}
	pendingWindows := map[string]int64{}
	a.tokenUsageMu.Lock()
	for name, delta := range a.tokenUsagePending {
		if delta == nil || delta.IsProfile || delta.IsTask || isRemoteToolTokenUsageProvider(name) {
			continue
		}
		if n := delta.InputTokens + delta.OutputTokens; n != 0 {
			pendingWindows[name] = n
		}
		stat := out[name]
		if stat == nil {
			stat = &corelib.TokenUsageStat{}
			out[name] = stat
		}
		if stat.InputPricePerMTokensRMB == 0 && stat.OutputPricePerMTokensRMB == 0 {
			stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB, stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB = maclawLLMUsagePricesWithCacheFromConfig(cfg, name)
		} else {
			if stat.CacheReadPricePerMTokensRMB == 0 {
				stat.CacheReadPricePerMTokensRMB = stat.InputPricePerMTokensRMB / 10
			}
			if stat.CacheWritePricePerMTokensRMB == 0 {
				stat.CacheWritePricePerMTokensRMB = stat.InputPricePerMTokensRMB
			}
		}
		applyPendingTokenDelta(stat, delta)
	}
	a.tokenUsageMu.Unlock()
	for key, stat := range out {
		backfillLLMUsagePrices(cfg, key, stat)
		recalculateLLMTokenUsageCosts(stat)
	}
	applyTokenUsageWindows(out, cfg.LLMTokenUsageByDay, pendingWindows, time.Now())
	return out
}

// GetAllLLMProfileTokenUsage returns only post-upgrade, explicitly attributed
// usage rows. The legacy provider-only map is intentionally not merged here:
// historical data cannot be safely assigned to assistant or coding.
func (a *App) GetAllLLMProfileTokenUsage() map[string]*corelib.TokenUsageStat {
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return map[string]*corelib.TokenUsageStat{}
	}
	out := map[string]*corelib.TokenUsageStat{}
	for key, stat := range cfg.LLMProfileTokenUsage {
		if stat == nil {
			continue
		}
		cp := *stat
		out[key] = &cp
	}
	pendingWindows := map[string]int64{}
	a.tokenUsageMu.Lock()
	for key, delta := range a.tokenUsagePending {
		if delta == nil || !delta.IsProfile {
			continue
		}
		if n := delta.InputTokens + delta.OutputTokens; n != 0 {
			pendingWindows[key] = n
		}
		stat := out[key]
		if stat == nil {
			stat = &corelib.TokenUsageStat{
				Profile: delta.Profile, ProviderID: delta.ProviderID, ProviderDisplayName: delta.ProviderDisplayName,
				FinalModel: delta.FinalModel, RouteSource: delta.RouteSource,
			}
			out[key] = stat
		}
		if stat.InputPricePerMTokensRMB == 0 && stat.OutputPricePerMTokensRMB == 0 {
			stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB, stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB = maclawLLMUsagePricesWithCacheFromConfig(cfg, delta.ProviderDisplayName)
		} else {
			if stat.CacheReadPricePerMTokensRMB == 0 {
				stat.CacheReadPricePerMTokensRMB = stat.InputPricePerMTokensRMB / 10
			}
			if stat.CacheWritePricePerMTokensRMB == 0 {
				stat.CacheWritePricePerMTokensRMB = stat.InputPricePerMTokensRMB
			}
		}
		applyPendingTokenDelta(stat, delta)
	}
	a.tokenUsageMu.Unlock()
	for key, stat := range out {
		// Profile keys are opaque composites; price lookup needs the display name.
		backfillLLMUsagePrices(cfg, firstNonEmpty(stat.ProviderDisplayName, key), stat)
		recalculateLLMTokenUsageCosts(stat)
	}
	applyTokenUsageWindows(out, cfg.LLMTokenUsageByDay, pendingWindows, time.Now())
	return out
}

// LLMTokenUsageDayPoint is one local calendar day of provider token usage.
// Profile rows are omitted; the settings chart follows the provider list.
type LLMTokenUsageDayPoint struct {
	Date         string `json:"date"`
	Provider     string `json:"provider"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
}

// GetLLMTokenUsageByDay returns per-day provider totals inside the retention
// window, including today's unflushed delta. Remote-tool diagnostics and
// profile-scoped rows are left out so the chart matches the provider picker.
func (a *App) GetLLMTokenUsageByDay() []LLMTokenUsageDayPoint {
	if a == nil {
		return []LLMTokenUsageDayPoint{}
	}
	cfg, err := a.peekOrLoadConfig()
	if err != nil {
		return []LLMTokenUsageDayPoint{}
	}
	type dayAcc struct {
		input  int64
		output int64
	}
	totals := map[string]map[string]*dayAcc{}
	add := func(date, provider string, input, output int64) {
		if !validTokenUsageDay(date) || provider == "" || (input == 0 && output == 0) {
			return
		}
		if strings.HasPrefix(provider, "profile:") || isRemoteToolTokenUsageProvider(provider) {
			return
		}
		rows := totals[date]
		if rows == nil {
			rows = map[string]*dayAcc{}
			totals[date] = rows
		}
		row := rows[provider]
		if row == nil {
			row = &dayAcc{}
			rows[provider] = row
		}
		row.input += input
		row.output += output
	}
	for date, rows := range cfg.LLMTokenUsageByDay {
		for provider, stat := range rows {
			if stat == nil {
				continue
			}
			input, output := stat.InputTokens, stat.OutputTokens
			if input == 0 && output == 0 {
				input = stat.TotalTokens
			}
			add(date, provider, input, output)
		}
	}
	today := time.Now().Format("2006-01-02")
	a.tokenUsageMu.Lock()
	for provider, delta := range a.tokenUsagePending {
		if delta == nil || delta.IsProfile || delta.IsTask {
			continue
		}
		add(today, provider, delta.InputTokens, delta.OutputTokens)
	}
	a.tokenUsageMu.Unlock()
	out := make([]LLMTokenUsageDayPoint, 0)
	for date, rows := range totals {
		for provider, row := range rows {
			out = append(out, LLMTokenUsageDayPoint{
				Date: date, Provider: provider,
				InputTokens: row.input, OutputTokens: row.output, TotalTokens: row.input + row.output,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Date != out[j].Date {
			return out[i].Date < out[j].Date
		}
		return out[i].Provider < out[j].Provider
	})
	return out
}

// backfillLLMUsagePrices fills in unit prices for rows persisted before the
// price fields existed (or written while a provider had none configured). Those
// rows round-trip through omitempty as zeroes, which made
// recalculateLLMTokenUsageCosts report a zero cost for real usage. Only missing
// prices are filled: a stored non-zero price stays authoritative so custom
// provider pricing is never overwritten.
func backfillLLMUsagePrices(cfg *corelib.AppConfig, provider string, stat *corelib.TokenUsageStat) {
	if stat == nil {
		return
	}
	if stat.InputPricePerMTokensRMB == 0 && stat.OutputPricePerMTokensRMB == 0 {
		stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB, stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB = maclawLLMUsagePricesWithCacheFromConfig(cfg, provider)
		return
	}
	if stat.CacheReadPricePerMTokensRMB == 0 {
		stat.CacheReadPricePerMTokensRMB = stat.InputPricePerMTokensRMB / 10
	}
	if stat.CacheWritePricePerMTokensRMB == 0 {
		stat.CacheWritePricePerMTokensRMB = stat.InputPricePerMTokensRMB
	}
}

func recalculateLLMTokenUsageCosts(stat *corelib.TokenUsageStat) {
	if stat == nil {
		return
	}
	// Keep the displayed aggregate derived from the authoritative directional
	// token counters; older records may have omitted or stale total_tokens.
	stat.TotalTokens = stat.InputTokens + stat.OutputTokens
	stat.InputCostRMB, stat.OutputCostRMB, stat.CacheReadCostRMB, stat.CacheWriteCostRMB, stat.TotalCostRMB = corelib.CalculateLLMCostRMBWithCache(
		stat.InputTokens, stat.OutputTokens, stat.CachedInputTokens, stat.CacheWriteTokens,
		stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB,
		stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB,
	)
}

func (a *App) mergePendingTokenUsageInto(provider string, stat *corelib.TokenUsageStat) int64 {
	if a == nil || stat == nil {
		return 0
	}
	provider = strings.TrimSpace(provider)
	a.tokenUsageMu.Lock()
	defer a.tokenUsageMu.Unlock()
	delta := a.tokenUsagePending[provider]
	if delta == nil || delta.IsProfile || delta.IsTask {
		return 0
	}
	applyPendingTokenDelta(stat, delta)
	return delta.InputTokens + delta.OutputTokens
}

func applyPendingTokenDelta(stat *corelib.TokenUsageStat, delta *pendingLLMTokenDelta) {
	if stat == nil || delta == nil {
		return
	}
	stat.InputTokens += delta.InputTokens
	stat.OutputTokens += delta.OutputTokens
	stat.TotalTokens = stat.InputTokens + stat.OutputTokens
	stat.CachedInputTokens += delta.CachedInputTokens
	stat.CacheWriteTokens += delta.CacheWriteTokens
	stat.Requests += delta.Requests
	stat.CachedRequests += delta.CachedRequests
	stat.LocalCacheRequests += delta.LocalCacheRequests
	stat.LocalCacheHits += delta.LocalCacheHits
	stat.InputCostRMB, stat.OutputCostRMB, stat.CacheReadCostRMB, stat.CacheWriteCostRMB, stat.TotalCostRMB = corelib.CalculateLLMCostRMBWithCache(
		stat.InputTokens, stat.OutputTokens, stat.CachedInputTokens, stat.CacheWriteTokens,
		stat.InputPricePerMTokensRMB, stat.OutputPricePerMTokensRMB,
		stat.CacheReadPricePerMTokensRMB, stat.CacheWritePricePerMTokensRMB,
	)
}

func isRemoteToolTokenUsageProvider(provider string) bool {
	return corelib.IsRemoteCodingToolTokenUsageProvider(provider)
}

// tokenUsageDayRetention keeps enough calendar days for "this month" plus a
// short overlap, then drops older rows so config.json stays bounded.
const tokenUsageDayRetention = 62

func recordTokenUsageDay(cfg *corelib.AppConfig, now time.Time, key string, delta *pendingLLMTokenDelta) {
	if cfg == nil || delta == nil || key == "" || (delta.InputTokens == 0 && delta.OutputTokens == 0) {
		return
	}
	date := now.Format("2006-01-02")
	if cfg.LLMTokenUsageByDay == nil {
		cfg.LLMTokenUsageByDay = map[string]map[string]*corelib.TokenUsageStat{}
	}
	rows := cfg.LLMTokenUsageByDay[date]
	if rows == nil {
		rows = map[string]*corelib.TokenUsageStat{}
		cfg.LLMTokenUsageByDay[date] = rows
	}
	stat := rows[key]
	if stat == nil {
		stat = &corelib.TokenUsageStat{}
		rows[key] = stat
	}
	stat.InputTokens += delta.InputTokens
	stat.OutputTokens += delta.OutputTokens
	stat.TotalTokens = stat.InputTokens + stat.OutputTokens
}

func validTokenUsageDay(date string) bool {
	if len(date) != len("2006-01-02") {
		return false
	}
	_, err := time.Parse("2006-01-02", date)
	return err == nil
}

func pruneTokenUsageByDay(byDay map[string]map[string]*corelib.TokenUsageStat, now time.Time) {
	if len(byDay) == 0 {
		return
	}
	cutoff := now.AddDate(0, 0, -tokenUsageDayRetention).Format("2006-01-02")
	for date, rows := range byDay {
		if !validTokenUsageDay(date) || date < cutoff || len(rows) == 0 {
			delete(byDay, date)
		}
	}
}

func clearTokenUsageDayKeys(cfg *corelib.AppConfig, provider string) {
	if cfg == nil || len(cfg.LLMTokenUsageByDay) == 0 {
		return
	}
	for date, rows := range cfg.LLMTokenUsageByDay {
		if provider == "" {
			for key := range rows {
				if !strings.HasPrefix(key, "profile:") {
					delete(rows, key)
				}
			}
		} else {
			delete(rows, provider)
		}
		if len(rows) == 0 {
			delete(cfg.LLMTokenUsageByDay, date)
		}
	}
}

// tokenUsageWindowStarts returns local calendar bounds. The week starts Monday.
func tokenUsageWindowStarts(now time.Time) (today, weekStart, monthStart string) {
	local := now.In(now.Location())
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	weekday := int(day.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	week := day.AddDate(0, 0, -(weekday - 1))
	month := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, local.Location())
	return day.Format("2006-01-02"), week.Format("2006-01-02"), month.Format("2006-01-02")
}

func tokenUsageCounterTotal(stat *corelib.TokenUsageStat) int64 {
	if stat == nil {
		return 0
	}
	if stat.InputTokens != 0 || stat.OutputTokens != 0 {
		return stat.InputTokens + stat.OutputTokens
	}
	return stat.TotalTokens
}

func applyTokenUsageWindows(out map[string]*corelib.TokenUsageStat, byDay map[string]map[string]*corelib.TokenUsageStat, pending map[string]int64, now time.Time) {
	today, weekStart, monthStart := tokenUsageWindowStarts(now)
	todayN := make(map[string]int64, len(out))
	weekN := make(map[string]int64, len(out))
	monthN := make(map[string]int64, len(out))
	for date, rows := range byDay {
		if !validTokenUsageDay(date) || date > today {
			continue
		}
		countToday := date == today
		countWeek := date >= weekStart
		countMonth := date >= monthStart
		if !countToday && !countWeek && !countMonth {
			continue
		}
		for key, row := range rows {
			if out[key] == nil {
				continue
			}
			total := tokenUsageCounterTotal(row)
			if total == 0 {
				continue
			}
			if countToday {
				todayN[key] += total
			}
			if countWeek {
				weekN[key] += total
			}
			if countMonth {
				monthN[key] += total
			}
		}
	}
	for key, stat := range out {
		if stat == nil {
			continue
		}
		// pending is the unflushed delta captured with the lifetime total.
		// Day buckets do not contain it yet, so adding it once keeps the
		// window aligned with that total.
		add := pending[key]
		stat.TodayTokens = todayN[key] + add
		stat.WeekTokens = weekN[key] + add
		stat.MonthTokens = monthN[key] + add
	}
}

// ResetLLMTokenUsage resets the token usage stats for a specific provider.
// If provider is empty, resets all providers.
func (a *App) ResetLLMTokenUsage(provider string) error {
	// Preserve pending deltas for every other provider before applying the
	// reset. Without this flush, resetting an unrelated provider could leave
	// its peers visible in memory but absent from the config until a timer fires
	// (or the process exits).
	if strings.TrimSpace(provider) != "" {
		a.flushPendingTokenUsage()
	}
	// Drop pending deltas so a later flush cannot resurrect reset counters.
	a.tokenUsageMu.Lock()
	if provider == "" {
		for key, delta := range a.tokenUsagePending {
			if delta == nil || (!delta.IsTask && !delta.IsProfile) {
				delete(a.tokenUsagePending, key)
			}
		}
	} else if a.tokenUsagePending != nil {
		delete(a.tokenUsagePending, strings.TrimSpace(provider))
	}
	a.tokenUsageMu.Unlock()

	return a.PatchConfig(func(cfg *corelib.AppConfig) {
		if provider == "" {
			if cfg.LLMTokenUsage != nil {
				cfg.LLMTokenUsage = make(map[string]*corelib.TokenUsageStat)
			}
			clearTokenUsageDayKeys(cfg, "")
			return
		}
		if cfg.LLMTokenUsage != nil {
			delete(cfg.LLMTokenUsage, provider)
		}
		clearTokenUsageDayKeys(cfg, provider)
	})
}

// ---------------------------------------------------------------------------
// CodeGen SSO — TigerClaw 品牌企业 SSO 集成
// ---------------------------------------------------------------------------

// shouldSkipCodeGenSSO returns true when the given brand ID is not "qianxin",
// meaning all CodeGen SSO logic should be skipped.
func shouldSkipCodeGenSSO(brandID string) bool {
	return brandID != "qianxin"
}

// ensureCodeGenTokenForProvider validates the requested CodeGen SSO provider.
// It remains a no-op outside the branded build and avoids an unrelated
// independent coding provider being refreshed while assistant is probed.
func (a *App) ensureCodeGenTokenForProvider(providerID string) error {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" || shouldSkipCodeGenSSO(brand.Current().ID) {
		return nil
	}
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		if maclawLLMProviderIDForRead(provider) == providerID && provider.Name == codegenProviderName && provider.AuthType == "sso" {
			return a.ensureCodeGenToken()
		}
	}
	return nil
}

// ensureCodeGenToken 检查 CodeGen SSO token 是否有效。
//  1. 非 qianxin 品牌直接返回 nil
//  2. 查找 AuthType=="sso" 的 CodeGen provider
//  3. TokenExpiresAt > 0 且未过期 → 返回 nil
//  4. TokenExpiresAt > 0 且即将过期 → 尝试 RefreshCodeGenToken
//     a. 刷新成功 → 更新 provider + 持久化到 MaClaw config（不写编程工具原生配置）
//     b. 刷新失败 → 返回 "认证已过期" 错误
//  5. TokenExpiresAt == 0 → ValidateCodeGenToken(API 调用验证)
//     a. 有效 → 返回 nil
//     b. 无效 → 返回 "认证已失效" 错误
//
// 原生工具配置（~/.codex、~/.claude 等）仅在用户从编程工具界面点击「启动」时写入。
func (a *App) ensureCodeGenToken() error {
	// 1. 品牌检查：非 qianxin 直接返回
	if shouldSkipCodeGenSSO(brand.Current().ID) {
		return nil
	}

	// 2. 查找 AuthType=="sso" 的 CodeGen provider
	data := a.GetMaclawLLMProviders()
	providerIdx := -1
	var provider corelib.MaclawLLMProvider
	for i, p := range data.Providers {
		if p.Name == codegenProviderName && p.AuthType == "sso" {
			providerIdx = i
			provider = p
			break
		}
	}
	if providerIdx < 0 {
		// 没有 SSO provider，跳过校验
		return nil
	}

	// 3 & 4. TokenExpiresAt > 0: 检查是否需要刷新
	if provider.TokenExpiresAt > 0 {
		if !oauth.NeedsRefreshCodeGen(provider) {
			return nil // token 仍然有效
		}
		// 即将过期 → 尝试静默刷新
		if provider.RefreshToken == "" {
			return fmt.Errorf("CodeGen 认证已过期，请重新进行企业 SSO 登录")
		}
		result, err := oauth.RefreshCodeGenTokenWithClientName(provider.RefreshToken, provider.UserAgent())
		if err != nil {
			log.Printf("[CodeGen] token refresh failed: %v", err)
			return fmt.Errorf("CodeGen 认证已过期，请重新进行企业 SSO 登录")
		}
		// 刷新成功 → 更新 provider 字段
		updated := oauth.ApplyTokenResult(provider, result)
		data.Providers[providerIdx] = updated
		// 持久化到 config.json
		if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
			log.Printf("[CodeGen] save refreshed token failed: %v", err)
			return fmt.Errorf("CodeGen 认证刷新成功但保存失败: %w", err)
		}
		if err := a.saveCodeGenSSOCredential(updated); err != nil {
			return fmt.Errorf("CodeGen 认证刷新成功但保存凭据失败: %w", err)
		}
		return nil
	}

	// 5. TokenExpiresAt == 0 → 用 API 调用验证 token 有效性
	if provider.TokenExpiresAt == 0 && provider.Key != "" {
		if !oauth.ValidateCodeGenTokenWithClientName(provider.Key, provider.UserAgent()) {
			return fmt.Errorf("CodeGen 认证已失效，请重新进行企业 SSO 登录")
		}
	}
	return nil
}

func (a *App) ensureCodeGenConfiguredModelAvailable() error {
	if shouldSkipCodeGenSSO(brand.Current().ID) {
		return nil
	}
	models, err := a.FetchCodeGenModels()
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return nil
	}
	firstModel := strings.TrimSpace(models[0].ID)
	if firstModel == "" {
		return nil
	}
	available := make(map[string]bool, len(models))
	for _, m := range models {
		if id := strings.TrimSpace(m.ID); id != "" {
			available[id] = true
		}
	}

	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}

	changed := false
	var codegenProvider *corelib.MaclawLLMProvider
	for i := range cfg.MaclawLLMProviders {
		if cfg.MaclawLLMProviders[i].Name != codegenProviderName {
			continue
		}
		codegenProvider = &cfg.MaclawLLMProviders[i]
		if model := strings.TrimSpace(cfg.MaclawLLMProviders[i].Model); model == "" || !available[model] {
			cfg.MaclawLLMProviders[i].Model = firstModel
			changed = true
		}
		break
	}
	if codegenProvider == nil {
		return nil
	}

	openaiTarget := codeGenToolTarget(*codegenProvider, "responses")
	openaiTarget.ModelName = codegenProviderName
	openaiTarget.ModelId = firstModel
	anthropicTarget := codeGenToolTarget(*codegenProvider, "anthropic")
	anthropicTarget.ModelName = codegenProviderName
	anthropicTarget.ModelId = firstModel

	if ensureCodeGenToolModelAvailable(&cfg.Claude, anthropicTarget, available) {
		changed = true
	}
	toolConfigs := []*corelib.ToolConfig{
		&cfg.Codex, &cfg.Opencode, &cfg.CodeBuddy, &cfg.IFlow, &cfg.Kilo,
	}
	for _, tc := range toolConfigs {
		if ensureCodeGenToolModelAvailable(tc, openaiTarget, available) {
			changed = true
		}
	}

	if !changed {
		return nil
	}
	if err := a.PatchConfig(func(currentCfg *corelib.AppConfig) {
		currentCfg.MaclawLLMProviders = cfg.MaclawLLMProviders
		currentCfg.Claude = cfg.Claude
		currentCfg.Codex = cfg.Codex
		currentCfg.Opencode = cfg.Opencode
		currentCfg.CodeBuddy = cfg.CodeBuddy
		currentCfg.IFlow = cfg.IFlow
		currentCfg.Kilo = cfg.Kilo
	}); err != nil {
		return err
	}
	// Native tool configs are deferred until LaunchTool; only MaClaw config
	// (providers + per-tool model lists) is updated above.
	return nil
}

// CodeGenSSOInfo 是 StartCodeGenSSO 的返回结果，包含 SSO 认证成功后的关键信息。
type CodeGenSSOInfo struct {
	// Message 是面向用户的成功/警告消息。
	Message string `json:"message"`
	// Email 是从 id_token 解析出的用户邮件地址，用于自动注册 Hub。
	Email string `json:"email"`
	// ModelID is the first usable model selected during SSO login.
	ModelID string `json:"model_id"`
}

func shouldPatchRemoteEmailFromLogin(currentEmail, loginEmail string) bool {
	loginEmail = strings.TrimSpace(loginEmail)
	if loginEmail == "" {
		return false
	}
	if strings.HasPrefix(strings.ToLower(loginEmail), "phone:") {
		return false
	}
	currentEmail = strings.TrimSpace(currentEmail)
	if currentEmail == "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(currentEmail), "phone:")
}

// StartCodeGenSSO 执行企业 SSO 扫码登录流程，成功后：
//  1. 将 "CodeGen" 服务商 upsert 到 MaClaw LLM providers 列表并设为当前服务商
//  2. 将 CodeGen 注入各编程工具在 MaClaw config 中的服务商列表（不写原生 CLI 配置）
//  3. 返回用户 email（从 SSO 解析），供前端自动注册 Hub
//
// 原生工具配置（~/.codex、~/.claude 等）仅在用户从编程工具界面点击「启动」时写入。
// 仅在 TigerClaw 品牌（oem_qianxin）下的 Onboarding 第 1 步调用。
func (a *App) StartCodeGenSSO() (CodeGenSSOInfo, error) {
	// 1. 启动扫码登录流程，弹出浏览器完成企业 SSO 登录
	result, err := oauth.RunCodeGenSSOFlow()
	if err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("SSO 认证失败: %w", err)
	}

	// 2. 构造 CodeGen provider 条目并 upsert 到列表
	data := a.GetMaclawLLMProviders()
	updatedProviders := upsertCodeGenProvider(data.Providers, result)

	// 3. 保存到 MaClaw 配置（~/.maclaw/config.json）
	if err := a.SaveMaclawLLMProviders(updatedProviders, codegenProviderName); err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("保存 MaClaw 配置失败: %w", err)
	}
	savedProvider, err := a.persistedCodeGenSSOProvider()
	if err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("读取 CodeGen 配置失败: %w", err)
	}
	if err := a.saveCodeGenSSOCredential(savedProvider); err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("保存 CodeGen 凭据失败: %w", err)
	}

	// 4. 如果拿到了 email，顺手存入配置，供后续自动注册 Hub 使用
	if result.Email != "" {
		if appCfg, err := a.LoadConfig(); err == nil {
			if shouldPatchRemoteEmailFromLogin(appCfg.RemoteEmail, result.Email) {
				_, _ = a.PatchConfigFields(map[string]interface{}{"remote_email": result.Email})
			}
		}
	}

	return CodeGenSSOInfo{
		Message: "SSO 认证成功",
		Email:   result.Email,
		ModelID: result.ModelID,
	}, nil
}

// upsertCodeGenProvider 在 providers 列表中插入或更新 "CodeGen" 服务商条目。
// 如果列表中已存在同名条目则覆盖，否则追加到列表末尾。
// 返回新的 providers 切片（不修改原切片）。
func upsertCodeGenProvider(providers []corelib.MaclawLLMProvider, result oauth.CodeGenSSOResult) []corelib.MaclawLLMProvider {
	models := make([]string, 0, len(result.Models))
	for _, model := range result.Models {
		models = appendUniqueCodeGenModel(models, model.ID)
	}
	entry := corelib.MaclawLLMProvider{
		Name:           codegenProviderName,
		URL:            result.BaseURL,
		Key:            result.AccessToken,
		Model:          corelib.NormalizeCodeGenSSOModel(result.ModelID),
		Protocol:       "openai",                  // AI 助手通过 OpenAI 协议接入 CodeGen
		AgentType:      corelib.CodeGenClientName, // QAgent CodeGen client identity
		AuthType:       "sso",                     // 标识认证来源，区别于手动 API Key
		RefreshToken:   strings.TrimSpace(result.RefreshToken),
		TokenExpiresAt: oauth.ResolveTokenExpiresAt(&oauth.TokenResult{AccessToken: result.AccessToken, ExpiresIn: result.ExpiresIn}),
		ContextLength:  result.ContextLength,
		Models:         models,
		// An SSO exchange proves account authentication, but not that the
		// configured model accepts an inference request. It therefore remains
		// ineligible for model assignment until an actual Test & Save succeeds.
		ConnectionTestPassed: false,
	}
	// 遍历查找并覆盖已有 CodeGen 条目
	for i, p := range providers {
		if p.Name == codegenProviderName {
			if strings.TrimSpace(p.AgentType) != "" && !strings.EqualFold(strings.TrimSpace(p.AgentType), "openclaw") {
				entry.AgentType = p.AgentType
			}
			updated := make([]corelib.MaclawLLMProvider, len(providers))
			copy(updated, providers)
			updated[i] = entry
			return updated
		}
	}
	// 未找到则追加
	return append(providers, entry)
}

func appendUniqueCodeGenModel(values []string, value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return values
	}
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

func (a *App) persistedCodeGenSSOProvider() (corelib.MaclawLLMProvider, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMProvider{}, err
	}
	for _, provider := range cfg.MaclawLLMProviders {
		if strings.EqualFold(strings.TrimSpace(provider.Name), codegenProviderName) && strings.EqualFold(strings.TrimSpace(provider.AuthType), "sso") {
			return corelib.NormalizeCodeGenSSOProvider(provider), nil
		}
	}
	return corelib.MaclawLLMProvider{}, fmt.Errorf("CodeGen SSO provider not found")
}

func (a *App) saveCodeGenSSOCredential(provider corelib.MaclawLLMProvider) error {
	if a.credentialStore == nil {
		return nil
	}
	provider = corelib.NormalizeCodeGenSSOProvider(provider)
	accessToken := strings.TrimSpace(provider.Key)
	if accessToken == "" {
		return fmt.Errorf("CodeGen SSO credential is empty")
	}
	return a.credentialStore.Modify("codegen", func(old *oauth.StoredCredential) (*oauth.StoredCredential, error) {
		cred := &oauth.StoredCredential{
			Type:         "sso",
			AccessToken:  accessToken,
			RefreshToken: strings.TrimSpace(provider.RefreshToken),
			ExpiresAt:    provider.TokenExpiresAt,
			BaseURL:      strings.TrimSpace(provider.URL),
			ModelID:      strings.TrimSpace(provider.Model),
		}
		if old != nil {
			cred.Email = old.Email
			if cred.BaseURL == "" {
				cred.BaseURL = old.BaseURL
			}
			if cred.ModelID == "" {
				cred.ModelID = old.ModelID
			}
		}
		return cred, nil
	})
}

// codegenClaudeRemoteBaseURL is the remote Anthropic-compatible base URL used
// by Claude/QAgent Code. It intentionally does not include /v1 because the
// Claude Code client appends its Anthropic API paths itself.
const codegenClaudeRemoteBaseURL = "https://codegen.qianxin-inc.cn/api"

// codegenAnthropicBaseURL 返回 CodeGen 给 Claude/QAgent Code 使用的 Anthropic 兼容端点。
func codegenAnthropicBaseURL(openaiBaseURL string) string {
	return codegenClaudeRemoteBaseURL
}

// injectCodeGenModelIntoToolConfigs 将 CodeGen 服务商作为模型条目注入到各编程工具的
// 模型列表中（Claude、Codex、OpenCode 等），使其出现在前端的服务商选择网格中。
// 如果已存在同名条目则更新，否则插入到 Custom 条目之前。
//
// 注意：Claude Code 使用 anthropic 协议，直连 CodeGen 的远程兼容端点。
// 其他工具继续直接使用 openai URL。
func (a *App) injectCodeGenModelIntoToolConfigs(result oauth.CodeGenSSOResult) {
	cfg, err := a.LoadConfig()
	if err != nil {
		log.Printf("[CodeGen SSO] injectCodeGenModelIntoToolConfigs: LoadConfig failed: %v", err)
		return
	}

	openaiURL := result.BaseURL
	anthropicURL := codegenAnthropicBaseURL(openaiURL)
	modelName := codeGenToolModelName()

	// Claude Code 使用 anthropic 协议端点
	claudeModel := corelib.ModelConfig{
		ModelName: modelName,
		ModelId:   result.ModelID,
		ModelUrl:  anthropicURL,
		ApiKey:    result.AccessToken,
		WireApi:   "anthropic",
		AgentType: corelib.CodeGenClientName,
	}
	upsertModelInToolConfig(&cfg.Claude, claudeModel)

	// 其他工具使用 openai 协议端点
	openaiModel := corelib.ModelConfig{
		ModelName: modelName,
		ModelId:   result.ModelID,
		ModelUrl:  openaiURL,
		ApiKey:    result.AccessToken,
		WireApi:   "responses",
		AgentType: corelib.CodeGenClientName,
	}
	openaiToolConfigs := []*corelib.ToolConfig{
		&cfg.Codex,
		&cfg.Opencode,
		&cfg.CodeBuddy,
		&cfg.IFlow,
		&cfg.Kilo,
	}
	for _, tc := range openaiToolConfigs {
		upsertModelInToolConfig(tc, openaiModel)
	}

	if err := a.PatchConfig(func(currentCfg *corelib.AppConfig) {
		currentCfg.Claude = cfg.Claude
		currentCfg.Codex = cfg.Codex
		currentCfg.Opencode = cfg.Opencode
		currentCfg.CodeBuddy = cfg.CodeBuddy
		currentCfg.IFlow = cfg.IFlow
		currentCfg.Kilo = cfg.Kilo
	}); err != nil {
		log.Printf("[CodeGen SSO] injectCodeGenModelIntoToolConfigs: PatchConfig failed: %v", err)
	}
}

func codeGenToolModelName() string {
	// ModelName 在前端按钮网格中作为显示名称使用，始终显示服务商名称 "CodeGen"。
	// 实际模型 ID（如 "qax-codegen/Auto"、"auto"）存储在 ModelId 字段中。
	return codegenProviderName
}

func codeGenToolTarget(provider corelib.MaclawLLMProvider, wireAPI string) corelib.ModelConfig {
	modelName := codeGenToolModelName()
	modelID := strings.TrimSpace(provider.Model)
	if modelID == "" {
		modelID = codegenProviderName
	}
	modelURL := provider.URL
	if wireAPI == "anthropic" {
		modelURL = codegenAnthropicBaseURL(provider.URL)
	}
	return corelib.ModelConfig{
		ModelName: modelName,
		ModelId:   modelID,
		ModelUrl:  modelURL,
		ApiKey:    provider.Key,
		WireApi:   wireAPI,
		AgentType: provider.UserAgent(),
	}
}

func updateCodeGenToolAPIKey(tc *corelib.ToolConfig, target corelib.ModelConfig) bool {
	changed := false
	for i, m := range tc.Models {
		if isCodeGenToolModel(m, target) {
			if tc.Models[i].ApiKey != target.ApiKey {
				tc.Models[i].ApiKey = target.ApiKey
				changed = true
			}
			if strings.TrimSpace(target.AgentType) != "" && tc.Models[i].AgentType != target.AgentType {
				tc.Models[i].AgentType = target.AgentType
				changed = true
			}
		}
	}
	return changed
}

// syncCodeGenAPIKeysToToolConfigs updates CodeGen entries in MaClaw's per-tool
// model lists after a token refresh. It never touches native CLI config files.
func (a *App) syncCodeGenAPIKeysToToolConfigs(provider corelib.MaclawLLMProvider) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return
	}
	changed := false
	if updateCodeGenToolAPIKey(&cfg.Claude, codeGenToolTarget(provider, "anthropic")) {
		changed = true
	}
	openaiTarget := codeGenToolTarget(provider, "responses")
	for _, tc := range []*corelib.ToolConfig{
		&cfg.Codex, &cfg.Opencode, &cfg.CodeBuddy, &cfg.IFlow, &cfg.Kilo,
	} {
		if updateCodeGenToolAPIKey(tc, openaiTarget) {
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := a.PatchConfig(func(currentCfg *corelib.AppConfig) {
		currentCfg.Claude = cfg.Claude
		currentCfg.Codex = cfg.Codex
		currentCfg.Opencode = cfg.Opencode
		currentCfg.CodeBuddy = cfg.CodeBuddy
		currentCfg.IFlow = cfg.IFlow
		currentCfg.Kilo = cfg.Kilo
	}); err != nil {
		log.Printf("[CodeGen] syncCodeGenAPIKeysToToolConfigs failed: %v", err)
	}
}

func ensureCodeGenToolModelAvailable(tc *corelib.ToolConfig, target corelib.ModelConfig, available map[string]bool) bool {
	changed := false
	for i, m := range tc.Models {
		if !isCodeGenToolModel(m, target) {
			continue
		}
		currentWasThisEntry := tc.CurrentModel == m.ModelName
		modelID := strings.TrimSpace(m.ModelId)
		if modelID == "" {
			modelID = strings.TrimSpace(m.ModelName)
		}
		if available[modelID] {
			continue
		}
		tc.Models[i].ModelName = target.ModelName
		tc.Models[i].ModelId = target.ModelId
		tc.Models[i].ModelUrl = target.ModelUrl
		tc.Models[i].ApiKey = target.ApiKey
		tc.Models[i].WireApi = target.WireApi
		tc.Models[i].AgentType = target.AgentType
		if currentWasThisEntry {
			tc.CurrentModel = target.ModelName
		}
		changed = true
	}
	return changed
}

// upsertModelInToolConfig 在 ToolConfig 的 Models 列表中插入或更新指定名称的模型。
// 如果已存在同名条目则更新其字段；否则插入到第一个 IsCustom 条目之前。
func upsertModelInToolConfig(tc *corelib.ToolConfig, model corelib.ModelConfig) bool {
	changed := false
	found := false
	if tc.CurrentModel != model.ModelName {
		tc.CurrentModel = model.ModelName
		changed = true
	}
	updatedModels := make([]corelib.ModelConfig, 0, len(tc.Models)+1)
	for _, m := range tc.Models {
		if isCodeGenToolModel(m, model) {
			if found {
				changed = true
				continue
			}
			if m.ModelName != model.ModelName || m.ModelId != model.ModelId || m.ModelUrl != model.ModelUrl || m.ApiKey != model.ApiKey || m.WireApi != model.WireApi || m.AgentType != model.AgentType {
				changed = true
			}
			m.ModelName = model.ModelName
			m.ModelId = model.ModelId
			m.ModelUrl = model.ModelUrl
			m.ApiKey = model.ApiKey
			m.WireApi = model.WireApi
			m.AgentType = model.AgentType
			updatedModels = append(updatedModels, m)
			found = true
			continue
		}
		updatedModels = append(updatedModels, m)
	}
	if found {
		tc.Models = updatedModels
		return changed
	}
	// 插入到第一个 Custom 条目之前
	insertIdx := len(updatedModels)
	for i, m := range updatedModels {
		if m.IsCustom {
			insertIdx = i
			break
		}
	}
	newModels := make([]corelib.ModelConfig, 0, len(updatedModels)+1)
	newModels = append(newModels, updatedModels[:insertIdx]...)
	newModels = append(newModels, model)
	newModels = append(newModels, updatedModels[insertIdx:]...)
	tc.Models = newModels
	return true
}

func isCodeGenToolModel(existing, target corelib.ModelConfig) bool {
	if strings.EqualFold(strings.TrimSpace(existing.ModelName), codegenProviderName) {
		return true
	}
	if existing.IsCustom {
		return false
	}
	existingURL := strings.TrimRight(strings.TrimSpace(existing.ModelUrl), "/")
	targetURL := strings.TrimRight(strings.TrimSpace(target.ModelUrl), "/")
	return existingURL != "" && existingURL == targetURL && strings.TrimSpace(existing.WireApi) == strings.TrimSpace(target.WireApi)
}

// ---------------------------------------------------------------------------
// CodeGen 模型列表 + 模型选择保存
// ---------------------------------------------------------------------------

// CodeGenModelItem 描述一个从 CodeGen 服务获取的可用模型。
type CodeGenModelItem struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	BillingMultiplier float64 `json:"billing_multiplier,omitempty"`
}

// FetchCodeGenModels 用当前 CodeGen provider 的 access_token 调用
// {baseURL}/models 端点，返回该账号可用的模型列表。
// 前端 SSO 成功后调用此函数填充模型选择器。
//
// 内部委托给 FetchProviderModels，避免重复的 HTTP + JSON 解析逻辑。
func (a *App) FetchCodeGenModels() ([]CodeGenModelItem, error) {
	// 从已保存的 CodeGen provider 中读取认证信息
	data := a.GetMaclawLLMProviders()
	codeGenProviderIndex := -1
	for i := range data.Providers {
		if data.Providers[i].Name == codegenProviderName {
			codeGenProviderIndex = i
			break
		}
	}
	if codeGenProviderIndex < 0 {
		return nil, fmt.Errorf("CodeGen SSO 未完成，请先完成企业认证")
	}
	codeGenProvider := data.Providers[codeGenProviderIndex]
	if codeGenProvider.Key == "" {
		if items := codeGenModelItemsFromSavedIDs(codeGenProvider.Models); len(items) > 0 {
			return items, nil
		}
		return nil, fmt.Errorf("CodeGen SSO 未完成，请先完成企业认证")
	}

	models, err := a.fetchProviderModels(codeGenProvider.URL, codeGenProvider.Key, "openai", codeGenProvider.UserAgent(), "", false)
	if err != nil {
		if items := codeGenModelItemsFromSavedIDs(codeGenProvider.Models); len(items) > 0 {
			log.Printf("[CodeGen] FetchCodeGenModels: live fetch failed, using cached provider models: %v", err)
			return items, nil
		}
		return nil, fmt.Errorf("获取 CodeGen 模型列表失败: %w", err)
	}

	items := make([]CodeGenModelItem, 0, len(models))
	modelIDs := make([]string, 0, len(models))
	for _, model := range models {
		id := strings.TrimSpace(model.ID)
		if id == "" {
			continue
		}
		items = append(items, CodeGenModelItem{
			ID:   id,
			Name: model.Name,
		})
		modelIDs = appendUniqueCodeGenModel(modelIDs, id)
	}
	if len(items) == 0 {
		if cached := codeGenModelItemsFromSavedIDs(codeGenProvider.Models); len(cached) > 0 {
			return cached, nil
		}
		return nil, fmt.Errorf("CodeGen 服务商返回了空的模型列表")
	}
	if !reflect.DeepEqual(codeGenProvider.Models, modelIDs) {
		data.Providers[codeGenProviderIndex].Models = modelIDs
		if err := a.SaveMaclawLLMProviders(data.Providers, data.Current); err != nil {
			log.Printf("[CodeGen] FetchCodeGenModels: save provider models failed: %v", err)
		}
	}
	return items, nil
}

func codeGenModelItemsFromSavedIDs(ids []string) []CodeGenModelItem {
	items := make([]CodeGenModelItem, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		items = append(items, CodeGenModelItem{ID: id, Name: id})
	}
	return items
}

// SaveCodeGenModelChoice 保存用户在 SSO 后选择的模型：
//   - maclawModel：用于驱动 MaClaw Agent（写入 config.json 的 CodeGen provider）
//   - claudeCodeModel：用于 QAgent Code / Claude 工具在 MaClaw 内的模型列表条目
//
// 两个模型可以相同也可以不同，独立配置。
// 不写入 ~/.claude/settings.json 等原生 CLI 配置；那些仅在编程工具「启动」时写入。
func (a *App) SaveCodeGenModelChoice(maclawModel, claudeCodeModel string) error {
	maclawModel = strings.TrimSpace(maclawModel)
	claudeCodeModel = strings.TrimSpace(claudeCodeModel)
	codegenAgent := corelib.CodeGenClientName
	var codegenKey, codegenURL string

	// 1. 更新 MaClaw CodeGen provider 的 model 字段
	if maclawModel != "" {
		data := a.GetMaclawLLMProviders()
		updated := false
		for i := range data.Providers {
			if data.Providers[i].Name == codegenProviderName {
				codegenKey = data.Providers[i].Key
				codegenURL = data.Providers[i].URL
				codegenAgent = data.Providers[i].UserAgent()
				if !strings.EqualFold(strings.TrimSpace(data.Providers[i].Model), strings.TrimSpace(maclawModel)) {
					// The SSO credential was validated for the prior model. A
					// different active model needs a fresh successful probe.
					data.Providers[i].ConnectionTestPassed = false
				}
				data.Providers[i].Model = maclawModel
				updated = true
				break
			}
		}
		if updated {
			if err := a.SaveMaclawLLMProviders(data.Providers, codegenProviderName); err != nil {
				return fmt.Errorf("保存 MaClaw 模型选择失败: %w", err)
			}
		}
	}

	claudeTargetModel := claudeCodeModel
	if claudeTargetModel == "" {
		claudeTargetModel = maclawModel
	}

	// 2. 同步更新各编程工具模型列表中的 CodeGen 条目（仅 MaClaw config.json）
	if cfg, err := a.LoadConfig(); err == nil {
		changed := false
		if codegenKey == "" || codegenURL == "" {
			for _, p := range cfg.MaclawLLMProviders {
				if p.Name == codegenProviderName {
					codegenKey = p.Key
					codegenURL = p.URL
					codegenAgent = p.UserAgent()
					break
				}
			}
		}

		if claudeTargetModel != "" {
			if cfg.Claude.CurrentModel != codegenProviderName {
				cfg.Claude.CurrentModel = codegenProviderName
				changed = true
			}
			claudeTargetEntry := corelib.ModelConfig{
				ModelName: codegenProviderName,
				ModelId:   claudeTargetModel,
				ModelUrl:  codegenAnthropicBaseURL(codegenURL),
				ApiKey:    codegenKey,
				WireApi:   "anthropic",
				AgentType: codegenAgent,
			}
			if upsertModelInToolConfig(&cfg.Claude, claudeTargetEntry) {
				changed = true
			}
		}

		if maclawModel != "" {
			openaiTargetEntry := corelib.ModelConfig{
				ModelName: codegenProviderName,
				ModelId:   maclawModel,
				ModelUrl:  codegenURL,
				ApiKey:    codegenKey,
				WireApi:   "responses",
				AgentType: codegenAgent,
			}
			toolConfigs := []*corelib.ToolConfig{
				&cfg.Codex, &cfg.Opencode,
				&cfg.CodeBuddy, &cfg.IFlow, &cfg.Kilo,
			}
			for _, tc := range toolConfigs {
				if upsertModelInToolConfig(tc, openaiTargetEntry) {
					changed = true
				}
			}
		}

		if changed {
			if err := a.PatchConfig(func(currentCfg *corelib.AppConfig) {
				currentCfg.Claude = cfg.Claude
				currentCfg.Codex = cfg.Codex
				currentCfg.Opencode = cfg.Opencode
				currentCfg.CodeBuddy = cfg.CodeBuddy
				currentCfg.IFlow = cfg.IFlow
				currentCfg.Kilo = cfg.Kilo
			}); err != nil {
				log.Printf("[CodeGen] SaveCodeGenModelChoice: sync tool config model failed: %v", err)
			}
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// 内嵌二维码扫码 SSO — Embedded QR Code SSO
// ---------------------------------------------------------------------------

// ssoPollingResult 是后台轮询 goroutine 的结果。
type ssoPollingResult struct {
	info CodeGenSSOInfo
	err  error
}

// ssoPollingSession 保存一次内嵌 SSO 轮询会话的状态。
type ssoPollingSession struct {
	cancel   context.CancelFunc
	resultCh chan ssoPollingResult
}

// CodeGenSSOEmbeddedResult 是 StartCodeGenSSOEmbedded 的返回值。
type CodeGenSSOEmbeddedResult struct {
	QRCodeURL string `json:"qr_code_url"` // 二维码内容 URL，供前端 QRCodeSVG 渲染
}

// StartCodeGenSSOEmbedded 启动内嵌 SSO 扫码流程（本地回调模式）。
//
// 流程：
//  1. 启动本地 HTTP 服务器接收 SSO 回调
//  2. 打开浏览器访问 SSO 登录页（ref 指向本地服务器）
//  3. 用户在浏览器中扫码，SSO 完成后浏览器自动重定向到本地服务器
//  4. 本地服务器从 URL 参数中提取 token，自动完成配置
//
// 无需轮询，token 通过 HTTP 回调直接获取。
func (a *App) StartCodeGenSSOEmbedded() (CodeGenSSOEmbeddedResult, error) {
	return a.startCodeGenSSOEmbedded(false)
}

// StartCodeGenProviderSSOEmbedded signs in from provider settings without
// changing the current assistant provider or the Hub registration email.
func (a *App) StartCodeGenProviderSSOEmbedded() (CodeGenSSOEmbeddedResult, error) {
	return a.startCodeGenSSOEmbedded(true)
}

func (a *App) startCodeGenSSOEmbedded(providerOnly bool) (CodeGenSSOEmbeddedResult, error) {
	if brand.Current().ID != "qianxin" {
		return CodeGenSSOEmbeddedResult{}, fmt.Errorf("内嵌扫码仅支持奇安信品牌")
	}

	ctx, cancel := context.WithCancel(context.Background())
	resultCh := make(chan ssoPollingResult, 1)

	session := &ssoPollingSession{
		cancel:   cancel,
		resultCh: resultCh,
	}

	a.ssoPollingMu.Lock()
	if a.ssoPolling != nil {
		a.ssoPolling.cancel()
	}
	a.ssoPolling = session
	a.ssoPollingMu.Unlock()

	// 后台 goroutine：本地回调模式 SSO 流程
	go func() {
		result, err := oauth.RunCodeGenSSOFlowWithCallback(ctx)
		if err != nil {
			if ctx.Err() != nil {
				resultCh <- ssoPollingResult{err: context.Canceled}
				return
			}
			resultCh <- ssoPollingResult{err: err}
			return
		}

		if ctx.Err() != nil {
			resultCh <- ssoPollingResult{err: context.Canceled}
			return
		}
		info, err := a.finishCodeGenEmbeddedSSO(result, providerOnly)
		resultCh <- ssoPollingResult{info: info, err: err}
	}()

	return CodeGenSSOEmbeddedResult{}, nil
}

func (a *App) finishCodeGenEmbeddedSSO(result oauth.CodeGenSSOResult, providerOnly bool) (CodeGenSSOInfo, error) {
	data := a.GetMaclawLLMProviders()
	updatedProviders := upsertCodeGenProvider(data.Providers, result)
	current := codegenProviderName
	if providerOnly {
		current = data.Current
	}
	if err := a.SaveMaclawLLMProviders(updatedProviders, current); err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("保存 MaClaw 配置失败: %w", err)
	}
	savedProvider, err := a.persistedCodeGenSSOProvider()
	if err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("读取 CodeGen 配置失败: %w", err)
	}
	if err := a.saveCodeGenSSOCredential(savedProvider); err != nil {
		return CodeGenSSOInfo{}, fmt.Errorf("保存 CodeGen 凭据失败: %w", err)
	}
	if !providerOnly && result.Email != "" {
		if appCfg, err := a.LoadConfig(); err == nil && shouldPatchRemoteEmailFromLogin(appCfg.RemoteEmail, result.Email) {
			_, _ = a.PatchConfigFields(map[string]interface{}{"remote_email": result.Email})
		}
	}
	return CodeGenSSOInfo{Message: "SSO 认证成功", Email: result.Email, ModelID: result.ModelID}, nil
}

// WaitCodeGenSSOResult 阻塞等待内嵌 SSO 轮询结果。
// 前端通过 Wails 异步调用此方法。
func (a *App) WaitCodeGenSSOResult() (CodeGenSSOInfo, error) {
	a.ssoPollingMu.Lock()
	session := a.ssoPolling
	a.ssoPollingMu.Unlock()

	if session == nil {
		return CodeGenSSOInfo{}, fmt.Errorf("没有正在进行的 SSO 轮询会话")
	}

	result, ok := <-session.resultCh
	if !ok {
		return CodeGenSSOInfo{}, fmt.Errorf("SSO 轮询会话已关闭")
	}

	if result.err != nil {
		return CodeGenSSOInfo{}, result.err
	}

	return result.info, nil
}

// CancelCodeGenSSOPolling 取消正在进行的内嵌 SSO 轮询。
// 前端在用户关闭/离开 OnboardingWizard 时调用。
func (a *App) CancelCodeGenSSOPolling() {
	a.ssoPollingMu.Lock()
	defer a.ssoPollingMu.Unlock()

	if a.ssoPolling != nil {
		a.ssoPolling.cancel()
		a.ssoPolling = nil
	}
}

// ---------------------------------------------------------------------------
// 通用模型列表获取（适用于所有 OpenAI / Anthropic 兼容服务商）
// ---------------------------------------------------------------------------

// ProviderModelItem 描述一个从服务商 /models 端点获取的可用模型。
// 复用 CodeGenModelItem 的结构，但语义上是通用的。
type ProviderModelItem = CodeGenModelItem

type providerModelEntry struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	DisplayName       string  `json:"display_name"`
	OwnedBy           string  `json:"owned_by"`
	Available         *bool   `json:"available,omitempty"`
	Enabled           *bool   `json:"enabled,omitempty"`
	Active            *bool   `json:"active,omitempty"`
	Disabled          bool    `json:"disabled,omitempty"`
	Status            string  `json:"status,omitempty"`
	BillingMultiplier float64 `json:"billing_multiplier,omitempty"`
}

func providerModelEntryID(m providerModelEntry) string {
	return strings.TrimSpace(m.ID)
}

func providerModelEntryName(m providerModelEntry) string {
	for _, name := range []string{m.DisplayName, m.Name, m.ID} {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func isUsableProviderModel(m providerModelEntry) bool {
	if providerModelEntryID(m) == "" {
		return false
	}
	if m.Disabled {
		return false
	}
	if m.Available != nil && !*m.Available {
		return false
	}
	if m.Enabled != nil && !*m.Enabled {
		return false
	}
	if m.Active != nil && !*m.Active {
		return false
	}
	return normalizeMaclawLLMProviderStatusKind(m.Status).IsAvailable()
}

func providerModelItemFromEntry(m providerModelEntry) (ProviderModelItem, bool) {
	if !isUsableProviderModel(m) {
		return ProviderModelItem{}, false
	}
	id := providerModelEntryID(m)
	name := providerModelEntryName(m)
	if name == "" {
		name = id
	}
	return ProviderModelItem{ID: id, Name: name, BillingMultiplier: m.BillingMultiplier}, true
}

// preserveManagedAuthSecrets keeps OAuth/SSO credentials when the UI saves
// provider settings without an API Key field (tokens are internal).
func preserveManagedAuthSecrets(incoming, existing []corelib.MaclawLLMProvider) []corelib.MaclawLLMProvider {
	if len(incoming) == 0 || len(existing) == 0 {
		return incoming
	}
	byName := make(map[string]corelib.MaclawLLMProvider, len(existing))
	for _, p := range existing {
		byName[p.Name] = p
	}
	for i, p := range incoming {
		kind := normalizeMaclawLLMAuthTypeKind(p.AuthType)
		if !kind.IsOAuth() && p.AuthType != "sso" {
			continue
		}
		old, ok := byName[p.Name]
		if !ok {
			continue
		}
		// xAI-Grok is OAuth-only. Do not revive an API key from the legacy
		// configuration when its provider entry has been migrated to OAuth.
		if p.Name == "xAI-Grok" && !normalizeMaclawLLMAuthTypeKind(old.AuthType).IsOAuth() {
			continue
		}
		if strings.TrimSpace(p.Key) == "" && strings.TrimSpace(old.Key) != "" {
			incoming[i].Key = old.Key
		}
		// A different access token is a new login grant. The previous refresh
		// token belongs to the grant that was just replaced. Settings saves
		// omit the key, and those still keep the stored refresh token.
		newGrant := strings.TrimSpace(p.Key) != "" && strings.TrimSpace(p.Key) != strings.TrimSpace(old.Key)
		if !newGrant && strings.TrimSpace(p.RefreshToken) == "" && strings.TrimSpace(old.RefreshToken) != "" {
			incoming[i].RefreshToken = old.RefreshToken
		}
		if !newGrant && incoming[i].OAuthIssuedAt == 0 && old.OAuthIssuedAt != 0 {
			incoming[i].OAuthIssuedAt = old.OAuthIssuedAt
		}
		if strings.TrimSpace(p.OAuthAccessToken) == "" && strings.TrimSpace(old.OAuthAccessToken) != "" {
			incoming[i].OAuthAccessToken = old.OAuthAccessToken
		}
		if !newGrant && p.TokenExpiresAt == 0 && old.TokenExpiresAt != 0 {
			incoming[i].TokenExpiresAt = old.TokenExpiresAt
		}
	}
	return incoming
}

func overlayManagedAuthFromList(provider corelib.MaclawLLMProvider, existing []corelib.MaclawLLMProvider) corelib.MaclawLLMProvider {
	name := strings.TrimSpace(provider.Name)
	for _, persisted := range existing {
		if !strings.EqualFold(strings.TrimSpace(persisted.Name), name) {
			continue
		}
		if persisted.Name == "xAI-Grok" && !normalizeMaclawLLMAuthTypeKind(persisted.AuthType).IsOAuth() {
			return provider
		}
		if key := strings.TrimSpace(persisted.Key); key != "" {
			provider.Key = key
		}
		if token := strings.TrimSpace(persisted.OAuthAccessToken); token != "" {
			provider.OAuthAccessToken = token
		}
		if token := strings.TrimSpace(persisted.RefreshToken); token != "" {
			provider.RefreshToken = token
		}
		if persisted.TokenExpiresAt != 0 {
			provider.TokenExpiresAt = persisted.TokenExpiresAt
		}
		return provider
	}
	return provider
}

// urlsMatchForModelFetch reports whether two provider base URLs refer to the
// same API host for model discovery (exact or parent/child path).
func urlsMatchForModelFetch(a, b string) bool {
	a = strings.TrimRight(strings.ToLower(strings.TrimSpace(a)), "/")
	b = strings.TrimRight(strings.ToLower(strings.TrimSpace(b)), "/")
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// resolveAPIKeyForModelFetch looks up a managed OAuth/SSO (or saved API) key for
// the given provider base URL when the frontend did not supply one.
//
// Match order:
//  1. exact URL match (preferred — avoids prefix collisions)
//  2. parent/child path match
//
// Within each tier, prefer OAuth/SSO providers over plain API-key entries.
func (a *App) resolveAPIKeyForModelFetch(baseURL string) string {
	return a.lookupAPIKeyForModelFetch(baseURL, true)
}

// lookupAPIKeyForModelFetch matches a saved grant to baseURL. refresh is
// false for the MiniMax Code catalog. That login rotates a single-use
// refresh token inside the credential-store lock, on a background context,
// for up to three 15s attempts. Listing models is not the login check, so
// spending the token there can sign the account out and still hide the
// failure behind the preset. Chat and the token sync refresh on their own.
func (a *App) lookupAPIKeyForModelFetch(baseURL string, refresh bool) string {
	if a == nil {
		return ""
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return ""
	}

	cfg, err := a.LoadConfig()
	if err != nil {
		return ""
	}
	providers := normalizeMaclawLLMProviders(a.syncedMaclawLLMProviders(cfg))

	type candidate struct {
		idx      int
		provider corelib.MaclawLLMProvider
		score    int // exact+managed=6, exact=4, managed=2, other=0
	}
	var candidates []candidate
	for i, p := range providers {
		p = normalizeMaclawLLMProvider(p)
		if p.URL == "" {
			continue
		}
		exact := strings.EqualFold(strings.TrimRight(p.URL, "/"), baseURL)
		loose := !exact && urlsMatchForModelFetch(p.URL, baseURL)
		if !exact && !loose {
			continue
		}
		kind := normalizeMaclawLLMAuthTypeKind(p.AuthType)
		managed := kind.IsOAuth() || p.AuthType == "sso"
		score := 0
		if exact {
			score += 4
		}
		if managed {
			score += 2
		}
		candidates = append(candidates, candidate{
			idx:      i,
			provider: p,
			score:    score,
		})
	}
	// exact+managed > exact > managed > other
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score > candidates[j].score
	})

	for _, c := range candidates {
		p := c.provider
		storeID := credentialStoreProviderID(p)
		if storeID != "" {
			// Best-effort refresh so model listing works after token expiry.
			// MiniMax Code passes refresh=false; see lookupAPIKeyForModelFetch.
			if refresh && a.credentialStore != nil {
				_ = a.ensureOAuthTokenViaStore(p, c.idx)
			}
			if key := a.resolveProviderKeyFromStore(p); key != "" {
				return key
			}
		}
		if key := strings.TrimSpace(p.Key); key != "" {
			return key
		}
		// OAuthAccessToken is not always an API key. For GitHub Copilot it holds
		// the long-lived GitHub token; the short-lived Copilot token is in Key /
		// credential store RawAccessToken. Never fall back to it for copilot.
		if storeID != "github-copilot" {
			if key := strings.TrimSpace(p.OAuthAccessToken); key != "" {
				return key
			}
		}
	}
	return ""
}

// traeStoredDevicePair reads the stored login machine/device pair for one
// Trae realm from the credential store. Empty strings when nothing is saved.
func (a *App) traeStoredDevicePair(profile trae.Profile) (string, string) {
	if a == nil || a.credentialStore == nil {
		return "", ""
	}
	data := a.GetMaclawLLMProviders()
	for _, provider := range data.Providers {
		if !corelib.MaclawLLMProviderNameEqual(provider.Name, profile.Name) || !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() {
			continue
		}
		stored, err := a.credentialStore.Read(profile.StoreID)
		if err != nil || stored == nil {
			return "", ""
		}
		return strings.TrimSpace(stored.MachineID), strings.TrimSpace(stored.DeviceID)
	}
	return "", ""
}

func isOpenCodeZenProvider(provider corelib.MaclawLLMProvider) bool {
	if strings.EqualFold(strings.TrimSpace(provider.ImportSource), configfile.ExternalAgentSourceOpenCode) {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(provider.Name), configfile.ExternalAgentProviderOpenCode) {
		return true
	}
	return isOpenCodeZenURL(provider.URL)
}

func isOpenCodeZenURL(baseURL string) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return false
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "opencode.ai" && !strings.HasSuffix(host, ".opencode.ai") {
		return false
	}
	return strings.Contains(strings.ToLower(u.Path), "/zen")
}

var (
	fetchProviderModelsHTTPClientMu      sync.Mutex
	fetchProviderModelsHTTPClientForTest *http.Client
)

const (
	workBuddyCatalogTTL      = 10 * time.Minute
	workBuddyCatalogCacheCap = 64
)

type workBuddyCatalogHit struct {
	at    time.Time
	specs []workbuddy.ModelSpec
}

var workBuddyCatalogCache = struct {
	sync.Mutex
	items map[string]workBuddyCatalogHit
}{items: map[string]workBuddyCatalogHit{}}

// pruneWorkBuddyCatalogCacheLocked drops expired catalog lookups and keeps the
// cache bounded. The key carries the account access token, so credential
// rotation would otherwise leave one model list per old token for the process
// lifetime. The caller holds workBuddyCatalogCache.Mutex.
func pruneWorkBuddyCatalogCacheLocked(now time.Time, keepKey string) {
	for key, hit := range workBuddyCatalogCache.items {
		if now.Sub(hit.at) >= workBuddyCatalogTTL {
			delete(workBuddyCatalogCache.items, key)
		}
	}
	for len(workBuddyCatalogCache.items) >= workBuddyCatalogCacheCap {
		oldest := ""
		var oldestAt time.Time
		for key, hit := range workBuddyCatalogCache.items {
			if key == keepKey {
				continue
			}
			if oldest == "" || hit.at.Before(oldestAt) {
				oldest = key
				oldestAt = hit.at
			}
		}
		if oldest == "" {
			break
		}
		delete(workBuddyCatalogCache.items, oldest)
	}
}

func (a *App) workBuddyModelCatalog(profile workbuddy.Profile, apiKey string) []workbuddy.ModelSpec {
	specs := workbuddy.Allowlist(profile.ID)
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return specs
	}
	cred := workbuddy.AccountCredential{AccessToken: apiKey}
	hasStoredAccount := false
	if a != nil && a.credentialStore != nil {
		if stored, err := a.credentialStore.Read(profile.StoreID); err == nil && stored != nil {
			hasStoredAccount = true
			cred.UserID = strings.TrimSpace(stored.UserID)
			cred.EnterpriseID = strings.TrimSpace(stored.EnterpriseID)
			cred.Domain = strings.TrimSpace(stored.Domain)
			cred.RefreshToken = strings.TrimSpace(stored.RefreshToken)
			if token := strings.TrimSpace(stored.AccessToken); token != "" {
				cred.AccessToken = token
			}
		}
	}
	cacheKey := profile.ID + "\n" + cred.AccessToken
	workBuddyCatalogCache.Lock()
	if hit, ok := workBuddyCatalogCache.items[cacheKey]; ok {
		if time.Since(hit.at) < workBuddyCatalogTTL {
			workBuddyCatalogCache.Unlock()
			return hit.specs
		}
		delete(workBuddyCatalogCache.items, cacheKey)
	}
	workBuddyCatalogCache.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	upstream, err := workbuddy.FetchModels(ctx, profile, cred, llmOrEnvProxy)
	if err != nil && isWorkBuddyAuthError(err) && a != nil && (hasStoredAccount || strings.TrimSpace(cred.RefreshToken) != "") {
		refreshCtx, refreshCancel := context.WithTimeout(context.Background(), 15*time.Second)
		refreshedCfg, rotated := a.refreshLLMConfigAfterAuthErrorCtx(refreshCtx, corelib.MaclawLLMConfig{
			ProviderName:          profile.Name,
			URL:                   profile.ChatURL,
			Key:                   cred.AccessToken,
			AuthType:              "oauth",
			WorkBuddyRefreshToken: cred.RefreshToken,
			WorkBuddyUserID:       cred.UserID,
			WorkBuddyEnterpriseID: cred.EnterpriseID,
			WorkBuddyDomain:       cred.Domain,
		})
		refreshCancel()
		if rotated {
			cred.AccessToken = strings.TrimSpace(refreshedCfg.Key)
			if strings.TrimSpace(refreshedCfg.WorkBuddyRefreshToken) != "" {
				cred.RefreshToken = strings.TrimSpace(refreshedCfg.WorkBuddyRefreshToken)
			}
			if strings.TrimSpace(refreshedCfg.WorkBuddyUserID) != "" {
				cred.UserID = strings.TrimSpace(refreshedCfg.WorkBuddyUserID)
			}
			if strings.TrimSpace(refreshedCfg.WorkBuddyEnterpriseID) != "" {
				cred.EnterpriseID = strings.TrimSpace(refreshedCfg.WorkBuddyEnterpriseID)
			}
			if strings.TrimSpace(refreshedCfg.WorkBuddyDomain) != "" {
				cred.Domain = strings.TrimSpace(refreshedCfg.WorkBuddyDomain)
			}
			cacheKey = profile.ID + "\n" + cred.AccessToken
			retryCtx, retryCancel := context.WithTimeout(context.Background(), 4*time.Second)
			upstream, err = workbuddy.FetchModels(retryCtx, profile, cred, llmOrEnvProxy)
			retryCancel()
		}
	}
	if err != nil {
		log.Printf("[FetchProviderModels] workbuddy live catalog failed provider=%s: %v", profile.Name, err)
		return specs
	}
	merged := workbuddy.MergeCatalog(profile.ID, upstream)
	now := time.Now()
	workBuddyCatalogCache.Lock()
	if workBuddyCatalogCache.items == nil {
		workBuddyCatalogCache.items = make(map[string]workBuddyCatalogHit)
	}
	pruneWorkBuddyCatalogCacheLocked(now, cacheKey)
	workBuddyCatalogCache.items[cacheKey] = workBuddyCatalogHit{at: now, specs: merged}
	workBuddyCatalogCache.Unlock()
	return merged
}

func fetchProviderModelsHTTPClient() *http.Client {
	fetchProviderModelsHTTPClientMu.Lock()
	defer fetchProviderModelsHTTPClientMu.Unlock()
	if fetchProviderModelsHTTPClientForTest != nil {
		return fetchProviderModelsHTTPClientForTest
	}
	return maclawLLMSharedClient(15 * time.Second)
}

func setFetchProviderModelsHTTPClientForTest(client *http.Client) {
	fetchProviderModelsHTTPClientMu.Lock()
	fetchProviderModelsHTTPClientForTest = client
	fetchProviderModelsHTTPClientMu.Unlock()
}

// FetchProviderModels 通过 {baseURL}/models 端点获取服务商可用的模型列表。
// 适用于所有 OpenAI / Anthropic 兼容的 API 服务商。
//
// 参数：
//   - baseURL: 服务商 API 基础地址（如 https://api.deepseek.com/v1）
//   - apiKey: API Key（OAuth/SSO 可为空，后端从内部凭证解析）
//   - protocol: "openai"（默认）或 "anthropic"
//
// 前端在 MaClaw LLM 配置面板和编程工具配置面板中调用此函数，
// 让用户从服务商实际支持的模型中选择，而非手动输入模型名。
func (a *App) FetchProviderModels(baseURL, apiKey, protocol, userAgent, providerName string) ([]ProviderModelItem, error) {
	return a.fetchProviderModels(baseURL, apiKey, protocol, userAgent, providerName, true)
}

func (a *App) fetchProviderModels(baseURL, apiKey, protocol, userAgent, providerName string, sortModels bool) ([]ProviderModelItem, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	apiKey = strings.TrimSpace(apiKey)
	protocol = strings.TrimSpace(protocol)

	if windsurf.MatchesProvider("", baseURL) {
		if apiKey == "" {
			apiKey = a.resolveAPIKeyForModelFetch(baseURL)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		log.Printf("[FetchProviderModels] devin catalog url=%s keyLen=%d", baseURL, len(apiKey))
		models, err := windsurf.ListModels(ctx, baseURL, apiKey)
		if err != nil {
			log.Printf("[FetchProviderModels] devin catalog failed: %v", err)
			return nil, err
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			name := model.Name
			if name == "" {
				name = model.ID
			}
			items = append(items, ProviderModelItem{ID: model.ID, Name: name})
		}
		log.Printf("[FetchProviderModels] devin catalog: %d models", len(items))
		return items, nil
	}

	if profile, ok := workbuddy.ProfileByURL(baseURL); ok {
		if apiKey == "" {
			apiKey = a.resolveAPIKeyForModelFetch(baseURL)
		}
		specs := a.workBuddyModelCatalog(profile, apiKey)
		items := make([]ProviderModelItem, 0, len(specs))
		for _, spec := range specs {
			name := spec.Name
			if name == "" {
				name = spec.ID
			}
			items = append(items, ProviderModelItem{ID: spec.ID, Name: name})
		}
		return items, nil
	}

	// Qoder serves its catalog on the site inference host only; there is no
	// OpenAI-style /models endpoint to probe. Both editions share the chat
	// URL, so fetchQoderCatalogModels resolves the edition from credentials.
	if cursorcode.Matches(providerName, baseURL) {
		items := make([]ProviderModelItem, 0, len(cursorcode.Models()))
		for _, id := range cursorcode.Models() {
			items = append(items, ProviderModelItem{ID: id, Name: id})
		}
		return items, nil
	}

	// Gemini Ultra uses a DPoP-bound per-user-quota OAuth grant; Google's
	// /v1beta/models endpoint expects an API key instead.
	if googleaiultra.IsProviderName(providerName) {
		models := googleaiultra.DefaultModels()
		items := make([]ProviderModelItem, 0, len(models))
		for _, id := range models {
			items = append(items, ProviderModelItem{ID: id, Name: id})
		}
		return items, nil
	}

	if qoder.IsChatBaseURL(baseURL) {
		return a.fetchQoderCatalogModels(providerName)
	}

	// Trae serves its catalog on the realm chat host only; there is no
	// OpenAI-style /models endpoint to probe.
	if profile, ok := trae.ProfileByChatHost(baseURL); ok {
		if apiKey == "" {
			// Best-effort refresh via the shared resolver so listing works
			// after token expiry, exactly like the WorkBuddy catalog read.
			apiKey = a.resolveAPIKeyForModelFetch(baseURL)
		}
		machineID, deviceID := a.traeStoredDevicePair(profile)
		models, _, err := trae.ListModels(context.Background(), profile, apiKey, machineID, deviceID)
		if err != nil {
			return nil, err
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			name := model.DisplayName
			if name == "" {
				name = model.ID
			}
			items = append(items, ProviderModelItem{ID: model.ID, Name: name})
		}
		if len(items) > 0 {
			return items, nil
		}
		return nil, fmt.Errorf("%s 模型列表为空", profile.Name)
	}

	// DevEco Code lists models on the account host, not a /models path.
	if devecocode.IsAPIBase(baseURL) || devecocode.IsProviderName(providerName) {
		if apiKey == "" {
			apiKey = a.resolveAPIKeyForModelFetch(baseURL)
		}
		models, err := devecocode.ListModels(context.Background(), apiKey)
		if err != nil || len(models) == 0 {
			// The account catalog wins; the built-in list only backs failures.
			specs := devecocode.FallbackModelSpecs()
			items := make([]ProviderModelItem, 0, len(specs))
			for _, spec := range specs {
				items = append(items, ProviderModelItem{ID: spec.ID, Name: spec.ID})
			}
			return items, nil
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			items = append(items, ProviderModelItem{ID: model.ID, Name: model.ID})
		}
		return items, nil
	}

	// LobsterAI lists models on the account host, not a /models path.
	if lobsterai.IsAPIBase(baseURL) {
		if apiKey == "" {
			apiKey = a.resolveAPIKeyForModelFetch(baseURL)
		}
		models, err := lobsterai.ListModels(context.Background(), apiKey)
		if err != nil {
			// The remote catalog wins; the built-in list only backs failures.
			items := make([]ProviderModelItem, 0, len(lobsterai.ModelList()))
			for _, model := range lobsterai.ModelList() {
				items = append(items, ProviderModelItem{ID: model.ID, Name: model.Name})
			}
			return items, nil
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			name := model.Name
			if name == "" {
				name = model.ID
			}
			items = append(items, ProviderModelItem{ID: model.ID, Name: name})
		}
		if len(items) > 0 {
			return items, nil
		}
	}

	// MiniMax Code's messages root is not a models root. The Anthropic SDK
	// would GET .../llm/v1/models and the gateway answers 503
	// direct_route_not_configured. The catalog sits beside /llm; the preset
	// covers a route that is down. The provider name is the site: an edited
	// URL, including the other region's real catalog, is not where this
	// row's bearer goes. A nameless coding-host URL that does not normalize
	// is rewritten to that host's messages root.
	_, endpointErr := minimaxcode.ModelsEndpoint(baseURL)
	named, namedOK := minimaxcode.ProfileByName(providerName)
	if namedOK || endpointErr == nil || minimaxcode.IsCodingEndpoint(baseURL) {
		if namedOK {
			baseURL = named.APIBase
		} else if endpointErr != nil {
			if profile, ok := minimaxcode.ProfileFor("", baseURL); ok {
				baseURL = profile.APIBase
			}
		}
		return a.fetchMiniMaxCodeModels(baseURL, apiKey, providerName)
	}

	// ChatGPT / Codex subscription (chatgpt.com/backend-api) does not expose a
	// standard OpenAI-compatible /models endpoint. Using GET /models returns
	// HTTP 403 even with a valid OAuth token. Handle it on a dedicated path.
	if llm.IsCodexSubscriptionEndpoint(baseURL) {
		return a.fetchCodexSubscriptionModels(baseURL, apiKey, userAgent, sortModels)
	}

	if isACPLLMProtocol(protocol, baseURL) {
		items, err := a.fetchACPLLMProviderModels(baseURL, providerName)
		if err != nil {
			log.Printf("[FetchProviderModels] ACP/CLI model discovery failed url=%q: %v", baseURL, err)
			return []ProviderModelItem{}, err
		}
		return items, nil
	}

	// OAuth/SSO providers manage tokens internally. When the frontend does not
	// (or cannot) pass a key, resolve it from credential store / saved config.
	if apiKey == "" {
		apiKey = a.resolveAPIKeyForModelFetch(baseURL)
	}

	maskedKey := "***"
	if len(apiKey) > 8 {
		maskedKey = apiKey[:4] + "..." + apiKey[len(apiKey)-4:]
	}
	log.Printf("[FetchProviderModels] start: url=%q protocol=%q userAgent=%q keyLen=%d key=%s", baseURL, protocol, userAgent, len(apiKey), maskedKey)

	if baseURL == "" {
		return nil, fmt.Errorf("API 地址为空，请先填写 API Endpoint")
	}
	if apiKey == "" {
		return nil, fmt.Errorf("API Key 为空：请先填写 API Key，或完成 OAuth/SSO 登录")
	}

	// Model discovery protocol override for hybrid gateways. CodeGen speaks
	// Anthropic wire protocol for chat (/v1/messages) but its /v1/models
	// endpoint only accepts OpenAI-style Bearer token auth. The Anthropic SDK
	// sends x-api-key + anthropic-version headers which CodeGen rejects (400).
	// Override to OpenAI so doFetchModelsRequest uses Authorization: Bearer.
	if strings.EqualFold(protocol, "anthropic") && corelib.IsCodeGenURL(baseURL) {
		log.Printf("[FetchProviderModels] protocol override: %q -> \"openai\" (CodeGen hybrid gateway)", protocol)
		protocol = "openai"
	}

	client := fetchProviderModelsHTTPClient()
	if strings.EqualFold(protocol, "anthropic") {
		log.Printf("[FetchProviderModels] using Anthropic SDK for model listing")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		models, err := llm.ListAnthropicModelsWithSDK(ctx, corelib.MaclawLLMConfig{
			URL:       baseURL,
			Key:       apiKey,
			Protocol:  "anthropic",
			AgentType: userAgent,
		}, client)
		if err != nil {
			log.Printf("[FetchProviderModels] Anthropic SDK error: %v", err)
			return nil, fmt.Errorf("fetch anthropic models with sdk: %w", err)
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			name := model.DisplayName
			if name == "" {
				name = model.ID
			}
			items = append(items, ProviderModelItem{ID: model.ID, Name: name})
		}
		if len(items) == 0 {
			log.Printf("[FetchProviderModels] Anthropic SDK returned empty model list")
			return nil, fmt.Errorf("anthropic sdk returned empty model list")
		}
		if sortModels {
			sort.Slice(items, func(i, j int) bool {
				return items[i].ID < items[j].ID
			})
		}
		log.Printf("[FetchProviderModels] success via Anthropic SDK: %d models", len(items))
		return items, nil
	}

	if strings.EqualFold(strings.TrimSpace(protocol), "google") || strings.EqualFold(strings.TrimSpace(protocol), "gemini") {
		log.Printf("[FetchProviderModels] using Google generateContent model listing")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		models, err := llm.ListGoogleModels(ctx, corelib.MaclawLLMConfig{
			URL:       baseURL,
			Key:       apiKey,
			Protocol:  "google",
			AgentType: userAgent,
		}, client)
		if err != nil {
			log.Printf("[FetchProviderModels] Google model list error: %v", err)
			return nil, fmt.Errorf("获取模型列表失败: %w", err)
		}
		items := make([]ProviderModelItem, 0, len(models))
		for _, model := range models {
			name := model.DisplayName
			if name == "" {
				name = model.ID
			}
			items = append(items, ProviderModelItem{ID: model.ID, Name: name})
		}
		if len(items) == 0 {
			log.Printf("[FetchProviderModels] Google model list was empty")
			return nil, fmt.Errorf("google model list returned empty")
		}
		if sortModels {
			sort.Slice(items, func(i, j int) bool {
				return items[i].ID < items[j].ID
			})
		}
		log.Printf("[FetchProviderModels] success via Google model list: %d models", len(items))
		return items, nil
	}

	candidates := openAIModelsEndpointCandidates(normalizeOpenAIProbeBaseURL(baseURL, userAgent), protocol)
	log.Printf("[FetchProviderModels] using OpenAI protocol, endpoint candidates: %v", candidates)

	var resp *http.Response
	var err error
	for _, endpoint := range candidates {
		log.Printf("[FetchProviderModels] trying endpoint: %s", endpoint)
		r, e := a.doFetchModelsRequest(client, endpoint, apiKey, protocol, userAgent)
		if e != nil {
			log.Printf("[FetchProviderModels] endpoint %s failed: %v", endpoint, e)
			err = e
			continue
		}
		if r.StatusCode == http.StatusNotFound {
			log.Printf("[FetchProviderModels] endpoint %s returned 404, trying next", endpoint)
			r.Body.Close()
			continue
		}
		log.Printf("[FetchProviderModels] endpoint %s returned HTTP %d", endpoint, r.StatusCode)
		resp = r
		break
	}
	if resp == nil {
		if err != nil {
			log.Printf("[FetchProviderModels] all endpoints failed, last error: %v", err)
			return nil, fmt.Errorf("获取模型列表失败: %w", err)
		}
		log.Printf("[FetchProviderModels] all endpoints returned 404")
		return nil, fmt.Errorf("服务器返回 HTTP 404: 模型列表端点不存在，请检查 API 地址是否正确")
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 128*1024))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		log.Printf("[FetchProviderModels] auth failed: HTTP %d, body=%s", resp.StatusCode, truncateCodeGenStr(string(body), 200))
		return nil, fmt.Errorf("认证失败 (HTTP %d)，请检查 API Key 是否正确", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		log.Printf("[FetchProviderModels] unexpected status: HTTP %d, body=%s", resp.StatusCode, truncateCodeGenStr(string(body), 200))
		return nil, fmt.Errorf("服务器返回 HTTP %d: %s", resp.StatusCode, truncateCodeGenStr(string(body), 256))
	}

	// 解析响应——兼容多种格式：
	// 1. OpenAI 格式：{"data": [{"id": "...", "owned_by": "..."}]}
	// 2. Anthropic 格式：{"models": [{"id": "...", "display_name": "..."}]}
	// 3. 简单数组格式：[{"id": "..."}, ...]

	var items []ProviderModelItem

	// 先尝试解析为 JSON 对象（OpenAI / Anthropic 格式）
	var objResult struct {
		Data   []providerModelEntry `json:"data"`
		Models []providerModelEntry `json:"models"`
	}

	parsed := false
	if err := json.Unmarshal(body, &objResult); err == nil {
		// 优先 Anthropic 格式
		if len(objResult.Models) > 0 {
			for _, m := range objResult.Models {
				if item, ok := providerModelItemFromEntry(m); ok {
					items = append(items, item)
				}
			}
			parsed = true
		} else if len(objResult.Data) > 0 {
			for _, m := range objResult.Data {
				if item, ok := providerModelItemFromEntry(m); ok {
					items = append(items, item)
				}
			}
			parsed = true
		}
	}

	// 对象格式未解析出结果时，尝试解析为简单数组格式：[{"id": "..."}, ...]
	if !parsed {
		var arr []providerModelEntry
		if err := json.Unmarshal(body, &arr); err == nil && len(arr) > 0 {
			for _, m := range arr {
				if item, ok := providerModelItemFromEntry(m); ok {
					items = append(items, item)
				}
			}
		}
	}

	if len(items) == 0 {
		log.Printf("[FetchProviderModels] parsed response but got 0 models, bodyLen=%d", len(body))
		return nil, fmt.Errorf("服务商返回了空的模型列表")
	}

	// CodeGen returns both "auto" (unusable shorthand) and "qax-codegen/Auto"
	// (canonical name). Filter out the bare "auto" to avoid user confusion —
	// selecting it would cause 400 errors on both OpenAI and Anthropic endpoints.
	if corelib.IsCodeGenURL(baseURL) {
		filtered := items[:0]
		for _, item := range items {
			if !strings.EqualFold(item.ID, corelib.CodeGenAutoModelAlias) {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) > 0 {
			items = filtered
		}
	}

	if sortModels {
		// 按 ID 排序，方便普通服务商模型浏览；CodeGen 调用保留服务端顺序。
		sort.Slice(items, func(i, j int) bool {
			return items[i].ID < items[j].ID
		})
	}

	modelIDs := make([]string, 0, min(len(items), 5))
	for i, item := range items {
		if i >= 5 {
			break
		}
		modelIDs = append(modelIDs, item.ID)
	}
	log.Printf("[FetchProviderModels] success: %d models, first5=%v", len(items), modelIDs)
	return items, nil
}

// codexSubscriptionModelCatalog is the built-in fallback when ChatGPT's
// codex/models endpoint is unavailable. Keep ids aligned with Codex CLI.
func codexSubscriptionModelCatalog() []ProviderModelItem {
	ids := []string{
		"gpt-5.6-luna",
		"gpt-5.6-terra",
		"gpt-5.6-sol",
		"gpt-5.5",
		"gpt-5.4",
		"gpt-5.4-mini",
		"gpt-5.3-codex",
		"gpt-5.3-codex-spark",
		"gpt-5.2",
		"gpt-5.2-codex",
		"gpt-5.1",
		"gpt-5.1-codex-max",
		"gpt-5.1-codex-mini",
	}
	items := make([]ProviderModelItem, 0, len(ids))
	for _, id := range ids {
		items = append(items, ProviderModelItem{ID: id, Name: id})
	}
	return items
}

// resolveCodexAuthToken picks the JWT access token for ChatGPT backend-api.
// sk- API keys from token-exchange cannot call chatgpt.com/backend-api.
func (a *App) resolveCodexAuthToken(baseURL, frontendKey string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	pickJWT := func(key, raw string) string {
		raw = strings.TrimSpace(raw)
		key = strings.TrimSpace(key)
		// Prefer raw OAuth JWT (eyJ...) over exchanged sk- API keys.
		if raw != "" && !strings.HasPrefix(raw, "sk-") {
			return raw
		}
		if key != "" && !strings.HasPrefix(key, "sk-") {
			return key
		}
		return ""
	}

	if a != nil {
		if cfg, err := a.LoadConfig(); err == nil {
			for _, p := range normalizeMaclawLLMProviders(a.syncedMaclawLLMProviders(cfg)) {
				p = normalizeMaclawLLMProvider(p)
				if !urlsMatchForModelFetch(p.URL, baseURL) {
					continue
				}
				if storeID := credentialStoreProviderID(p); storeID != "" && a.credentialStore != nil {
					if cred, err := a.credentialStore.Read(storeID); err == nil && cred != nil {
						if tok := pickJWT(cred.AccessToken, cred.RawAccessToken); tok != "" {
							return tok
						}
					}
				}
				if tok := pickJWT(p.Key, p.OAuthAccessToken); tok != "" {
					return tok
				}
			}
		}
	}

	frontendKey = strings.TrimSpace(frontendKey)
	if frontendKey != "" && !strings.HasPrefix(frontendKey, "sk-") {
		return frontendKey
	}
	// A platform API key is never valid for the ChatGPT subscription backend.
	// Returning an empty token makes the caller use its built-in model catalog.
	return ""
}

// fetchCodexSubscriptionModels lists models for OpenAI ChatGPT OAuth (Codex).
// Tries GET {base}/codex/models with Codex headers; on failure returns a built-in catalog.
func (a *App) fetchCodexSubscriptionModels(baseURL, frontendKey, userAgent string, sortModels bool) ([]ProviderModelItem, error) {
	token := a.resolveCodexAuthToken(baseURL, frontendKey)
	if token == "" {
		// Still return catalog so the user can pick a model after login state is partial.
		log.Printf("[FetchProviderModels] codex: no auth token, returning built-in catalog")
		return codexSubscriptionModelCatalog(), nil
	}

	ua := strings.TrimSpace(userAgent)
	if ua == "" {
		ua = "openclaw"
	}

	// Normalize to .../backend-api then append /codex/models
	endpoint := strings.TrimRight(baseURL, "/")
	endpoint = strings.TrimSuffix(endpoint, "/codex/models")
	endpoint = strings.TrimSuffix(endpoint, "/codex")
	endpoint = strings.TrimSuffix(endpoint, "/models")
	endpoint = strings.TrimRight(endpoint, "/") + "/codex/models"

	client := maclawLLMSharedClient(15 * time.Second)
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		log.Printf("[FetchProviderModels] codex: build request failed: %v", err)
		return codexSubscriptionModelCatalog(), nil
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", ua)
	req.Header.Set("originator", "codex_cli_rs")
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("Accept", "application/json")
	if accountID, _ := oauth.ExtractAccountIDFromJWT(token); accountID != "" {
		req.Header.Set("chatgpt-account-id", accountID)
	}

	log.Printf("[FetchProviderModels] codex: GET %s (tokenLen=%d)", endpoint, len(token))
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[FetchProviderModels] codex: request failed: %v, using built-in catalog", err)
		return codexSubscriptionModelCatalog(), nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if resp.StatusCode != http.StatusOK {
		log.Printf("[FetchProviderModels] codex: HTTP %d body=%s, using built-in catalog",
			resp.StatusCode, truncateCodeGenStr(string(body), 200))
		return codexSubscriptionModelCatalog(), nil
	}

	items := parseProviderModelsJSON(body)
	if len(items) == 0 {
		log.Printf("[FetchProviderModels] codex: empty remote list, using built-in catalog")
		return codexSubscriptionModelCatalog(), nil
	}
	if sortModels {
		sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	}
	log.Printf("[FetchProviderModels] codex: success %d models", len(items))
	return items, nil
}

// parseProviderModelsJSON extracts model items from OpenAI / Anthropic / array shapes.
func parseProviderModelsJSON(body []byte) []ProviderModelItem {
	var items []ProviderModelItem
	var objResult struct {
		Data   []providerModelEntry `json:"data"`
		Models []providerModelEntry `json:"models"`
	}
	if err := json.Unmarshal(body, &objResult); err == nil {
		src := objResult.Models
		if len(src) == 0 {
			src = objResult.Data
		}
		for _, m := range src {
			if item, ok := providerModelItemFromEntry(m); ok {
				items = append(items, item)
			}
		}
		if len(items) > 0 {
			return items
		}
	}
	var arr []providerModelEntry
	if err := json.Unmarshal(body, &arr); err == nil {
		for _, m := range arr {
			if item, ok := providerModelItemFromEntry(m); ok {
				items = append(items, item)
			}
		}
	}
	return items
}

// doFetchModelsRequest 发送 GET 请求到指定的 models 端点。
// 提取为独立方法以支持 FetchProviderModels 中的 fallback 重试。
func (a *App) doFetchModelsRequest(client *http.Client, endpoint, apiKey, protocol, userAgent string) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("构建请求失败: %w", err)
	}
	ua := strings.TrimSpace(userAgent)
	if corelib.IsCodeGenURL(endpoint) {
		ua = corelib.NormalizeCodeGenClientName(ua)
	} else if ua == "" {
		ua = "openclaw"
	}
	req.Header.Set("User-Agent", ua)
	if protocol == "anthropic" {
		corelib.SetAnthropicAuthHeaders(req, apiKey)
	} else {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	if a.isXAIOAuthModelFetch(endpoint, apiKey) {
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	}
	if a.isKimiCodeOAuthModelFetch(endpoint, apiKey) {
		kimicode.ApplyHTTPHeaders(req.Header)
	}
	corelib.SetCodeGenClientNameHeaderIfNeededWithName(req, ua)
	corelib.SetOpenCodeSessionHeaderIfNeeded(req, "")
	return client.Do(req)
}

func (a *App) isKimiCodeOAuthModelFetch(endpoint, apiKey string) bool {
	if a == nil || apiKey == "" || !kimicode.IsCodingEndpoint(endpoint) {
		return false
	}
	for _, provider := range a.GetMaclawLLMProviders().Providers {
		if !kimicode.Matches(corelib.MaclawLLMConfig{ProviderName: provider.Name, URL: provider.URL, AuthType: provider.AuthType}) ||
			!urlsMatchForModelFetch(provider.URL, endpoint) {
			continue
		}
		if resolved := a.resolveProviderKeyFromStore(provider); resolved == apiKey || provider.Key == apiKey {
			return true
		}
	}
	return false
}

func (a *App) isXAIOAuthModelFetch(endpoint, apiKey string) bool {
	if a == nil || apiKey == "" {
		return false
	}
	for _, provider := range a.GetMaclawLLMProviders().Providers {
		if provider.Name != "xAI-Grok" || !normalizeMaclawLLMAuthTypeKind(provider.AuthType).IsOAuth() ||
			!urlsMatchForModelFetch(provider.URL, endpoint) {
			continue
		}
		if resolved := a.resolveProviderKeyFromStore(provider); resolved == apiKey || provider.Key == apiKey {
			return true
		}
	}
	return false
}

// truncateCodeGenStr 截断字符串到 maxLen，超出时追加 "..."。
// 注意：避免与 scheduled_task.go 中的 truncateStr 重名，故加 CodeGen 前缀。
func truncateCodeGenStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
