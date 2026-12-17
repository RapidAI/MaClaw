package guiapp

import (
	"errors"
	"strings"
)

func mcpIsCodingTaskMode(mode string) bool {
	mode = strings.TrimSpace(mode)
	return mode == taskCodingDevTag || mode == taskRemoteCodingDevTag
}

func mcpCreateArgsHasRoleFields(args mcpCreateArgs) bool {
	return strings.TrimSpace(args.ReviewProvider) != "" ||
		strings.TrimSpace(args.ReviewModel) != "" ||
		strings.TrimSpace(args.CodingProvider) != "" ||
		strings.TrimSpace(args.CodingModel) != ""
}

func mcpCreateArgsHasModelField(args mcpCreateArgs) bool {
	return strings.TrimSpace(args.Provider) != "" ||
		strings.TrimSpace(args.Model) != "" ||
		mcpCreateArgsHasRoleFields(args)
}

func mcpCallOptsHasRoleFields(opts mcpCallOpts) bool {
	return strings.TrimSpace(opts.ReviewProvider) != "" ||
		strings.TrimSpace(opts.ReviewModel) != "" ||
		strings.TrimSpace(opts.CodingProvider) != "" ||
		strings.TrimSpace(opts.CodingModel) != ""
}

// mcpResolveCodingCreate resolves a programming task's two pairs.
// review_* wins when it is present. Otherwise the legacy provider/model pair
// is the coding pair — the base the task runs on — and review follows it.
// An empty coding pair stays empty and uses the 模型分配's coding model.
func (a *App) mcpResolveCodingCreate(args mcpCreateArgs) (reviewName, reviewModel, codingName, codingModel string, err error) {
	reviewProvider := strings.TrimSpace(args.ReviewProvider)
	reviewRequested := strings.TrimSpace(args.ReviewModel)
	codingProvider := strings.TrimSpace(args.CodingProvider)
	codingRequested := strings.TrimSpace(args.CodingModel)
	if reviewProvider == "" && reviewRequested == "" &&
		codingProvider == "" && codingRequested == "" {
		// Legacy pair with no role fields: the coding base.
		codingProvider = strings.TrimSpace(args.Provider)
		codingRequested = strings.TrimSpace(args.Model)
	}
	reviewName, reviewModel, err = a.mcpResolveSelection(reviewProvider, reviewRequested)
	if err != nil {
		return "", "", "", "", err
	}
	if codingProvider == "" && codingRequested == "" {
		return reviewName, reviewModel, "", "", nil
	}
	codingName, codingModel, err = a.mcpResolveSelection(codingProvider, codingRequested)
	if err != nil {
		return "", "", "", "", err
	}
	return reviewName, reviewModel, codingName, codingModel, nil
}

// mcpStampResolvedModels records the pairs create just resolved.
// Requested is set here so a later prompt does not have to invent it from
// Provider, and an omitted role stays empty.
func mcpStampResolvedModels(view mcpTaskView, reviewName, reviewModel, codingName, codingModel string) mcpTaskView {
	if reviewName != "" && reviewModel != "" {
		view.Provider = reviewName
		view.Model = reviewModel
		view.ProviderRequested = reviewName
		view.ModelRequested = reviewModel
		view.ProviderEffective = reviewName
		view.ModelEffective = reviewModel
	}
	if codingName != "" && codingModel != "" {
		view.CodingProvider = codingName
		view.CodingModel = codingModel
	}
	return view
}

func mcpSendReviewPair(opts mcpCallOpts) (string, string) {
	provider := strings.TrimSpace(opts.ReviewProvider)
	model := strings.TrimSpace(opts.ReviewModel)
	if provider == "" && model == "" {
		provider = strings.TrimSpace(opts.Provider)
		model = strings.TrimSpace(opts.Model)
	}
	return provider, model
}

func mcpClearCommandModel(view mcpTaskView) mcpTaskView {
	view.Provider = ""
	view.Model = ""
	view.ProviderRequested = ""
	view.ModelRequested = ""
	view.ProviderEffective = ""
	view.ModelEffective = ""
	view.CodingProvider = ""
	view.CodingModel = ""
	return view
}

