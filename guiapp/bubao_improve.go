package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// 布宝的任务自我改进。
//
// 用户交待一件事，布宝把它变成任务；任务跑完了，布宝还要看一眼：这个结果
// 满足用户当初的要求吗？不满足，就自己分析、自己下一条改进命令、让任务再跑
// 一遍。用户不用盯着任务，也不用一遍遍问「好了没」。
//
// 判断和下命令都是一次轻量模型调用：用布宝自己绑的那个模型，限流或临时故障
// 时退回 MaClaw 官方 auto（和 bubao_reply.go 同一套）。判断不了的时候不猜：
// 任务按原样汇报给用户，一句不少。
//
// 权威边界：改进命令只是任务的一条普通命令，它仍然要过任务自己的确认门
// （删除、密钥、部署、花钱）。布宝替用户省掉的是「盯着」的功夫，不是安全门。

const (
	// bubaoImproveTimeout bounds one judgment call.
	bubaoImproveTimeout = 20 * time.Second
	// bubaoImproveMaxRounds is how many improvement rounds one task gets.
	// 每一轮都是一次真实的任务运行，所以这个数要小：试完就诚实报告。
	bubaoImproveMaxRounds = 2
	// bubaoImproveGoalMaxRunes bounds the requirement text.
	bubaoImproveGoalMaxRunes = 800
	// bubaoImproveResultMaxRunes bounds the result text.
	bubaoImproveResultMaxRunes = 1200
	// bubaoImproveCommandMaxRunes bounds the generated command.
	bubaoImproveCommandMaxRunes = 600
	// bubaoImproveSummaryMaxRunes bounds the user-facing summary.
	bubaoImproveSummaryMaxRunes = 200
	// bubaoImproveGapMaxRunes bounds the judge's gap description.
	bubaoImproveGapMaxRunes = 300
	// bubaoImproveNextStepMaxRunes bounds the "what 布宝 is about to make the
	// task do" line the improving report carries.
	bubaoImproveNextStepMaxRunes = 160
)

// bubaoImproveVerdict is the judge's answer about one result.
type bubaoImproveVerdict struct {
	// Satisfied says the result meets the requirement.
	Satisfied bool `json:"satisfied"`
	// Gap says what is missing. Empty when there is nothing to say.
	Gap string `json:"gap"`
	// Command is the next instruction for the task. Empty when Satisfied.
	Command string `json:"command"`
	// Summary is one short sentence for the user: what changed, or why it
	// could not change.
	Summary string `json:"summary"`
}

// bubaoImproveRequest is the fact sheet for one judgment.
type bubaoImproveRequest struct {
	// Goal is what the user asked for, in the user's own words. It is the
	// yardstick the result is measured against.
	Goal string `json:"goal"`
	// Result is what the task produced, or the error it died on.
	Result string `json:"result"`
	// Failed marks a round that ended in an error.
	Failed bool `json:"failed"`
	// Attempts is how many improvement rounds already ran.
	Attempts int `json:"attempts"`
	// TaskName names the task.
	TaskName string `json:"task_name"`
}

var (
	// bubaoImproveJudgeFn replaces the judgment call in tests.
	bubaoImproveJudgeFn func(a *App, ctx context.Context, req bubaoImproveRequest) (bubaoImproveVerdict, error)
	// bubaoImproveSendFn replaces the command send in tests.
	bubaoImproveSendFn func(a *App, path, command string) error
)

// bubaoImproveJudge asks the model whether the result meets the requirement,
// and what to do about it when it does not.
func (a *App) bubaoImproveJudge(ctx context.Context, req bubaoImproveRequest) (bubaoImproveVerdict, error) {
	if strings.TrimSpace(req.Goal) == "" {
		return bubaoImproveVerdict{}, errors.New("没有可比的要求")
	}
	if bubaoImproveJudgeFn != nil {
		return bubaoImproveJudgeFn(a, ctx, req)
	}
	cfg, ok := a.bubaoReplyLLMConfig("")
	if !ok {
		return bubaoImproveVerdict{}, errors.New("布宝没有可用的模型")
	}
	verdict, err := a.bubaoImproveAsk(ctx, cfg, req)
	if err != nil && (isSubAgentRateLimitError(err.Error()) || isSubAgentTransientProviderError(err.Error())) {
		if fallback, found := a.bubaoReplyLLMConfig("rate_limited"); found && !sameBubaoReplyEndpoint(cfg, fallback) {
			log.Printf("[bubao] improve judge falls back to official auto: %v", err)
			verdict, err = a.bubaoImproveAsk(ctx, fallback, req)
		}
	}
	if err != nil {
		return bubaoImproveVerdict{}, err
	}
	return verdict, nil
}

