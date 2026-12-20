package guiapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 云端实例的逐实例模型切换（云端任务页头部芯片）。
//
// 职责边界：推送与凭据全部复用 cloud_agent_client.go 的现成链路
// （SetCloudAgentLLM / ResetCloudAgentLLM / cloudLLMSetFor / OAuth 令牌物化），
// 这里只补两件缺的东西——
//  1. **选择状态**：hub 行只存 display 的 llm_label/llm_model，编程实例的
//     编码（implement）模型 hub 根本不存，所以每次切换把完整选择记进
//     AppConfig.CloudAgentModelPins，读回与半边重推都以此为据；
//  2. **显式选择不被覆盖**：钉选过的实例退出「云端默认」扇出
//     （applyCloudAgentLLMDefaultAfterProfilesChange 跳过）。
//
// srv 每轮重读 llm.json，所以切换只影响下一轮对话；进行中的轮次不受影响。

// CloudAgentModelChoice is the task-page switcher's view of one cloud
// instance's model. Pinned false means the instance still follows the 云端
// Agent global default (the fields then mirror the hub row's display state);
// Official true means the Hub official model, either as a deliberate pin or
// because nothing custom is configured.
type CloudAgentModelChoice struct {
	Kind     string `json:"kind"` // "session" | "coding"
	Official bool   `json:"official"`
	Pinned   bool   `json:"pinned"`
	// Provider/Model is the review slot on a coding instance (the main
	// turn) and the only slot on a session instance.
	ProviderID   string `json:"providerId,omitempty"`
	ProviderName string `json:"providerName,omitempty"`
	Model        string `json:"model,omitempty"`
	// Coding* is the implement (编码) slot; empty on session instances.
	CodingProviderID   string `json:"codingProviderId,omitempty"`
	CodingProviderName string `json:"codingProviderName,omitempty"`
	CodingModel        string `json:"codingModel,omitempty"`
}

// cloud agent model switch slots. Empty (or "chat") addresses a session
// instance's single slot; on a coding instance "review" is the main turn
// model (the outer push set) and "implement" edits files (coding_implement).
const (
	cloudAgentModelSlotChat      = "chat"
	cloudAgentModelSlotReview    = "review"
	cloudAgentModelSlotImplement = "implement"
)

func normalizeCloudAgentModelSlot(slot string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(slot)) {
	case "", cloudAgentModelSlotChat:
		return cloudAgentModelSlotChat, nil
	case cloudAgentModelSlotReview:
		return cloudAgentModelSlotReview, nil
	case cloudAgentModelSlotImplement:
		return cloudAgentModelSlotImplement, nil
	default:
		return "", fmt.Errorf("无效的模型槽位 %q", slot)
	}
}

// GetCloudAgentModelChoice reads one instance's current model view. The pin
// wins when present (it is the operator's explicit choice); otherwise the
// hub row's display state is reported and Pinned stays false.
func (a *App) GetCloudAgentModelChoice(instanceID string) (CloudAgentModelChoice, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentModelChoice{}, errors.New("缺少云端实例")
	}
	row, err := a.getCloudAgentRow(instanceID)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	pin := a.cloudAgentModelPin(instanceID)
	return cloudAgentChoiceFromRow(pin, row), nil
}

