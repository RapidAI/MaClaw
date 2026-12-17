package guiapp

import (
	"fmt"
	"log"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/memory"
)

// TaskLLMChoice is what one task is using. FollowsAssignment is true when the
// pair is the live 模型分配 selection for a chat task, or — for a coding task —
// when the review role is following the coding model (no review pin). An
// explicit pin sets it false. A pin whose provider is gone is reported as
// following, and the loop falls back.
type TaskLLMChoice struct {
	ProviderID        string `json:"providerId"`
	ProviderName      string `json:"providerName"`
	Model             string `json:"model"`
	FollowsAssignment bool   `json:"followsAssignment"`
	// Coding fields are the programming agent's coding model — the base of a
	// coding task. CodingFollows is true when that slot is empty and the call
	// uses the 模型分配's coding model. Chat tasks leave these empty.
	// codingFollows has no omitempty: false has to survive JSON.
	CodingProviderID   string `json:"codingProviderId"`
	CodingProviderName string `json:"codingProviderName"`
	CodingModel        string `json:"codingModel"`
	CodingFollows      bool   `json:"codingFollows"`
}

// GetTaskLLMChoice returns the model this task will call. An empty path is the
// assistant assignment. A stored pin is used only while that provider still exists.
func (a *App) GetTaskLLMChoice(projectPath string) (TaskLLMChoice, error) {
	if a == nil {
		return TaskLLMChoice{FollowsAssignment: true}, fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	// The coding task's review role resolves through the layer chain so an
	// unpinned review follows the coding slot — the coding model is the base.
	if a.taskAssignmentProfile(projectPath, "") == maclawLLMProfileCoding {
		return a.withCodingTaskChoice(projectPath, a.codingTaskReviewChoice(projectPath)), nil
	}
	choice := a.followingTaskLLMChoice(projectPath)
	if id, model, pinned := a.readTaskLLMPin(projectPath); pinned {
		if described, ok := a.describeTaskLLMChoice(id, model, false); ok {
			choice = described
		}
	}
	return choice, nil
}

// codingTaskReviewChoice resolves a coding task's review pair: the review pin
// wins, else review follows the coding slot (the base). FollowsAssignment is
// true when review is following — or coincidentally equal to — the coding
// pair, so the 与编码相同 row reads as checked whenever the two slots agree.
func (a *App) codingTaskReviewChoice(projectPath string) TaskLLMChoice {
	layers := a.codingPersistedLayers(projectPath, false)
	resolved := ResolveCodingModel(codingModelRoleReview, layers...)
	coding := ResolveCodingModel(codingModelRoleCoding, layers...)
	same := !codingModelChoicesDistinct(resolved, coding)
	choice, ok := a.describeTaskLLMChoice(resolved.Provider, resolved.Model, resolved.Follows || same)
	if !ok {
		return TaskLLMChoice{FollowsAssignment: resolved.Follows || same}
	}
	return choice
}

// SetTaskCodingLLMChoice pins the coding model, or clears it when either
// side is empty. A pair that is already what coding would call with the
// coding pin cleared is stored as follow.
func (a *App) SetTaskCodingLLMChoice(projectPath, providerID, model string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("任务路径为空")
	}
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if err := a.validateTaskLLMPair(providerID, model); err != nil {
		return err
	}
	if providerID != "" && a.taskCodingMatchesEffective(projectPath, providerID, model) {
		providerID, model = "", ""
	}
	pi, err := a.taskPrefsIndex()
	if err != nil {
		return err
	}
	pi.SetTaskCodingLLM(projectPath, providerID, model)
	return nil
}

func (a *App) withCodingTaskChoice(projectPath string, choice TaskLLMChoice) TaskLLMChoice {
	if a == nil || a.taskAssignmentProfile(projectPath, "") != maclawLLMProfileCoding {
		return choice
	}
	// The coding slot is the base: an empty pin uses the 模型分配's coding
	// model. CodingFollows reports that empty-pin state (the wire field name
	// is legacy), not the resolved pair.
	resolved := ResolveCodingModel(codingModelRoleCoding, a.codingPersistedLayers(projectPath, false)...)
	_, _, codingPinned := a.readTaskCodingLLMPin(projectPath)
	choice.CodingFollows = !codingPinned
	if strings.TrimSpace(resolved.Provider) == "" || strings.TrimSpace(resolved.Model) == "" {
		return choice
	}
	described, ok := a.describeTaskLLMChoice(resolved.Provider, resolved.Model, false)
	if !ok {
		choice.CodingProviderID = strings.TrimSpace(resolved.Provider)
		choice.CodingModel = strings.TrimSpace(resolved.Model)
		return choice
	}
	choice.CodingProviderID = described.ProviderID
	choice.CodingProviderName = described.ProviderName
	choice.CodingModel = described.Model
	return choice
}