// mcpApplyCommandModel stamps only the roles this command named.
// A chat command accepts the general pair. A programming command accepts a
// review pair and a coding pair, and a role it omits stays empty so the
// round follows the pin instead of the previous round.
func (a *App) mcpApplyCommandModel(view mcpTaskView, opts mcpCallOpts) (mcpTaskView, error) {
	if mcpIsCodingTaskMode(view.Mode) {
		return a.mcpApplyCodingCommandModel(view, opts)
	}
	if mcpCallOptsHasRoleFields(opts) {
		return view, errors.New("会话任务只设置一个通用模型，不要传审查或编码模型")
	}
	name, model, err := a.mcpResolveCommandSelection(opts.Provider, opts.Model)
	if err != nil {
		return view, err
	}
	view = mcpClearCommandModel(view)
	if name == "" || model == "" {
		return view, nil
	}
	return mcpStampCommandModel(view, name, model), nil
}

func (a *App) mcpApplyCodingCommandModel(view mcpTaskView, opts mcpCallOpts) (mcpTaskView, error) {
	reviewProvider, reviewModel := mcpSendReviewPair(opts)
	reviewName, reviewChosen, err := a.mcpResolveCommandSelection(reviewProvider, reviewModel)
	if err != nil {
		return view, err
	}
	codingName, codingChosen, err := a.mcpResolveCommandSelection(opts.CodingProvider, opts.CodingModel)
	if err != nil {
		return view, err
	}
	view = mcpClearCommandModel(view)
	if reviewName != "" && reviewChosen != "" {
		view = mcpStampCommandModel(view, reviewName, reviewChosen)
	}
	if codingName != "" && codingChosen != "" {
		view.CodingProvider = codingName
		view.CodingModel = codingChosen
	}
	return view, nil
}

// mcpRememberResolvedModels stores the create-time pairs. A coding pair that
// is already the effective coding model stays a follow. send_command does
// not call this: a later command changes only that round.
func (a *App) mcpRememberResolvedModels(projectPath, reviewName, reviewModel, codingName, codingModel string) {
	if reviewName != "" && reviewModel != "" {
		a.mcpRememberPin(projectPath, reviewName, reviewModel)
		a.mcpSyncTaskLLMPin(projectPath, reviewName, reviewModel)
	}
	if codingName == "" || codingModel == "" {
		return
	}
	providerID := a.mcpProviderIDForName(codingName)
	if providerID != "" && a.taskCodingMatchesEffective(projectPath, providerID, codingModel) {
		a.mcpClearCodingPin(projectPath)
	} else {
		a.mcpRememberCodingPin(projectPath, codingName, codingModel)
	}
	a.mcpSyncTaskCodingLLMPin(projectPath, codingName, codingModel)
}

func (a *App) mcpRememberCodingPin(projectPath, providerName, model string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	if a == nil || projectPath == "" || providerName == "" || model == "" {
		return
	}
	userID := desktopAIAssistantUserIDForProjectPath(projectPath)
	if userID == "" || userID == desktopUserID {
		return
	}
	a.mcpPinsMu.Lock()
	defer a.mcpPinsMu.Unlock()
	if a.mcpPins == nil {
		a.mcpPins = map[string]mcpModelPin{}
	}
	prev := a.mcpPins[userID]
	prev.CodingProviderName = providerName
	prev.CodingModel = model
	prev.CodingSet = true
	a.mcpPins[userID] = prev
}

func (a *App) mcpClearCodingPin(projectPath string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	if a == nil || projectPath == "" {
		return
	}
	userID := desktopAIAssistantUserIDForProjectPath(projectPath)
	if userID == "" || userID == desktopUserID {
		return
	}
	a.mcpPinsMu.Lock()
	defer a.mcpPinsMu.Unlock()
	pin, ok := a.mcpPins[userID]
	if !ok {
		return
	}
	pin.CodingProviderName = ""
	pin.CodingModel = ""
	pin.CodingSet = false
	if strings.TrimSpace(pin.ProviderName) == "" || strings.TrimSpace(pin.Model) == "" {
		delete(a.mcpPins, userID)
		return
	}
	a.mcpPins[userID] = pin
}