// SwitchCloudAgentModel pins one instance to a desktop provider and model.
// slot "review" (or empty for a session instance) switches the main turn
// model; slot "implement" switches a coding instance's 编码 model. A coding
// push always carries BOTH slots in one write — the switched slot takes the
// new pair, the other slot is rebuilt from its pin, then from the 云端
// Agent default, and is dropped (the srv then serves the outer model for
// every phase) when neither resolves. Effect: the next conversation turn.
func (a *App) SwitchCloudAgentModel(instanceID, slot, providerID, model string) (CloudAgentModelChoice, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentModelChoice{}, errors.New("缺少云端实例")
	}
	slot, err := normalizeCloudAgentModelSlot(slot)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	providerID, model = strings.TrimSpace(providerID), strings.TrimSpace(model)
	if providerID == "" {
		return CloudAgentModelChoice{}, errors.New("缺少服务商")
	}
	if model == "" {
		return CloudAgentModelChoice{}, errors.New("缺少模型")
	}
	row, err := a.getCloudAgentRow(instanceID)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	coding := isCloudAgentCodingKind(row.Kind)
	if slot == cloudAgentModelSlotImplement && !coding {
		return CloudAgentModelChoice{}, errors.New("会话实例没有编码模型")
	}
	if coding && slot == cloudAgentModelSlotChat {
		// The main chip of a coding instance is the review slot.
		slot = cloudAgentModelSlotReview
	}

	provider, err := a.cloudAgentModelProvider(providerID)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	newSet := a.cloudLLMSetFor(provider, model)
	existing := a.cloudAgentModelPin(instanceID)
	pin := existing // keep the untouched slot
	pin.Official = false
	pin.UpdatedAt = time.Now().Unix()

	set := newSet
	switch {
	case !coding:
		pin.ProviderID = maclawLLMProviderIDForRead(provider)
		pin.ProviderName = strings.TrimSpace(provider.Name)
		pin.Model = model
		pin.CodingProviderID, pin.CodingProviderName, pin.CodingModel = "", "", ""
	case slot == cloudAgentModelSlotReview:
		pin.ProviderID = maclawLLMProviderIDForRead(provider)
		pin.ProviderName = strings.TrimSpace(provider.Name)
		pin.Model = model
		// The implement pair rides along so the split survives in one write.
		if impl := a.cloudAgentSlotSet(existing, cloudAgentModelSlotImplement); impl != nil {
			pin.CodingProviderID, pin.CodingProviderName, pin.CodingModel =
				impl.ProviderID, impl.ProviderName, impl.Model
			implement := *impl.set
			set.CodingImplement = &implement
		} else {
			pin.CodingProviderID, pin.CodingProviderName, pin.CodingModel = "", "", ""
		}
	default: // implement on a coding instance
		pin.CodingProviderID = maclawLLMProviderIDForRead(provider)
		pin.CodingProviderName = strings.TrimSpace(provider.Name)
		pin.CodingModel = model
		if review := a.cloudAgentSlotSet(existing, cloudAgentModelSlotReview); review != nil {
			pin.ProviderID, pin.ProviderName, pin.Model =
				review.ProviderID, review.ProviderName, review.Model
			outer := *review.set
			set = outer
			implement := newSet
			set.CodingImplement = &implement
		} else {
			// No review pair to rebuild: the srv serves the outer set for
			// every phase, so the new model takes over the whole instance.
			// Record it on both slots so the chip and the next partial
			// re-push agree with what the srv now runs.
			pin.ProviderID = maclawLLMProviderIDForRead(provider)
			pin.ProviderName = strings.TrimSpace(provider.Name)
			pin.Model = model
		}
	}
	if _, err := a.SetCloudAgentLLM(instanceID, set); err != nil {
		return CloudAgentModelChoice{}, err
	}
	if err := a.saveCloudAgentModelPin(instanceID, pin); err != nil {
		return CloudAgentModelChoice{}, err
	}
	return cloudAgentChoiceFromPin(pin, row.Kind), nil
}

// ResetCloudAgentModelChoice returns one instance to the Hub official model
// and pins that choice, so the 云端 Agent default fan-out leaves it alone.
func (a *App) ResetCloudAgentModelChoice(instanceID string) (CloudAgentModelChoice, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentModelChoice{}, errors.New("缺少云端实例")
	}
	row, err := a.ResetCloudAgentLLM(instanceID)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	pin := corelib.CloudAgentModelPin{Official: true, UpdatedAt: time.Now().Unix()}
	if err := a.saveCloudAgentModelPin(instanceID, pin); err != nil {
		return CloudAgentModelChoice{}, err
	}
	return cloudAgentChoiceFromPin(pin, row.Kind), nil
}