// taskCodingMatchesEffective reports whether the pair is the coding model
// this task would use if its coding pin were cleared.
func (a *App) taskCodingMatchesEffective(projectPath, providerID, model string) bool {
	layers := a.codingPersistedLayers(projectPath, false)
	for i := range layers {
		if layers[i].Name != codingModelLayerTask {
			continue
		}
		layers[i].Coding = CodingModelSlot{}
		if !layers[i].Review.Set {
			layers = append(layers[:i], layers[i+1:]...)
		}
		break
	}
	choice := ResolveCodingModel(codingModelRoleCoding, layers...)
	if strings.TrimSpace(choice.Provider) == "" || strings.TrimSpace(choice.Model) == "" {
		return false
	}
	if strings.TrimSpace(providerID) != strings.TrimSpace(choice.Provider) {
		return false
	}
	return sameDesktopRoleModel(model, choice.Model)
}

// SetTaskLLMChoice pins this task's review model, or clears the pin when
// either side is empty. The pair must name a saved provider. The model id is
// not checked against a catalog. For a coding task a pair that equals the
// model review already follows (the coding slot) stores as "follow"; for a
// chat task a pair that is the live assignment stores as "follow".
func (a *App) SetTaskLLMChoice(projectPath, providerID, model string) error {
	return a.writeTaskLLMChoice(projectPath, providerID, model, "")
}

func (a *App) validateTaskLLMPair(providerID, model string) error {
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if providerID == "" && model == "" {
		return nil
	}
	if providerID == "" || model == "" {
		return fmt.Errorf("服务商和模型需要一起指定")
	}
	if _, ok := a.lookupTaskLLMProvider(providerID); !ok {
		return fmt.Errorf("找不到这个服务商")
	}
	return nil
}

// persistCreatedTaskLLM stores a pin after the task record exists. A store
// failure is a warning: the task itself was created. An empty pair stores nothing.
func (a *App) persistCreatedTaskLLM(projectPath string, opts TaskCreateOptions) string {
	warning := ""
	providerID := strings.TrimSpace(opts.LLMProviderID)
	model := strings.TrimSpace(opts.LLMModel)
	if providerID != "" || model != "" {
		if err := a.writeTaskLLMChoice(projectPath, providerID, model, opts.Mode); err != nil {
			log.Printf("[task-llm] store pin failed path=%q: %v", projectPath, err)
			warning = "任务已创建，但没能记住这个任务单独的模型。"
		}
	}
	codingID := strings.TrimSpace(opts.LLMCodingProviderID)
	codingModel := strings.TrimSpace(opts.LLMCodingModel)
	if codingID != "" || codingModel != "" {
		if err := a.SetTaskCodingLLMChoice(projectPath, codingID, codingModel); err != nil {
			log.Printf("[task-llm] store coding pin failed path=%q: %v", projectPath, err)
			if warning == "" {
				warning = "任务已创建，但没能记住这个任务单独的编码模型。"
			}
		}
	}
	return warning
}