// mcpSyncTaskCodingLLMPin persists the coding pair the way the review sync
// persists provider and model. An empty store stays untouched. The chip
// hears task-llm-changed after a pin that actually changed.
func (a *App) mcpSyncTaskCodingLLMPin(projectPath, providerName, model string) {
	projectPath = normalizeProjectSessionPath(projectPath)
	providerName = strings.TrimSpace(providerName)
	model = strings.TrimSpace(model)
	if a == nil || projectPath == "" || providerName == "" || model == "" {
		return
	}
	if a.memoryStore == nil || a.memoryStore.ProjectIndex() == nil {
		return
	}
	providerID := a.mcpProviderIDForName(providerName)
	if providerID == "" {
		return
	}
	if err := a.SetTaskCodingLLMChoice(projectPath, providerID, model); err != nil {
		return
	}
	a.emitEvent("task-llm-changed", map[string]string{"projectPath": projectPath})
}

// mcpAnnotateCodingModels reports the two effective models on a programming
// task. The fill stays on the published view. A chat task keeps one general
// pair, and coding_follows is false there so the flag still survives JSON.
func (a *App) mcpAnnotateCodingModels(view mcpTaskView) mcpTaskView {
	if a == nil || !mcpIsCodingTaskMode(view.Mode) {
		view.CodingProvider = ""
		view.CodingModel = ""
		view.CodingFollows = false
		return view
	}
	roundReview := codingModelSlot(view.Provider, view.Model, true)
	roundCoding := codingModelSlot(view.CodingProvider, view.CodingModel, true)
	var layers []CodingModelLayer
	if roundReview.Set || roundCoding.Set {
		layers = append(layers, CodingModelLayer{
			Name:   codingModelLayerRound,
			Review: roundReview,
			Coding: roundCoding,
		})
	}
	taskCodingPinned := false
	if layer, ok := a.codingTaskLayer(view.ProjectPath, true, true); ok {
		taskCodingPinned = layer.Coding.Set
		layers = append(layers, layer)
	}
	if a.memoryStore != nil {
		if layer, ok := a.codingAssignmentLayer(); ok {
			layers = append(layers, layer)
		}
	}
	reviewChoice := ResolveCodingModel(codingModelRoleReview, layers...)
	codingChoice := ResolveCodingModel(codingModelRoleCoding, layers...)
	if !roundReview.Set && strings.TrimSpace(view.Provider) == "" && strings.TrimSpace(view.Model) == "" {
		if name, model, ok := a.mcpDisplayPair(reviewChoice); ok {
			view.Provider = name
			view.Model = model
			if strings.TrimSpace(view.ProviderEffective) == "" {
				view.ProviderEffective = name
			}
			if strings.TrimSpace(view.ModelEffective) == "" {
				view.ModelEffective = model
			}
		}
	}
	// CodingFollows reports the empty-pin state: no round coding pin and no
	// task coding pin, so the call uses the 模型分配's coding model.
	view.CodingFollows = !roundCoding.Set && !taskCodingPinned
	if name, model, ok := a.mcpDisplayPair(codingChoice); ok {
		view.CodingProvider = name
		view.CodingModel = model
	}
	return view
}

func (a *App) mcpDisplayPair(choice CodingModelChoice) (string, string, bool) {
	if strings.TrimSpace(choice.Provider) == "" || strings.TrimSpace(choice.Model) == "" {
		return "", "", false
	}
	if choice.ByName {
		return strings.TrimSpace(choice.Provider), strings.TrimSpace(choice.Model), true
	}
	described, ok := a.describeTaskLLMChoice(choice.Provider, choice.Model, choice.Follows)
	if !ok || strings.TrimSpace(described.ProviderName) == "" {
		return strings.TrimSpace(choice.Provider), strings.TrimSpace(choice.Model), true
	}
	return described.ProviderName, described.Model, true
}