// ClearCloudAgentCodingModel drops a coding instance's 编码 slot: the review
// model serves every phase again (the srv's pre-split behaviour), the pin
// keeps only the review pair. This is the 编码 section's follow row
// (与审查相同) in the task-page switcher.
func (a *App) ClearCloudAgentCodingModel(instanceID string) (CloudAgentModelChoice, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return CloudAgentModelChoice{}, errors.New("缺少云端实例")
	}
	row, err := a.getCloudAgentRow(instanceID)
	if err != nil {
		return CloudAgentModelChoice{}, err
	}
	if !isCloudAgentCodingKind(row.Kind) {
		return CloudAgentModelChoice{}, errors.New("会话实例没有编码模型")
	}
	existing := a.cloudAgentModelPin(instanceID)
	review := a.cloudAgentSlotSet(existing, cloudAgentModelSlotReview)
	if review == nil {
		return CloudAgentModelChoice{}, errors.New("无法重建审查模型，请先在菜单里选一次审查模型")
	}
	set := *review.set
	set.CodingImplement = nil
	if _, err := a.SetCloudAgentLLM(instanceID, set); err != nil {
		return CloudAgentModelChoice{}, err
	}
	pin := existing
	pin.Official = false
	pin.ProviderID, pin.ProviderName, pin.Model = review.ProviderID, review.ProviderName, review.Model
	pin.CodingProviderID, pin.CodingProviderName, pin.CodingModel = "", "", ""
	pin.UpdatedAt = time.Now().Unix()
	if err := a.saveCloudAgentModelPin(instanceID, pin); err != nil {
		return CloudAgentModelChoice{}, err
	}
	return cloudAgentChoiceFromPin(pin, row.Kind), nil
}

// getCloudAgentRow reads one instance row straight from the Hub.
func (a *App) getCloudAgentRow(instanceID string) (CloudAgentRow, error) {
	var row CloudAgentRow
	err := a.remoteControlJSON(http.MethodGet, "/api/v1/cloud-agents/"+url.PathEscape(strings.TrimSpace(instanceID)), nil, &row)
	if err != nil {
		return CloudAgentRow{}, err
	}
	return row, nil
}

func isCloudAgentCodingKind(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), "coding")
}

// cloudAgentModelPin reads this instance's pin; missing returns the zero
// value (the instance follows the 云端 Agent default).
func (a *App) cloudAgentModelPin(instanceID string) corelib.CloudAgentModelPin {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.CloudAgentModelPin{}
	}
	return cfg.CloudAgentModelPins[strings.TrimSpace(instanceID)]
}

// saveCloudAgentModelPin persists one instance's pin inside the whole pin
// map (PatchConfigFields replaces the field, never merges).
func (a *App) saveCloudAgentModelPin(instanceID string, pin corelib.CloudAgentModelPin) error {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return errors.New("缺少云端实例")
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return err
	}
	pins := make(map[string]corelib.CloudAgentModelPin, len(cfg.CloudAgentModelPins)+1)
	for id, existing := range cfg.CloudAgentModelPins {
		pins[id] = existing
	}
	pins[instanceID] = pin
	_, err = a.PatchConfigFields(map[string]interface{}{"cloud_agent_model_pins": pins})
	return err
}

// clearCloudAgentModelPin drops one instance's pin — called when the instance
// itself is deleted, so a dead id never lingers in the config. A no-op when
// nothing is pinned; a failed write leaves the pin rather than masking the
// delete that already succeeded.
func (a *App) clearCloudAgentModelPin(instanceID string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	cfg, err := a.LoadConfig()
	if err != nil || len(cfg.CloudAgentModelPins) == 0 {
		return
	}
	if _, ok := cfg.CloudAgentModelPins[instanceID]; !ok {
		return
	}
	pins := make(map[string]corelib.CloudAgentModelPin, len(cfg.CloudAgentModelPins))
	for id, pin := range cfg.CloudAgentModelPins {
		if id != instanceID {
			pins[id] = pin
		}
	}
	var value interface{} = pins
	if len(pins) == 0 {
		value = nil // an empty map clears the field in applyCloudAgentModelPinsPatch
	}
	_, _ = a.PatchConfigFields(map[string]interface{}{"cloud_agent_model_pins": value})
}