func (a *App) writeTaskLLMChoice(projectPath, providerID, model, modeHint string) error {
	if a == nil {
		return fmt.Errorf("app unavailable")
	}
	projectPath = normalizeProjectSessionPath(projectPath)
	if projectPath == "" {
		return fmt.Errorf("任务路径为空")
	}
	providerID = strings.TrimSpace(providerID)
	model = strings.TrimSpace(model)
	if err := a.validateTaskLLMPair(providerID, model); err != nil {
		return err
	}
	if providerID != "" {
		// A coding task's review slot follows the coding model when unpinned,
		// so a pair that equals that follow target stores as empty — the
		// operator picked the effective review, not an upgrade. A chat task
		// keeps the assignment normalization.
		if a.taskAssignmentProfile(projectPath, modeHint) == maclawLLMProfileCoding {
			if a.taskReviewMatchesEffective(projectPath, providerID, model) {
				providerID, model = "", ""
			}
		} else if a.taskLLMMatchesAssignment(projectPath, modeHint, providerID, model) {
			providerID, model = "", ""
		}
	}
	pi, err := a.taskPrefsIndex()
	if err != nil {
		return err
	}
	pi.SetTaskLLM(projectPath, providerID, model)
	return nil
}

// taskReviewMatchesEffective reports whether the pair is the review model
// this coding task would use if its review pin were cleared — i.e. the coding
// model review follows by default.
func (a *App) taskReviewMatchesEffective(projectPath, providerID, model string) bool {
	layers := a.codingPersistedLayers(projectPath, false)
	for i := range layers {
		if layers[i].Name != codingModelLayerTask {
			continue
		}
		layers[i].Review = CodingModelSlot{}
		if !layers[i].Coding.Set {
			layers = append(layers[:i], layers[i+1:]...)
		}
		break
	}
	choice := ResolveCodingModel(codingModelRoleReview, layers...)
	if strings.TrimSpace(choice.Provider) == "" || strings.TrimSpace(choice.Model) == "" {
		return false
	}
	if strings.TrimSpace(providerID) != strings.TrimSpace(choice.Provider) {
		return false
	}
	return sameDesktopRoleModel(model, choice.Model)
}

func (a *App) readTaskLLMPin(projectPath string) (providerID, model string, pinned bool) {
	pi, err := a.taskPrefsIndex()
	if err != nil {
		return "", "", false
	}
	providerID, model = pi.TaskLLM(projectPath)
	return providerID, model, providerID != "" && model != ""
}

func (a *App) readTaskCodingLLMPin(projectPath string) (providerID, model string, pinned bool) {
	pi, err := a.taskPrefsIndex()
	if err != nil {
		return "", "", false
	}
	providerID, model = pi.TaskCodingLLM(projectPath)
	return providerID, model, providerID != "" && model != ""
}

// readTaskLLMPinIfStoreOpen reads the pin from an already-open store only.
// Status/prefill polls call this on every tab focus; cold-initializing the
// memory store here (ensureMemoryStore → LoadConfig) can re-enter path-bound
// locks during startup and turns a cheap read into a model load.
func (a *App) readTaskLLMPinIfStoreOpen(projectPath string) (providerID, model string, pinned bool) {
	if a == nil || a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return "", "", false
	}
	providerID, model = a.memoryStore.ProjectIndex().TaskLLM(projectPath)
	return providerID, model, providerID != "" && model != ""
}

func (a *App) readTaskCodingLLMPinIfStoreOpen(projectPath string) (providerID, model string, pinned bool) {
	if a == nil || a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return "", "", false
	}
	providerID, model = a.memoryStore.ProjectIndex().TaskCodingLLM(projectPath)
	return providerID, model, providerID != "" && model != ""
}

func (a *App) taskPrefsIndex() (*memory.ProjectIndex, error) {
	if a == nil {
		return nil, fmt.Errorf("app unavailable")
	}
	a.ensureMemoryStore()
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return nil, fmt.Errorf("任务偏好不可用")
	}
	return a.memoryStore.ProjectIndex(), nil
}

// taskAssignmentProfile is the 模型分配 row a task follows when it has no pin.
// Coding and remote coding follow the coding row (already effective when it
// inherits the assistant). Everything else follows the assistant row.
func (a *App) taskAssignmentProfile(projectPath, modeHint string) string {
	switch strings.ToLower(strings.TrimSpace(modeHint)) {
	case "coding_dev", "remote_coding_dev":
		return maclawLLMProfileCoding
	case "chat", "cloud":
		return maclawLLMProfileAssistant
	}
	mode := ""
	if a != nil {
		mode = a.projectRecordCodingMode(projectPath)
	}
	if mode == taskCodingDevTag || mode == taskRemoteCodingDevTag {
		return maclawLLMProfileCoding
	}
	return maclawLLMProfileAssistant
}