// bubaoImproveAsk sends one judgment request and reads the judge's answer.
func (a *App) bubaoImproveAsk(ctx context.Context, cfg corelib.MaclawLLMConfig, req bubaoImproveRequest) (bubaoImproveVerdict, error) {
	messages := []interface{}{
		map[string]string{"role": "system", "content": bubaoImproveSystemPrompt()},
		map[string]string{"role": "user", "content": bubaoImproveFactSheet(req)},
	}
	traceCtx := llm.WithRequestTrace(ctx, llm.RequestTrace{Caller: "bubao-improve"})
	client := &http.Client{Timeout: bubaoImproveTimeout}
	resp, err := doSimpleLLMRequest(traceCtx, cfg, messages, client, bubaoImproveTimeout)
	if err != nil {
		return bubaoImproveVerdict{}, err
	}
	if resp == nil {
		return bubaoImproveVerdict{}, errors.New("bubao improve: empty response")
	}
	return parseBubaoImproveVerdict(resp.Content, req.Failed)
}

// parseBubaoImproveVerdict reads the judge's JSON.
func parseBubaoImproveVerdict(raw string, failed bool) (bubaoImproveVerdict, error) {
	text := extractJSONObject(raw)
	if text == "" {
		return bubaoImproveVerdict{}, errors.New("bubao improve: 回答里没有 JSON")
	}
	var verdict bubaoImproveVerdict
	if err := json.Unmarshal([]byte(text), &verdict); err != nil {
		return bubaoImproveVerdict{}, err
	}
	verdict.Gap = clipBubaoRunes(strings.TrimSpace(verdict.Gap), bubaoImproveGapMaxRunes)
	verdict.Summary = clipBubaoRunes(strings.TrimSpace(verdict.Summary), bubaoImproveSummaryMaxRunes)
	verdict.Command = clipBubaoRunes(strings.TrimSpace(verdict.Command), bubaoImproveCommandMaxRunes)
	if failed {
		// 失败不是达标：失败的任务永远还有事要做。
		verdict.Satisfied = false
	}
	return verdict, nil
}

// bubaoImproveSystemPrompt tells the model what it is judging and what it may
// not do.
func bubaoImproveSystemPrompt() string {
	return "你是布宝的任务质量裁判。用户把一件事交给你，你把它变成一个任务去做；任务做完之后，你要判断这个结果满不满足用户当初的要求。\n\n" +
		"规则如下：\n" +
		"- 用户的要求里如果写了明确的指标、标准或验收条件，就拿它当尺子：结果没到就是没到。\n" +
		"- 用户的要求里如果没有明确的验收标准，就看任务有没有真的把要求的事做完；做完了就算满足。\n" +
		"- 不要为了显得严格而挑毛病。要求已经满足时，老实说满足。\n" +
		"- 不满足的时候，给出一条具体的、能直接发给任务的改进命令：说清楚要改什么、怎么改，不要空话。\n" +
		"- gap 只写当前结果差在哪、缺什么。\n" +
		"- summary 用和用户要求相同的语言写一句话：satisfied 为 false 且给出 command 时，只写「这次打算改什么动作」（例如「改用天气 API 查询北京实时天气并重做报告」），不要复述 gap 或当前缺陷；无法改进时写为什么改不了；satisfied 为 true 时写现在达标了。\n" +
		"- 只输出一个 JSON 对象，不要解释，不要加代码块标记。\n\n" +
		"输出格式：{\"satisfied\": true 或 false, \"gap\": \"...\", \"command\": \"...\", \"summary\": \"...\"}\n" +
		"- satisfied 为 true 时，command 留空字符串。\n" +
		"- satisfied 为 false 时，command 必须是一条能直接执行的命令。"
}

