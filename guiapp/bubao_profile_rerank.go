package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// 阶段四 · 排序层（§11.4 / §11.5）。
//
// 排序器只决定**顺序**，不生成文案：文案仍由现有的生成环节负责。
// 形态复用 corelib/tool 的 listwise 重排接口（D21），加分照
// corelib/memory/rerank.go 的 blendRelevanceRerank（D22：有界、不替换）。
//
// 失败降级（§11.6）：没配模型 / 调用失败 / 超时 / 返回长度对不上 / 返回空
// —— 一律回到召回顺序，建议照常出。排序永远不能导致「没有建议」。

const (
	// bubaoProfileRerankBand 是排序器能加的分上限。
	//
	// 照 memoryRerankBand（2.0）：排序器的意见是**加分**，不是替换 —— 无界的
	// 加分会让一条模型偏爱的建议盖掉所有客观依据。
	bubaoProfileRerankBand = 2.0
	// bubaoProfileRerankTimeout 限一次排序调用。
	bubaoProfileRerankTimeout = 15 * time.Second
)

// bubaoProfileReranker 把候选池交给模型排一遍顺序。
//
// 它实现的是 corelib/tool 的 listwise 重排接口：候选不超过 20 条，返回的
// 是排序后的候选名（这里的候选名是候选的身份 key）。
type bubaoProfileReranker struct {
	ctx     context.Context
	cfg     corelib.MaclawLLMConfig
	client  *http.Client
	timeout time.Duration
}

// Rerank asks the model to order the candidates. It returns the candidate
// names in ranked order, or an error when the answer cannot be trusted.
func (r bubaoProfileReranker) Rerank(userMessage string, candidates []tool.CandidateSummary, topK int) ([]string, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	if topK <= 0 || topK > len(candidates) {
		topK = len(candidates)
	}
	timeout := r.timeout
	if timeout <= 0 {
		timeout = bubaoProfileRerankTimeout
	}
	ctx := r.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoProfileRerankSystemPrompt()},
		map[string]string{"role": "user", "content": userMessage},
	}
	client := r.client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-profile-rerank"})
	resp, err := doSimpleLLMRequest(traceCtx, r.cfg, messages, client, timeout)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("bubao profile rerank: empty response")
	}
	return bubaoProfileParseRanking(resp.Content, candidates, topK)
}

// bubaoProfileRerankSystemPrompt tells the model what it may answer.
//
// 它只排顺序：不许写文案、不许给建议、不许编候选 —— 编出来的 id 会被
// 校验丢掉，整份排序作废。
func bubaoProfileRerankSystemPrompt() string {
	return "你是推荐排序器。你拿到一份关于这个人的画像摘要，和一批「可以马上做的事」，\n" +
		"每条候选有一个 id。\n\n" +
		"规则如下：\n" +
		"- 只决定顺序。不要写文案，不要给建议，不要解释。\n" +
		"- 只输出候选里出现过的 id，**原样照抄**；不要改写 id，不要新增候选。\n" +
		"- id 就是下面候选每一行的**第一个字段**（类别|项目标识，形如\n" +
		"  \"finish|d:/work/site\"）。它不是项目名 —— 照抄整段，别只抄名字。\n" +
		"- 优先把能直接推进当前活跃主线、产出具体成果或消除重复劳动的任务（收尾 finish、把重复活自动化 schedule、接着做 recent-visible、内容创作 content-piece、新闻简报 news-brief）排在前面；不要把冷掉的旧项目交接（closeout）排在活跃项目前面。\n" +
		"- 从最该做排到最不该做。\n" +
		"- 只输出一个 JSON 数组，元素是 id 字符串，例如 [\"finish|d:/work/a\",\"content-piece|d:/work/b\"]。\n" +
		"- 不要加代码块标记。"
}

// bubaoProfileRerankQuery is what the ranker looks at.
//
// query = 人层画像摘要 + 本轮上下文（§11.7）：画像不只是加分项，它本身就是
// 排序的依据。
func bubaoProfileRerankQuery(facts bubaoProfileHumanFacts, candidates []bubaoProfileCandidate) string {
	var b strings.Builder
	if summary := strings.TrimSpace(facts.Summary); summary != "" {
		b.WriteString("这个人的画像：\n")
		b.WriteString(summary)
		b.WriteString("\n\n")
	}
	b.WriteString("候选（每行一条，id | 做什么 | 为什么是现在）：\n")
	for _, candidate := range candidates {
		b.WriteString(candidate.Key)
		b.WriteString(" | ")
		b.WriteString(candidate.Title)
		b.WriteString(" | ")
		b.WriteString(candidate.Why)
		b.WriteString("\n")
	}
	return b.String()
}