func (a *App) taskLLMMatchesAssignment(projectPath, modeHint, providerID, model string) bool {
	assignedID, assignedModel, ok := a.taskAssignmentPair(projectPath, modeHint)
	if !ok {
		return false
	}
	if strings.TrimSpace(providerID) != assignedID {
		return false
	}
	return sameDesktopRoleModel(model, assignedModel)
}

// taskAssignmentPair is the pair a pin-free CHAT task uses (the assistant
// row). A coding task's review pair no longer routes through here: it
// resolves through the layer chain where review follows the coding slot.
func (a *App) taskAssignmentPair(projectPath, modeHint string) (providerID, model string, ok bool) {
	if a.taskAssignmentProfile(projectPath, modeHint) == maclawLLMProfileCoding {
		layer, layerOK := a.codingAssignmentLayer()
		if !layerOK || !layer.Review.Set {
			return "", "", false
		}
		return layer.Review.Provider, layer.Review.Model, true
	}
	return a.assignmentPair(maclawLLMProfileAssistant)
}

func (a *App) assignmentPair(profile string) (providerID, model string, ok bool) {
	if a == nil {
		return "", "", false
	}
	cfg, err := a.ResolveMaclawLLMProfile(profile)
	if err != nil {
		return "", "", false
	}
	providerID = strings.TrimSpace(cfg.ProviderID)
	model = strings.TrimSpace(cfg.Model)
	return providerID, model, providerID != "" && model != ""
}

func (a *App) followingTaskLLMChoice(projectPath string) TaskLLMChoice {
	id, model, ok := a.taskAssignmentPair(projectPath, "")
	if !ok {
		return TaskLLMChoice{FollowsAssignment: true}
	}
	choice, described := a.describeTaskLLMChoice(id, model, true)
	if !described {
		return TaskLLMChoice{ProviderID: id, Model: model, FollowsAssignment: true}
	}
	return choice
}

func (a *App) describeTaskLLMChoice(providerID, model string, follows bool) (TaskLLMChoice, bool) {
	provider, ok := a.lookupTaskLLMProvider(providerID)
	if !ok {
		return TaskLLMChoice{}, false
	}
	name := strings.TrimSpace(provider.Name)
	if name == "" {
		name = providerID
	}
	return TaskLLMChoice{
		ProviderID:        strings.TrimSpace(providerID),
		ProviderName:      name,
		Model:             strings.TrimSpace(model),
		FollowsAssignment: follows,
	}, strings.TrimSpace(model) != ""
}

func (a *App) lookupTaskLLMProvider(providerID string) (corelib.MaclawLLMProvider, bool) {
	if a == nil || strings.TrimSpace(providerID) == "" {
		return corelib.MaclawLLMProvider{}, false
	}
	cfg, err := a.LoadConfig()
	if err != nil {
		return corelib.MaclawLLMProvider{}, false
	}
	state := a.maclawLLMProvidersFromConfig(&cfg)
	return resolveMaclawLLMProviderByID(state.Providers, providerID)
}