// cloudAgentModelProvider resolves a switcher provider id to a usable push
// row: materialized OAuth keys included, the same usability rule the cloud
// default selection applies (no hub-service rows, real endpoint, real key).
func (a *App) cloudAgentModelProvider(providerID string) (corelib.MaclawLLMProvider, error) {
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMProvider{}, err
	}
	providers := cfg.MaclawLLMProviders
	if len(providers) == 0 {
		providers = defaultMaclawLLMProviders()
	}
	providers = a.materializeCloudAgentProviderKeys(providers)
	provider, ok := resolveMaclawLLMProviderByID(providers, providerID)
	if !ok {
		return corelib.MaclawLLMProvider{}, errors.New("找不到该服务商，请先在模型服务里配置")
	}
	if provider.IsHubService || isHubServiceProviderName(strings.TrimSpace(provider.Name)) ||
		strings.TrimSpace(provider.URL) == "" || strings.TrimSpace(provider.Key) == "" {
		return corelib.MaclawLLMProvider{}, fmt.Errorf("服务商 %s 不能用于云端实例", strings.TrimSpace(provider.Name))
	}
	return provider, nil
}

// cloudAgentSlotPair is one slot's resolved pin pair plus the push payload
// built from it. A missing pair reports nil.
type cloudAgentSlotPair struct {
	ProviderID   string
	ProviderName string
	Model        string
	set          *CloudLLMSet
}

// cloudAgentSlotSet rebuilds one slot's push payload for a partial re-push:
// the slot's own pin first, then the 云端 Agent default for that kind. A
// pinned provider that has since disappeared falls through to the default,
// the same live resolution the fan-out uses.
func (a *App) cloudAgentSlotSet(pin corelib.CloudAgentModelPin, slot string) *cloudAgentSlotPair {
	pairOf := func(provider corelib.MaclawLLMProvider, model string) *cloudAgentSlotPair {
		set := a.cloudLLMSetFor(provider, model)
		return &cloudAgentSlotPair{ProviderID: maclawLLMProviderIDForRead(provider), ProviderName: strings.TrimSpace(provider.Name), Model: model, set: &set}
	}
	pinned := func(id, model string) *cloudAgentSlotPair {
		id, model = strings.TrimSpace(id), strings.TrimSpace(model)
		if id == "" || model == "" {
			return nil
		}
		provider, err := a.cloudAgentModelProvider(id)
		if err != nil {
			return nil
		}
		return pairOf(provider, model)
	}
	if slot == cloudAgentModelSlotImplement {
		if pair := pinned(pin.CodingProviderID, pin.CodingModel); pair != nil {
			return pair
		}
		if provider, model, ok := cloudAgentDefaultLLMSelectionForKind(a, cloudAgentLLMKindCodingImplement); ok {
			return pairOf(provider, model)
		}
		return nil
	}
	if pair := pinned(pin.ProviderID, pin.Model); pair != nil {
		return pair
	}
	if provider, model, ok := cloudAgentDefaultLLMSelectionForKind(a, cloudAgentLLMKindCodingReview); ok {
		return pairOf(provider, model)
	}
	return nil
}