// bubaoImproveFactSheet is what the judge gets to look at.
func bubaoImproveFactSheet(req bubaoImproveRequest) string {
	var lines []string
	lines = append(lines, "用户的要求："+clipBubaoRunes(strings.TrimSpace(req.Goal), bubaoImproveGoalMaxRunes))
	if name := strings.TrimSpace(req.TaskName); name != "" {
		lines = append(lines, "任务名："+name)
	}
	result := clipBubaoRunes(strings.TrimSpace(req.Result), bubaoImproveResultMaxRunes)
	if req.Failed {
		lines = append(lines, "这一轮的结果：任务失败了")
		lines = append(lines, "错误："+result)
	} else {
		lines = append(lines, "这一轮的结果："+result)
	}
	if req.Attempts > 0 {
		lines = append(lines, fmt.Sprintf("已经改进过 %d 次了", req.Attempts))
	}
	return strings.Join(lines, "\n")
}

// bubaoImproveSend hands one improvement command to the task. It is an
// ordinary task command: the task's own confirmation gates still apply.
func (a *App) bubaoImproveSend(path, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return errors.New("改进命令是空的")
	}
	if bubaoImproveSendFn != nil {
		return bubaoImproveSendFn(a, path, command)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 布宝's own improvement round is background work on a task the user may
	// not be looking at. The origin marker keeps it from opening a tab.
	if _, err := a.mcpSendCommand(mcpContextWithBubao(ctx), path, command, "", "", false); err != nil {
		return err
	}
	return nil
}

// BubaoImproveTask asks 布宝 to improve one task now.
//
// The user can ask for it ("改进这个任务"), and the watcher asks for it on its
// own when a result falls short. Both go through the same judge, so both say
// the same thing.
func (a *App) BubaoImproveTask(projectPath string) (map[string]any, error) {
	if a == nil {
		return nil, errors.New("没有找到这个任务")
	}
	path := normalizeProjectSessionPath(projectPath)
	if path == "" {
		return nil, errors.New("没有找到这个任务")
	}
	if bubaoWatchEntryFor(path) == nil {
		return nil, errors.New("这个任务不在布宝的观察名单里")
	}
	// 要求是另一条线上写进来的（bubaoWatchGoal），读也得在锁内：
	// bubaoWatchGoalFor 才是那个带锁的读法，锁外读会和那次写撞车。
	goal := bubaoWatchGoalFor(path)
	if goal == "" {
		return nil, errors.New("这个任务没有记下用户的要求，没法判断要不要改进")
	}
	ctx, cancel := context.WithTimeout(context.Background(), bubaoImproveTimeout)
	defer cancel()
	view, err := a.mcpGetTask(ctx, path, "")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(view.Status) == mcpStatusRunning {
		// 还在跑就没有结果：半截结果拿去和用户的要求比，比出来的结论是假的。
		return nil, errors.New("这个任务还在跑，跑完了再改进")
	}
	result := strings.TrimSpace(view.Text)
	if result == "" {
		result = strings.TrimSpace(view.Error)
	}
	if result == "" {
		return nil, errors.New("这个任务还没有结果可以改进")
	}
	verdict, err := a.bubaoImproveJudge(ctx, bubaoImproveRequest{
		Goal:     goal,
		Result:   result,
		Failed:   view.Status == mcpStatusFailed,
		Attempts: bubaoWatchAttempts(path),
		TaskName: strings.TrimSpace(view.Name),
	})
	if err != nil {
		return nil, err
	}
	if verdict.Satisfied {
		return map[string]any{
			"sent":      false,
			"satisfied": true,
			"gap":       verdict.Gap,
			"summary":   verdict.Summary,
		}, nil
	}
	if strings.TrimSpace(verdict.Command) == "" {
		return map[string]any{
			"sent":      false,
			"satisfied": false,
			"gap":       verdict.Gap,
			"summary":   verdict.Summary,
		}, nil
	}
	if err := a.bubaoImproveSend(path, verdict.Command); err != nil {
		return nil, err
	}
	bubaoWatchRecordAttempt(path, verdict)
	return map[string]any{
		"sent":      true,
		"satisfied": false,
		"command":   verdict.Command,
		"gap":       verdict.Gap,
		"summary":   verdict.Summary,
	}, nil
}