// taskFollowCodingLLMConfig resolves the model a coding task's main turn uses
// when it has no review pin: the review role follows the coding slot (the
// base), so the task runs on its coding model until the operator upgrades
// review. role only decides the call surface — the pair is the review role's.
func (a *App) taskFollowCodingLLMConfig(projectPath, role string) (corelib.MaclawLLMConfig, bool) {
	if a == nil || a.taskAssignmentProfile(projectPath, "") != maclawLLMProfileCoding {
		return corelib.MaclawLLMConfig{}, false
	}
	resolved := ResolveCodingModel(codingModelRoleReview, a.codingPersistedLayers(projectPath, false)...)
	if !resolved.Follows {
		// An explicit review pin — taskBoundLLMConfig handled it.
		return corelib.MaclawLLMConfig{}, false
	}
	if strings.TrimSpace(resolved.Provider) == "" || strings.TrimSpace(resolved.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	provider, ok := a.lookupTaskLLMProvider(resolved.Provider)
	if !ok {
		return corelib.MaclawLLMConfig{}, false
	}
	cfg := a.materializeMaclawLLMSelection(role, provider, resolved.Model)
	if strings.TrimSpace(cfg.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return cfg, true
}

// taskBoundLLMConfig is the pinned model for this task, with Profile set to
// the loop role so usage stays on that role. A missing provider or an empty
// path returns false and the loop keeps resolving the role.
//
// The pin covers every role that belongs to the task, the desktop helper
// included: desktop computer use runs text-primary (OmniParser + OCR), so a
// pin without a vision probe is still usable. Refusing it only made the helper
// call a provider the composer did not show.
func (a *App) taskBoundLLMConfig(projectPath, role string) (corelib.MaclawLLMConfig, bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	providerID, model, pinned := a.readTaskLLMPin(projectPath)
	return a.taskBoundLLMConfigFromPin(role, providerID, model, pinned)
}

// taskBoundLLMConfigNoInit is taskBoundLLMConfig for read-only status/prefill
// paths: it never cold-initializes the memory store. When the store is closed
// (e.g. during startup or in bare-App tests) the pin is unavailable and the
// caller falls back to the assignment.
func (a *App) taskBoundLLMConfigNoInit(projectPath, role string) (corelib.MaclawLLMConfig, bool) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	providerID, model, pinned := a.readTaskLLMPinIfStoreOpen(projectPath)
	return a.taskBoundLLMConfigFromPin(role, providerID, model, pinned)
}

func (a *App) taskBoundLLMConfigFromPin(role, providerID, model string, pinned bool) (corelib.MaclawLLMConfig, bool) {
	if !pinned {
		return corelib.MaclawLLMConfig{}, false
	}
	provider, ok := a.lookupTaskLLMProvider(providerID)
	if !ok {
		log.Printf("[LLM] task pin provider %q unavailable, following assignment", providerID)
		return corelib.MaclawLLMConfig{}, false
	}
	cfg := a.materializeMaclawLLMSelection(role, provider, model)
	if strings.TrimSpace(cfg.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	return cfg, true
}

// mcpProviderIDForName resolves the provider a caller named by id OR display
// name to the stable ID the task pin stores. The MCP catalog resolves the
// same way, so any pair create_task/send_command accepted round-trips here.
func (a *App) mcpProviderIDForName(provider string) string {
	provider = strings.TrimSpace(provider)
	if a == nil || provider == "" {
		return ""
	}
	state := a.GetMaclawLLMProviders()
	for _, candidate := range state.Providers {
		if strings.EqualFold(strings.TrimSpace(candidate.Name), provider) {
			return maclawLLMProviderIDForRead(candidate)
		}
		if strings.EqualFold(maclawLLMProviderIDForRead(candidate), provider) {
			return maclawLLMProviderIDForRead(candidate)
		}
	}
	return ""
}

// mcpSyncTaskLLMPin persists the pair MCP just resolved as this task's pin,
// so GetTaskLLMChoice (the composer chip) names the model the session really
// runs — the in-memory MCP pin and the live round are invisible to it. A pair
// equal to the live assignment is stored as "follow". A store failure is a
// log only: the turn itself still carries the model. An empty half or an
// unresolvable provider leaves the stored pin untouched.
//
// The write goes through an already-open store only. The MCP command path
// must not cold-initialize the memory store (the readTaskLLMPinIfStoreOpen
// trap: ensureMemoryStore re-enters path-bound locks during startup, and a
// bare never-started store cannot Stop safely). While the store is closed the
// in-memory MCP pin still governs the run; the chip catches up on the next
// sync once the store is open, which in a booted app is always.
func (a *App) mcpSyncTaskLLMPin(projectPath, providerName, model string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	if a == nil || projectPath == "" || providerName == "" || model == "" {
		return
	}
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		log.Printf("[task-llm] mcp pin sync skipped (store closed) path=%q", projectPath)
		return
	}
	providerID := a.mcpProviderIDForName(providerName)
	if providerID == "" {
		log.Printf("[task-llm] mcp pin sync skipped: provider %q not found", providerName)
		return
	}
	if err := a.writeTaskLLMChoice(projectPath, providerID, model, ""); err != nil {
		log.Printf("[task-llm] mcp pin sync failed path=%q: %v", projectPath, err)
		return
	}
	a.emitEvent("task-llm-changed", map[string]string{"projectPath": projectPath})
}