func cloudAgentChoiceFromPin(pin corelib.CloudAgentModelPin, kind string) CloudAgentModelChoice {
	choice := CloudAgentModelChoice{
		Kind:               cloudAgentKindLabel(kind),
		Official:           pin.Official,
		Pinned:             true,
		ProviderID:         pin.ProviderID,
		ProviderName:       pin.ProviderName,
		Model:              pin.Model,
		CodingProviderID:   pin.CodingProviderID,
		CodingProviderName: pin.CodingProviderName,
		CodingModel:        pin.CodingModel,
	}
	if isCloudAgentCodingKind(kind) && choice.CodingProviderID == "" && choice.ProviderID != "" {
		// Single-set coding instance (the implement slot was dropped): the
		// outer model serves every phase, so both chips name it.
		choice.CodingProviderID, choice.CodingProviderName, choice.CodingModel =
			choice.ProviderID, choice.ProviderName, choice.Model
	}
	return choice
}

// cloudAgentChoiceFromRow merges a pin (when present) over the hub row's
// display state. Without a pin the row is what the instance actually runs;
// Official mirrors the stored llm_mode.
func cloudAgentChoiceFromRow(pin corelib.CloudAgentModelPin, row CloudAgentRow) CloudAgentModelChoice {
	if pin.Official || pin.ProviderID != "" || pin.Model != "" ||
		pin.CodingProviderID != "" || pin.CodingModel != "" {
		choice := cloudAgentChoiceFromPin(pin, row.Kind)
		if !choice.Official && choice.Model == "" {
			choice.Model = strings.TrimSpace(row.LLMModel)
			choice.ProviderName = strings.TrimSpace(row.LLMLabel)
		}
		return choice
	}
	// The Hub does not clear llm_label/llm_model when an instance returns to
	// official, so the stored display strings are only meaningful on a custom
	// row — an official instance must not show the previous model's name.
	official := !strings.EqualFold(strings.TrimSpace(row.LLMMode), "custom")
	choice := CloudAgentModelChoice{
		Kind:     cloudAgentKindLabel(row.Kind),
		Official: official,
		Pinned:   false,
	}
	if !official {
		choice.ProviderName = strings.TrimSpace(row.LLMLabel)
		choice.Model = strings.TrimSpace(row.LLMModel)
		choice.CodingProviderName = choice.ProviderName
		choice.CodingModel = choice.Model
	}
	return choice
}

// cloudAgentKindLabel normalizes an instance kind for the choice payload.
func cloudAgentKindLabel(kind string) string {
	if isCloudAgentCodingKind(kind) {
		return "coding"
	}
	return "session"
}

// applyCloudAgentModelPinsPatch is the explicit PatchConfigFields branch for
// cloud_agent_model_pins. The structured field validates here instead of the
// generic schema branch: entries with no choice at all are dropped, and an
// empty map clears the field.
func applyCloudAgentModelPinsPatch(cfg *corelib.AppConfig, value interface{}) error {
	if cfg == nil {
		return fmt.Errorf("config is nil")
	}
	if value == nil {
		cfg.CloudAgentModelPins = nil
		return nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("config field %q has invalid value: %w", "cloud_agent_model_pins", err)
	}
	var next map[string]corelib.CloudAgentModelPin
	if err := json.Unmarshal(raw, &next); err != nil {
		return fmt.Errorf("config field %q must be an object: %w", "cloud_agent_model_pins", err)
	}
	pins := make(map[string]corelib.CloudAgentModelPin, len(next))
	for id, pin := range next {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		pin.ProviderID = strings.TrimSpace(pin.ProviderID)
		pin.ProviderName = strings.TrimSpace(pin.ProviderName)
		pin.Model = strings.TrimSpace(pin.Model)
		pin.CodingProviderID = strings.TrimSpace(pin.CodingProviderID)
		pin.CodingProviderName = strings.TrimSpace(pin.CodingProviderName)
		pin.CodingModel = strings.TrimSpace(pin.CodingModel)
		if !pin.Official && pin.ProviderID == "" && pin.Model == "" &&
			pin.CodingProviderID == "" && pin.CodingModel == "" {
			continue
		}
		pins[id] = pin
	}
	if len(pins) == 0 {
		cfg.CloudAgentModelPins = nil
		return nil
	}
	cfg.CloudAgentModelPins = pins
	return nil
}