// bubaoProfileCandidateSummaries turns candidates into the listwise input.
func bubaoProfileCandidateSummaries(candidates []bubaoProfileCandidate) []tool.CandidateSummary {
	out := make([]tool.CandidateSummary, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, tool.CandidateSummary{
			Name:        candidate.Key,
			Description: candidate.Class,
			BodySummary: candidate.Title + " —— " + candidate.Why,
		})
	}
	return out
}

// bubaoProfileParseRanking reads the model answer and keeps it only when it
// matches the pool.
//
// 长度对不上、有编出来的 id、有重复 —— 一律作废（§11.6）：排序坏了就回到
// 召回顺序，不能让它变成新的失败点。
func bubaoProfileParseRanking(raw string, candidates []tool.CandidateSummary, topK int) ([]string, error) {
	text := extractJSONArray(raw)
	if text == "" {
		return nil, errors.New("bubao profile rerank: no array in answer")
	}
	var names []string
	if err := json.Unmarshal([]byte(text), &names); err != nil {
		return nil, fmt.Errorf("bubao profile rerank: %w", err)
	}
	known := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		known[candidate.Name] = true
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !known[name] {
			return nil, fmt.Errorf("bubao profile rerank: unknown candidate %q", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("bubao profile rerank: duplicate candidate %q", name)
		}
		seen[name] = true
		out = append(out, name)
		if len(out) >= topK {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("bubao profile rerank: empty ranking")
	}
	// 长度对不上：模型只排了一半 —— 它没提到的候选一个加分都拿不到，会被
	// 压到最后。那不是排序，是漏排。宁可整份作废，回到召回顺序（§11.6）。
	want := topK
	if want > len(candidates) {
		want = len(candidates)
	}
	if len(out) != want {
		return nil, fmt.Errorf("bubao profile rerank: got %d rankings, want %d", len(out), want)
	}
	return out, nil
}

// extractJSONArray pulls the outermost [...] out of model output, stripping
// optional markdown fences.
func extractJSONArray(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if strings.HasPrefix(text, "```") {
		text = strings.TrimPrefix(text, "```json")
		text = strings.TrimPrefix(text, "```")
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
	}
	start := strings.Index(text, "[")
	end := strings.LastIndex(text, "]")
	if start < 0 || end < start {
		return ""
	}
	return text[start : end+1]
}

// bubaoProfileRankCandidates asks the model to order the pool.
//
// 排序失败不是错误：调用方拿不到顺序就按召回顺序走，建议照常出（§11.6）。
func (a *App) bubaoProfileRankCandidates(ctx context.Context, cfg corelib.MaclawLLMConfig, candidates []bubaoProfileCandidate, facts bubaoProfileHumanFacts) ([]string, error) {
	if len(candidates) < 2 {
		return nil, nil
	}
	// 每日总闸（D17）：排序也是一次模型调用，也要领额度。额度用尽就不排 ——
	// 调用方按召回顺序走，建议照常出（§11.6）。
	if !profileModelCallGate(a, desktopUserID) {
		return nil, errProfileModelBudget
	}
	if len(candidates) > bubaoProfileCandidatePoolLimit {
		candidates = candidates[:bubaoProfileCandidatePoolLimit]
	}
	summaries := bubaoProfileCandidateSummaries(candidates)
	reranker := bubaoProfileReranker{
		ctx:     ctx,
		cfg:     cfg,
		client:  &http.Client{Timeout: bubaoProfileRerankTimeout},
		timeout: bubaoProfileRerankTimeout,
	}
	return reranker.Rerank(bubaoProfileRerankQuery(facts, candidates), summaries, len(candidates))
}

// bubaoProfileBlendCandidates folds the ranking into the pool as a bounded
// bonus.
//
// 加分不是替换（D22）：召回分是客观依据，排序器最多加 bubaoProfileRerankBand
// 分。没有排序结果时原样返回（顺序回到召回顺序）。
func bubaoProfileBlendCandidates(candidates []bubaoProfileCandidate, ranked []string) []bubaoProfileCandidate {
	out := append([]bubaoProfileCandidate(nil), candidates...)
	if len(out) == 0 || len(ranked) == 0 {
		return out
	}
	bonus := make(map[string]float64, len(ranked))
	for index, key := range ranked {
		value := bubaoProfileRerankBand
		if len(ranked) > 1 {
			value = bubaoProfileRerankBand * (1 - float64(index)/float64(len(ranked)-1))
		}
		bonus[key] = value
	}
	for index := range out {
		out[index].Score += bonus[out[index].Key]
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Score > out[j].Score
	})
	return out
}

// bubaoProfileCandidateOrder is the pool order as candidate keys.
func bubaoProfileCandidateOrder(candidates []bubaoProfileCandidate) []string {
	out := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		out = append(out, candidate.Key)
	}
	return out
}
