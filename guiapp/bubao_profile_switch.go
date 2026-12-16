package guiapp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
)

// P1-5：画像卡内的场景切换（一个推荐面，一个 class 字段）。
//
// 同一张卡（同一个 key、同一天）只换当前摆出来的场景：Key / Day / Picked /
// PickedPaths / Skipped 一律不动；每个场景的候选按 class 缓存在
// briefing.Alternatives 里，切回来不再调模型。切换有界：没有合格项目的
// 场景给空数组，提示「这一类眼下没有合格项目」，不静默落到别的 class。

// BubaoProfileSwitchClass 把画像卡切换到指定场景。
//
// class 必须是场景注册表里的 id。先取 alternatives[class]；没有才用当前
// 画像与候选池生成一条并缓存。生成失败（没有模型/没写出接地建议）时退回
// 该场景的规则兜底；该场景没有合格项目时返回空建议。
func (a *App) BubaoProfileSwitchClass(class string) (BubaoProfileBriefing, error) {
	class = strings.TrimSpace(class)
	if !bubaoProfileScenarioValid(class) {
		return BubaoProfileBriefing{}, fmt.Errorf("未知识别场景：%s", class)
	}
	if a == nil {
		return BubaoProfileBriefing{}, errors.New("画像卡不可用")
	}
	bubaoProfileState.Lock()
	briefing := bubaoProfileState.briefing
	if briefing == nil {
		bubaoProfileState.Unlock()
		return BubaoProfileBriefing{}, errors.New("还没有画像卡")
	}
	if briefing.Fallback {
		bubaoProfileState.Unlock()
		return *briefing, nil
	}
	if cached, ok := briefing.Alternatives[class]; ok {
		next := *briefing
		next.ActiveClass = class
		next.Suggestions = bubaoProfileCloneSuggestions(cached)
		next.Alternatives = bubaoProfileCloneAlternatives(briefing.Alternatives)
		bubaoProfileState.briefing = &next
		bubaoProfileState.Unlock()
		a.bubaoProfileApplySpentState(&next)
		a.saveBubaoProfileBriefingState(next)
		return next, nil
	}
	snapshot := *briefing
	snapshot.Alternatives = bubaoProfileCloneAlternatives(briefing.Alternatives)
	snapshot.Suggestions = bubaoProfileCloneSuggestions(briefing.Suggestions)
	bubaoProfileState.Unlock()

	suggestions, _ := a.bubaoProfileGenerateForClass(&snapshot, class)
	suggestions = bubaoProfileDedupeAgainstSpent(suggestions, &snapshot)

	bubaoProfileState.Lock()
	current := bubaoProfileState.briefing
	if current == nil || current.Key != snapshot.Key {
		// 生成期间卡片被换掉了（项目变了 / 新的一天）：这次结果不写回去。
		bubaoProfileState.Unlock()
		return BubaoProfileBriefing{}, errors.New("画像卡已经更新，请再试一次")
	}
	next := *current
	next.ActiveClass = class
	next.Suggestions = bubaoProfileCloneSuggestions(suggestions)
	next.Alternatives = bubaoProfileCloneAlternatives(current.Alternatives)
	next.Alternatives[class] = bubaoProfileCloneSuggestions(suggestions)
	bubaoProfileState.briefing = &next
	bubaoProfileState.Unlock()

	a.bubaoProfileApplySpentState(&next)
	a.saveBubaoProfileBriefingState(next)
	return next, nil
}

// bubaoProfileGenerateForClass 为指定场景生成一条建议（模型优先，规则兜底）。
// 该场景在画像里没有合格项目时返回空切片，不改落到别的场景。
func (a *App) bubaoProfileGenerateForClass(briefing *BubaoProfileBriefing, class string) ([]BubaoProfileSuggestion, string) {
	if briefing == nil {
		return nil, ""
	}
	profile := briefing.Profile
	project, ok := bubaoProfileProjectForClass(profile, class)
	if !ok {
		return nil, ""
	}
	tone := a.bubaoProfileHumanTone()
	guards := a.bubaoProfileHumanGuards()
	lang := a.GetCurrentLanguage()
	rules := []BubaoProfileSuggestion{bubaoProfileRuleSuggestion(class, project, profile, tone, lang)}
	rules = bubaoProfileDropTabooSuggestions(rules, profile, guards.Taboos)
	rules = bubaoProfileApplyBriefWhy(rules, guards.BriefWhy, lang)
	if len(rules) == 0 {
		return nil, ""
	}
	cfg, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return rules, "rules"
	}
	facts := a.bubaoProfileHumanFacts()
	pool := bubaoProfileCandidatesForClass(profile, facts, class, rules[0], lang)
	if len(pool) == 0 {
		return rules, "rules"
	}
	order := make([]string, 0, len(pool))
	for _, candidate := range pool {
		order = append(order, candidate.Key)
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoProfileTimeout)
	defer cancel()
	_, suggestions, err := a.bubaoProfileAskWithClassPool(ctx, cfg, profile, class, pool, order, guards)
	if err != nil {
		log.Printf("[bubao] profile switch class %s: %v", class, err)
		return rules, "rules"
	}
	if len(suggestions) == 0 {
		return rules, "rules"
	}
	return suggestions, "model"
}

// bubaoProfileCandidatesForClass 只留下指定场景的候选；召回池里没有时用规则
// 兜底那条造一个候选，保证模型有可照抄的 class 与项目目录。
//
// lang 是操作者的界面语言（空 = 中文），透传给召回。
func bubaoProfileCandidatesForClass(profile BubaoUserProfile, facts bubaoProfileHumanFacts, class string, fallback BubaoProfileSuggestion, lang string) []bubaoProfileCandidate {
	var pool []bubaoProfileCandidate
	for _, candidate := range bubaoProfileRecallCandidates(profile, facts, lang) {
		if candidate.Class == class {
			pool = append(pool, candidate)
		}
	}
	if len(pool) == 0 {
		project, ok := bubaoProfileProjectFor(fallback, profile)
		if !ok {
			project, ok = bubaoProfileProjectForClass(profile, class)
		}
		if !ok {
			return nil
		}
		pool = []bubaoProfileCandidate{{
			Key:         bubaoProfileCandidateKey(class, project),
			Class:       class,
			Source:      "machine",
			ProjectPath: project.Path,
			ProjectName: project.Name,
			Title:       fallback.Title,
			Why:         fallback.Why,
			Prompt:      fallback.Prompt,
			Score:       bubaoProfileScoreMachine,
		}}
	}
	if len(pool) > 5 {
		pool = pool[:5]
	}
	return pool
}

// bubaoProfileDedupeAgainstSpent 把已经接下的建议从新场景里去掉：
// 标题/提示词一样的那条不因为换了模板名再出现；已接下的目录也不再推。
func bubaoProfileDedupeAgainstSpent(suggestions []BubaoProfileSuggestion, briefing *BubaoProfileBriefing) []BubaoProfileSuggestion {
	if len(suggestions) == 0 || briefing == nil {
		return suggestions
	}
	pickedTitle := strings.TrimSpace(briefing.Picked)
	pickedPrompt := ""
	if pickedTitle != "" {
		for _, items := range briefing.Alternatives {
			for _, item := range items {
				if strings.TrimSpace(item.Title) == pickedTitle {
					pickedPrompt = strings.TrimSpace(item.Prompt)
				}
			}
		}
		for _, item := range briefing.Suggestions {
			if strings.TrimSpace(item.Title) == pickedTitle {
				pickedPrompt = strings.TrimSpace(item.Prompt)
			}
		}
	}
	pickedPaths := map[string]bool{}
	for _, path := range briefing.PickedPaths {
		if trimmed := strings.ToLower(strings.TrimSpace(path)); trimmed != "" {
			pickedPaths[trimmed] = true
		}
	}
	out := make([]BubaoProfileSuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		title := strings.TrimSpace(suggestion.Title)
		prompt := strings.TrimSpace(suggestion.Prompt)
		if pickedTitle != "" && title == pickedTitle {
			continue
		}
		if pickedPrompt != "" && prompt == pickedPrompt {
			continue
		}
		if suggestion.ProjectPath != "" && pickedPaths[strings.ToLower(strings.TrimSpace(suggestion.ProjectPath))] {
			continue
		}
		out = append(out, suggestion)
	}
	return out
}

// saveBubaoProfileBriefingState 把切换后的卡片写回当天的简报文件（保留原始
// 的键/生成时间/摘要/模型次数，只替换 Briefing）。
func (a *App) saveBubaoProfileBriefingState(briefing BubaoProfileBriefing) {
	if a == nil || strings.TrimSpace(briefing.Key) == "" {
		return
	}
	file, err := a.loadBubaoProfileBriefingFile()
	if err != nil || file == nil || file.Key != briefing.Key {
		file = &bubaoProfileBriefingFile{
			Key:         briefing.Key,
			GeneratedAt: briefing.GeneratedAt,
			FactDigest:  bubaoProfileFactDigest(briefing.Profile.Projects),
		}
	}
	file.Briefing = briefing
	if err := a.saveBubaoProfileBriefingFile(file); err != nil {
		log.Printf("[bubao] profile briefing save: %v", err)
	}
}
