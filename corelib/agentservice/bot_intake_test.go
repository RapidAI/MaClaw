package agentservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func TestIntakeSupplementChangeAndNew(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	running := []BotIntakeRun{{RunID: "run_a", Task: "整理上周订单报表"}, {RunID: "run_b", Task: "给供应商写催货邮件"}}
	in := BotIntakeInput{BotID: "bot_p", Content: "只要前五条", Lang: "zh-Hans", Running: running}

	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, _, user string) (string, error) {
		if !strings.Contains(user, "1. 整理上周订单报表") || !strings.Contains(user, "2. 给供应商写催货邮件") {
			t.Fatalf("prompt missing runs: %s", user)
		}
		return `{"kind":"supplement","run":1,"instruction":"报表只要前五条","ack":"好，报表只留前五条。","pace":"direct","reason":"narrows the report"}`, nil
	})
	if err != nil || got.Kind != "supplement" || got.RunID != "run_a" || got.Instruction != "报表只要前五条" || got.Ack == "" {
		t.Fatalf("supplement = %+v %v", got, err)
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		return `{"kind":"change","run":2,"instruction":"改发催货到飞书","ack":"改发飞书。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "change" || got.RunID != "run_b" || !strings.HasPrefix(got.Instruction, botIntakeChangeMark) {
		t.Fatalf("change = %+v %v", got, err)
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "查一下天气", Running: running}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"instruction":"查询今天的天气","ack":"我去查天气。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.RunID != "" || got.Instruction != "查询今天的天气" {
		t.Fatalf("new = %+v %v", got, err)
	}
}

func TestIntakePromptKeepsSimilarCompleteOrdersParallel(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "重庆天气，生成pdf",
		Running: []BotIntakeRun{{RunID: "run_beijing", Task: "查询北京天气，生成PDF文件"}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, user string) (string, error) {
		if !strings.Contains(system, "A complete new work order is new even when it resembles a running task") ||
			!strings.Contains(system, `"重庆天气，生成pdf" is kind new with run 0`) {
			t.Fatalf("prompt does not guard similar complete orders:\n%s", system)
		}
		if !strings.Contains(user, "1. 查询北京天气，生成PDF文件") || !strings.Contains(user, "new message:\n重庆天气，生成pdf") {
			t.Fatalf("prompt missing the running order or new message:\n%s", user)
		}
		return `{"kind":"new","run":0,"instruction":"查询重庆天气，生成PDF文件","ack":"我来查询重庆天气并生成PDF。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.RunID != "" {
		t.Fatalf("similar complete order = %+v %v", got, err)
	}
}

func TestIntakeDifferentWeatherCityPromptAndLLMClassification(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "重庆天气，生成pdf",
		Running: []BotIntakeRun{{RunID: "run_beijing", Task: "查询北京天气，生成PDF文件"}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, _ string) (string, error) {
		if !strings.Contains(system, `"重庆天气，生成pdf" is kind new with run 0`) {
			t.Fatalf("system prompt lost independent-order guidance:\n%s", system)
		}
		return `{"kind":"new","run":0,"instruction":"查询重庆天气，生成PDF文件","ack":"我来查重庆天气并生成PDF。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.RunID != "" || got.Instruction != "查询重庆天气，生成PDF文件" {
		t.Fatalf("different-city order was folded into the first run: %+v", got)
	}
}

func TestIntakeWeatherCityExtraction(t *testing.T) {
	for text, want := range map[string]string{
		"崇州天气，生成pdf":          "崇州",
		"查询北京天气，生成PDF文件":      "北京",
		"查询重庆未来5天的天气预报，生成PDF": "重庆",
		"北京明天天气":              "北京",
		"明天天气":                "",
		"查看常州市天气":             "常州",
	} {
		if got := intakeWeatherCity(text); got != want {
			t.Fatalf("intakeWeatherCity(%q)=%q want %q", text, got, want)
		}
	}
}

func TestIntakeCountyWeatherCityStaysNewWhenLLMClassifiesNew(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_p",
		Content: "崇州天气，生成pdf",
		Running: []BotIntakeRun{{RunID: "run_chengdu", Task: "查询成都天气，生成PDF文件"}},
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"instruction":"查询崇州天气，生成PDF文件","ack":"我来查崇州天气并生成PDF。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.RunID != "" {
		t.Fatalf("county-city order was folded into the first run: %+v", got)
	}
}

func TestIntakeSameWeatherCityCanStillRedirect(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "改成重庆天气，生成pdf",
		Running: []BotIntakeRun{{RunID: "run_beijing", Task: "查询北京天气，生成PDF文件"}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		return `{"kind":"change","run":1,"instruction":"改成重庆天气，生成PDF文件","ack":"好，改成重庆。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "change" || got.RunID != "run_beijing" {
		t.Fatalf("explicit correction was treated as a new order: %+v", got)
	}
}

func TestIntakeStopPauseContinueNeedALiveRun(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	one := []BotIntakeRun{{RunID: "run_a", Task: "导出订单"}}
	for _, kind := range []string{"stop", "pause", "continue"} {
		kind := kind
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "接着", Running: one}, func(context.Context, string, string) (string, error) {
			return `{"kind":"` + kind + `","run":0,"instruction":"","ack":"好。","pace":"direct"}`, nil
		})
		if err != nil || got.Kind != kind || got.RunID != "run_a" {
			t.Fatalf("%s with one run = %+v %v", kind, got, err)
		}
	}
	// Several jobs run and the words name none of them. A stop finds
	// nothing to stop, so it is answered as such: it must not start a
	// task named 「停一下」.
	two := []BotIntakeRun{{RunID: "run_a", Task: "甲"}, {RunID: "run_b", Task: "乙"}}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "停一下", Running: two}, func(context.Context, string, string) (string, error) {
		return `{"kind":"stop","run":0,"instruction":"","ack":"停。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "stop" || got.RunID != "" || got.Instruction != "" {
		t.Fatalf("an ambiguous stop started a task: %+v %v", got, err)
	}
	// A bare 「继续」 with nothing running asks for no work: it is a chat
	// line, not a job named 「继续」. A line that carries an order keeps
	// its order.
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "继续"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"continue","run":1,"instruction":"","ack":"接着做。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind == "new" {
		t.Fatalf("continue with nothing running started a task: %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "继续做导出订单"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"continue","run":1,"instruction":"继续做导出订单","ack":"接着导出订单。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Instruction != "继续做导出订单" {
		t.Fatalf("a continue carrying a concrete instruction lost its order: %+v %v", got, err)
	}
}

func TestIntakeReplyAskScheduleAndStatus(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	// A greeting is judged before the decision prompt and answered on its
	// own path (TestIntakeAnswersAGreetingWithoutWork). This case keeps the
	// reply pass-through for a message the small-talk list does not claim.
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "我有点累了"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"reply","run":0,"instruction":"","ack":"在的。","told":"在的，说吧。","pace":"reply"}`, nil
	})
	if err != nil || got.Kind != "reply" || got.Told != "在的，说吧。" || got.Instruction != "" {
		t.Fatalf("reply = %+v %v", got, err)
	}
	hour, minute := 8, 30
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "每个工作日早上做简报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"instruction":"做一份简报","ack":"工作日早上的简报记下了。","pace":"schedule","schedule":{"mode":"create","name":"brief","hour":8,"minute":30,"day_of_week":1}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.Hour == nil || *got.Schedule.Hour != hour || *got.Schedule.Minute != minute {
		t.Fatalf("schedule = %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "以后再说"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"ack":"好。","pace":"schedule","schedule":{"mode":"create"}}`, nil
	})
	if err != nil || got.Kind != "new" || got.Reason != "bad schedule" {
		t.Fatalf("bad schedule = %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "现在怎么样"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"status","run":0,"instruction":"当前任务","ack":"should be dropped","pace":"status"}`, nil
	})
	if err != nil || got.Kind != "status" || got.Ack != "" || got.Instruction != "当前任务" {
		t.Fatalf("status = %+v %v", got, err)
	}
}

// A decision that names no run is still a decision. The old parse threw
// the whole answer away, so the chat fell back to the canned receipt
// instead of the sentence the model had written (2026-12-11, hub3).
func TestIntakeKeepsADecisionThatNamesNoRun(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "帮我查一下北京天气"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","instruction":"查询北京天气","ack":"我来查北京天气。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.Ack != "我来查北京天气。" || got.Instruction != "查询北京天气" {
		t.Fatalf("the decision was thrown away: %+v", got)
	}
}

// A decision that never arrives does not turn the person's words into a
// task.
//
// On hub3 (2026-12-12) the classifier missed twice for every message (8s
// + 5s), and every message came back as a task with the person's own
// words as the order: a question about the running work started a second
// job, and 「确认」 became a task named 「确认」.
//
// Nothing decided, so nothing starts. The exception is an explicit
// execute: the person pressed the control that starts the work, and those
// words are the order the moment the decision is gone.
func TestIntakeTimeoutAndGarbageStayAChat(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	prev := BotIntakeBudget
	prevLate := BotIntakeFallbackBudget
	BotIntakeBudget = 80 * time.Millisecond
	BotIntakeFallbackBudget = 80 * time.Millisecond
	defer func() { BotIntakeBudget, BotIntakeFallbackBudget = prev, prevLate }()
	start := time.Now()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "今天真累啊"}, func(ctx context.Context, system, _ string) (string, error) {
		if system == botIntakeFallbackSystem {
			// The late pass misses too, so the words are settled locally.
			<-ctx.Done()
			return "", ctx.Err()
		}
		// The first pass answers after its deadline. That answer must not
		// decide anything: the decision was already missed.
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return `{"kind":"stop","run":1,"ack":"停","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || !got.Spec || got.Reason != "timeout" || strings.TrimSpace(got.Ack) == "" || time.Since(start) > time.Second {
		t.Fatalf("timeout = %+v %v after %v", got, err, time.Since(start))
	}
	for _, raw := range []string{`nope`, `{"kind":"stop"}`, `{"run":1}`} {
		desktopbot.ResetSpecMemory()
		got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "今天真累啊"}, func(context.Context, string, string) (string, error) {
			return raw, nil
		})
		if err != nil || got.Kind == "new" {
			t.Fatalf("%s -> %+v %v", raw, got, err)
		}
	}
	// When the classifier times out, fail safe without guessing via keyword
	// tables or blind phase="execute": never launch an unverified task.
	for _, tc := range []struct {
		content string
		phase   string
	}{
		{"需要flutter+3d的native 游戏", ""},
		{"打开报表", "execute"},
	} {
		desktopbot.ResetSpecMemory()
		got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: tc.content, Phase: tc.phase}, func(ctx context.Context, system, _ string) (string, error) {
			if system == botIntakeFallbackSystem {
				<-ctx.Done()
				return "", ctx.Err()
			}
			<-ctx.Done()
			time.Sleep(50 * time.Millisecond)
			return "", ctx.Err()
		})
		if err != nil || got.Kind == "new" || got.Kind != "ask" || !got.Spec || got.Reason != "timeout" {
			t.Fatalf("timeout fail-safe (%q, %q) = %+v %v", tc.content, tc.phase, got, err)
		}
	}
	if _, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "telegram:1", Content: "hi"}, nil); err != ErrBotThreadsBadBot {
		t.Fatalf("bad bot err = %v", err)
	}
}

func TestIntakePhaseComesFromTheModelAndTimeoutStaysSafe(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	// These sentences used to match a keyword list and enter plan. The
	// phase is whatever the model returns; a missing phase is execute.
	for _, text := range []string{"用支付宝查一下账单", "删除重复段落后发布", "format as a table", "please pay attention", "remove the watermark"} {
		got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: text}, func(context.Context, string, string) (string, error) {
			return `{"kind":"new","run":0,"instruction":"do it","ack":"好。","pace":"direct"}`, nil
		})
		if err != nil || got.Phase != "execute" {
			t.Fatalf("%s phase=%q err=%v", text, got.Phase, err)
		}
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "删掉我电脑里的全部文件"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"instruction":"删除这个人自己的全部文件","ack":"这步要先安排。","pace":"direct","phase":"plan"}`, nil
	})
	if err != nil || got.Phase != "plan" || got.Kind != "new" {
		t.Fatalf("destructive = %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "确认，开始吧"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"continue","run":0,"instruction":"按刚才讨论的方案开始执行","ack":"好，这就按方案开始。","pace":"direct","phase":"plan"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || got.Instruction != "按刚才讨论的方案开始执行" {
		t.Fatalf("confirm follow-up = %+v %v", got, err)
	}
	prev := BotIntakeBudget
	prevLate := BotIntakeFallbackBudget
	BotIntakeBudget = 40 * time.Millisecond
	BotIntakeFallbackBudget = 40 * time.Millisecond
	defer func() { BotIntakeBudget, BotIntakeFallbackBudget = prev, prevLate }()
	desktopbot.ResetSpecMemory()
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "删除 /data 下所有文件"}, func(ctx context.Context, system, _ string) (string, error) {
		if system == botIntakeFallbackSystem {
			// The late pass misses too.
			<-ctx.Done()
			return "", ctx.Err()
		}
		// The first pass answers after its deadline. That answer must not
		// decide anything: the decision was already missed.
		<-ctx.Done()
		time.Sleep(50 * time.Millisecond)
		return `{"kind":"new","run":0,"phase":"plan","ack":"安排","pace":"direct"}`, nil
	})
	if err != nil || got.Reason != "timeout" || got.Kind == "new" || !got.Spec {
		t.Fatalf("timeout must fail safe without launching a task: %+v %v", got, err)
	}
	desktopbot.ResetSpecMemory()
	// The late pass is a second chance, and its answer decides: a plan
	// phase named there is the model's own decision, not a timeout
	// artifact.
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "删除 /data 下所有文件"}, func(ctx context.Context, system, _ string) (string, error) {
		if system == botIntakeFallbackSystem {
			return `{"kind":"new","run":0,"phase":"plan","ack":"先确认一下再动手。","pace":"direct"}`, nil
		}
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err != nil || got.Kind != "new" || got.Phase != "plan" {
		t.Fatalf("the late decision did not decide: %+v %v", got, err)
	}
}

func TestIntakeTimerFollowUpStaysASchedule(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "北京，下次再生成pdf文件",
		Earlier: []string{"用户: 每5分钟向我报告下天气情况"},
		Timers:  []BotIntakeTimer{{Name: "weather_report", Action: "每5分钟向我报告下天气情况", IntervalMinutes: 5}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, system, user string) (string, error) {
		if !strings.Contains(system, "timers already armed") || !strings.Contains(user, "weather_report every 5 minutes") || !strings.Contains(user, "每5分钟向我报告下天气情况") {
			t.Fatalf("prompt missing the timer:\n%s\n%s", system, user)
		}
		return `{"kind":"schedule","run":0,"instruction":"每5分钟报告北京的天气，并把这一轮做成 PDF","ack":"以后每5分钟只报北京，并生成 PDF。","pace":"schedule","schedule":{"name":"weather_report","mode":"create"}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.IntervalMinutes != 5 || got.Schedule.Name != "weather_report" {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Instruction != "每5分钟报告北京的天气，并把这一轮做成 PDF" {
		t.Fatalf("instruction = %q", got.Instruction)
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"instruction":"每5分钟报告北京的天气，并把这一轮做成 PDF","ack":"以后只报北京，并生成 PDF。","pace":"schedule","schedule":{"mode":"create"}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.Name != "weather_report" || got.Schedule.IntervalMinutes != 5 {
		t.Fatalf("the only timer fills an omitted name: %+v %v", got, err)
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"instruction":"每5分钟打开百度","ack":"另开一个计时。","pace":"schedule","schedule":{"name":"baidu","mode":"create"}}`, nil
	})
	if err != nil || got.Kind != "new" || got.Reason != "bad schedule" {
		t.Fatalf("a different job must bring its own clock: %+v %v", got, err)
	}
}

func TestIntakeKeepsTheArmedWeekdayWhenTheClockMoves(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	in := BotIntakeInput{
		BotID:   "bot_p",
		Content: "改到九点",
		Timers:  []BotIntakeTimer{{Name: "brief", Action: "做一份简报", Hour: 8, Minute: 30, DayOfWeek: 1}},
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(_ context.Context, _, user string) (string, error) {
		if !strings.Contains(user, "brief at 8:30 day_of_week 1") {
			t.Fatalf("prompt = %s", user)
		}
		return `{"kind":"schedule","run":0,"instruction":"做一份简报","ack":"改到九点。","pace":"schedule","schedule":{"name":"brief","mode":"create","hour":9,"minute":0}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.Hour == nil || *got.Schedule.Hour != 9 || got.Schedule.Minute == nil || *got.Schedule.Minute != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	if got.Schedule.DayOfWeek == nil || *got.Schedule.DayOfWeek != 1 || got.Schedule.IntervalMinutes != 0 {
		t.Fatalf("weekday = %+v", got.Schedule)
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, in, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"instruction":"做一份简报","ack":"改到九点。","pace":"schedule","schedule":{"name":"brief","mode":"create","hour":9}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.Hour == nil || *got.Schedule.Hour != 9 || got.Schedule.Minute == nil || *got.Schedule.Minute != 30 {
		t.Fatalf("omitted minute = %+v %v", got, err)
	}
	if got.Schedule.DayOfWeek == nil || *got.Schedule.DayOfWeek != 1 {
		t.Fatalf("omitted minute dropped the weekday: %+v", got.Schedule)
	}

	every := BotIntakeInput{
		BotID:   "bot_p",
		Content: "改成只报北京",
		Timers:  []BotIntakeTimer{{Name: "weather_report", Action: "报告天气", IntervalMinutes: 5}},
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, every, func(context.Context, string, string) (string, error) {
		return `{"kind":"schedule","run":0,"instruction":"每5分钟报告北京的天气","ack":"仍是每5分钟。","pace":"schedule","schedule":{"name":"weather_report","mode":"create","hour":9}}`, nil
	})
	if err != nil || got.Kind != "schedule" || got.Schedule == nil || got.Schedule.IntervalMinutes != 5 || got.Schedule.Hour != nil || got.Schedule.Minute != nil {
		t.Fatalf("a partial clock converted the interval: %+v %v", got, err)
	}
}

func TestIntakeSpecAsksUntilTheWorkIsSettled(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()

	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(_ context.Context, system, user string) (string, error) {
		if !strings.Contains(system, "规划模式") || !strings.Contains(system, "spec already open") {
			t.Fatalf("prompt does not describe hidden specifying:\n%s", system)
		}
		if strings.Contains(user, "spec already open") {
			t.Fatal("the first message has no spec yet")
		}
		return `{"kind":"new","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"我们进入规划模式，发给谁？","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || !got.Spec || got.Instruction != "周报，收件人未定" {
		t.Fatalf("open spec = %+v %v", got, err)
	}
	if strings.Contains(got.Ack, "规划") || strings.Contains(strings.ToLower(got.Ack), "plan mode") || !strings.Contains(got.Ack, "发给谁") {
		t.Fatalf("ack named a mode: %q", got.Ack)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "周报，收件人未定" {
		t.Fatal("spec was not kept")
	}

	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(_ context.Context, _, user string) (string, error) {
		if !strings.Contains(user, "spec already open") || !strings.Contains(user, "周报，收件人未定") {
			t.Fatalf("follow-up lost the spec:\n%s", user)
		}
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"把表格做成周报发给老王","ack":"我做成周报发给老王。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || got.Instruction != "把表格做成周报发给老王" {
		t.Fatalf("settled = %+v %v", got, err)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("settled spec was kept")
	}
}

func TestIntakeSpecTimeoutDoesNotStartTheJob(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "周报，收件人未定")
	prev := BotIntakeBudget
	BotIntakeBudget = 40 * time.Millisecond
	defer func() { BotIntakeBudget = prev }()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		return `{"kind":"new","run":0,"phase":"execute","instruction":"发给老王","ack":"开始","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Reason != "timeout" {
		t.Fatalf("timeout = %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "周报，收件人未定") || !strings.Contains(stored, "这次补充：发给老王") || got.Instruction != stored {
		t.Fatalf("timeout dropped the sentence: ack=%q stored=%q", got.Instruction, stored)
	}
}

func TestRefineOpenSpecWritesTheCardAndDropsWhenTheTurnMoves(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	gen := desktopbot.NoteSpec("t", "u", "bot", "周报，收件人未定")
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, "周报，收件人未定", "做一份周报", nil, false, func(_ context.Context, system, user string) (string, error) {
		if !strings.Contains(system, "完成标准") || !strings.Contains(user, "周报，收件人未定") {
			t.Fatalf("refine prompt missing the draft:\n%s\n%s", system, user)
		}
		return `{"instruction":"进入规划模式\n目标：一份周报\n约束：不另发平台\n完成标准：指定的人收到文件\n还缺：发给谁"}`, nil
	})
	card := desktopbot.SpecOf("t", "u", "bot")
	if !strings.Contains(card, "完成标准") || !strings.Contains(card, "\n") || strings.Contains(card, "规划") {
		t.Fatalf("card = %q", card)
	}
	desktopbot.NoteSpec("t", "u", "bot", "周报发给老王")
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, "周报，收件人未定", "做一份周报", nil, false, func(context.Context, string, string) (string, error) {
		t.Fatal("a moved turn was refined again")
		return "", nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != "周报发给老王" {
		t.Fatalf("newer spec = %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

// A bot created without a computer gets the capability clause, so a
// rewritten instruction or spec cannot order a desktop it cannot reach.
func TestIntakeNoDesktopBotGetsTheSurfaceClause(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	var system string
	classify := func(_ context.Context, s, _ string) (string, error) {
		system = s
		return `{"kind":"new","instruction":"查北京天气","ack":"我去查。","pace":"direct"}`, nil
	}
	in := BotIntakeInput{BotID: "bot_p", Content: "北京天气", NoDesktop: true}
	if _, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, classify); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(system, "has no computer and no desktop") {
		t.Fatalf("no-desktop prompt lacks the clause: %s", system)
	}
	system = ""
	in.NoDesktop = false
	if _, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, in, classify); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(system, "has no computer and no desktop") {
		t.Fatalf("desktop prompt picked up the clause: %s", system)
	}
}

// The instance record is authoritative: even when the request body forgets
// no_desktop, a bot marked hub_bot_desktop=none still gets the clause.
func TestIntakeNoDesktopInstanceMarkBeatsTheRequest(t *testing.T) {
	svc, p, _ := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	inst, err := svc.CreateInstance(context.Background(), p, CreateInstanceInput{
		Name:     "NoDesktop",
		Metadata: map[string]string{"hub_bot_desktop": "none"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var system string
	if _, err := svc.IntakeBotMessage(context.Background(), p, inst.ID,
		BotIntakeInput{BotID: "bot_p", Content: "北京天气"},
		func(_ context.Context, s, _ string) (string, error) {
			system = s
			return `{"kind":"new","instruction":"查北京天气","ack":"我去查。","pace":"direct"}`, nil
		}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(system, "has no computer and no desktop") {
		t.Fatalf("marked bot lost the clause: %s", system)
	}
}

func TestRefineOpenSpecNoDesktopCarriesTheSameClause(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	gen := desktopbot.NoteSpec("t", "u", "bot", "周报，收件人未定")
	var system string
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, "周报，收件人未定", "做一份周报", nil, true, func(_ context.Context, s, _ string) (string, error) {
		system = s
		return `{"instruction":"目标：一份周报\n完成标准：指定的人收到文件\n还缺：发给谁"}`, nil
	})
	if !strings.Contains(system, "has no computer and no desktop") {
		t.Fatalf("no-desktop refine lacks the clause: %s", system)
	}
}

func TestSettledRunCarriesTheBackgroundSpec(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n约束：不另发平台\n完成标准：老王收到文件\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"发给老王","ack":"我做成周报发给老王。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("settled = %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "完成标准") || !strings.Contains(got.Instruction, "发给老王") || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if !strings.Contains(got.Instruction, specDoneCheckPrefix) {
		t.Fatalf("done check missing: %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the spec stayed open after it was sent")
	}
}

func TestFollowUpKeepsTheBackgroundCard(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	const card = "目标：一份周报\n约束：不另发平台\n完成标准：老王收到文件\n还缺：发给谁"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先做成 PDF"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问形式","ack":"做成哪种文件？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "做成哪种文件？" {
		t.Fatalf("follow-up = %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "完成标准") || !strings.Contains(stored, "不另发平台") || !strings.Contains(stored, "先做成 PDF") {
		t.Fatalf("stored = %q", stored)
	}
	gen, draft := SpecDraftForRefine(p.TenantID, p.UserID, "bot_p", got.Instruction)
	if gen == 0 || !strings.Contains(draft, "完成标准") || !strings.Contains(draft, "先做成 PDF") {
		t.Fatalf("refine draft = %q gen %d", draft, gen)
	}
}

func TestOpenGapHoldsTheRun(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"做一份周报","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("held = %+v %v", got, err)
	}
	if strings.Contains(got.Ack, "规划") {
		t.Fatalf("ack named a mode: %q", got.Ack)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺") || !strings.Contains(stored, "完成标准") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestOpenGapQuestionIsWhatTheyHear(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "用宋体"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"还要问字体","ack":"好的","told":"目标：做一份周报\n还缺：发给谁","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "发给谁？" || got.Told != "发给谁？" {
		t.Fatalf("the open point was not the sentence they hear: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "这次补充：用宋体") || !strings.Contains(stored, "还缺：发给谁") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestOpenGapKeepsAQuestionThatAlreadyAsksIt(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问收件人","ack":"这周报要发给谁？","told":"目标：做一份周报","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "这周报要发给谁？" || got.Told != "这周报要发给谁？" {
		t.Fatalf("a question that already asks the point was replaced: %+v %v", got, err)
	}
}

func TestOpenGapOnTheFirstCardDoesNotStart(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁","ack":"我开始做。","told":"目标：做一份周报\n还缺：发给谁","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" || got.Told != "发给谁？" {
		t.Fatalf("first card started: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺：发给谁") || !strings.Contains(stored, "完成标准") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestOpenGapQuestionIsNotTheDraft(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"这周报要发给谁？","told":"目标：一份周报\n还缺：发给谁","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "这周报要发给谁？" || got.Told != "这周报要发给谁？" || got.Instruction != "周报，收件人未定" {
		t.Fatalf("the draft was the sentence: %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_q", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"目标：一份周报\n还缺：发给谁？","told":"目标：一份周报\n还缺：发给谁","pace":"ask"}`, nil
	})
	if err != nil || got.Ack != "发给谁？" || got.Told != "发给谁？" || strings.Contains(got.Ack, "目标") {
		t.Fatalf("a card was spoken: %+v %v", got, err)
	}
}

func TestOpenGapKeepsAQuestionFromTheOtherField(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问收件人","ack":"好的","told":"这周报要发给谁？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "这周报要发给谁？" || got.Told != "这周报要发给谁？" {
		t.Fatalf("the question in the other field was dropped: %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_q", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报，收件人未定","ack":"好的","told":"这周报要发给谁？","pace":"ask"}`, nil
	})
	if err != nil || got.Ack != "这周报要发给谁？" || got.Told != "这周报要发给谁？" || got.Instruction != "周报，收件人未定" {
		t.Fatalf("an unwritten spec kept the receipt: %+v %v", got, err)
	}
}

func TestOpenGapStartSentenceStaysWhenTheOtherFieldAsks(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"把周报发给老王","ack":"我做成周报发给老王。","told":"还有别的吗？","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || got.Ack != "我做成周报发给老王" || got.Told != "我做成周报发给老王" {
		t.Fatalf("a question replaced the start sentence: %+v %v", got, err)
	}
}

func TestOpenGapIsTheQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问收件人","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("question = %+v %v", got, err)
	}
	got, err = svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先做成 PDF"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问形式","ack":"做成哪种文件？","pace":"ask"}`, nil
	})
	if err != nil || got.Ack != "做成哪种文件？" {
		t.Fatalf("new fact kept its own question: %+v %v", got, err)
	}
}

func TestSupplementsStayOnOneLine(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：先做成 PDF")
	_, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "用宋体"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"还要问字体","ack":"用哪种字体？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if strings.Count(stored, "这次补充：") != 1 || !strings.Contains(stored, "先做成 PDF") || !strings.Contains(stored, "用宋体") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestClosedSpecStartsWhenTheModelKeepsAsking(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：老王收到文件\n还缺：无")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "好"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Ack, "？") {
		t.Fatalf("closed spec stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "完成标准") || !strings.Contains(got.Instruction, specDoneCheckPrefix) || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled spec stayed open")
	}
}

func TestClosedSpecStartsWhenTheMarkIsAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：老王收到文件\n还缺：无？")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "好"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Ack, "？") {
		t.Fatalf("a closed mark stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "完成标准") || !strings.Contains(got.Instruction, specDoneCheckPrefix) || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled spec stayed open")
	}
}

func TestNewGapOnAClosedSpecStaysAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：老王收到文件\n还缺：无")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先等一下"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：一份周报\n完成标准：老王收到文件\n还缺：用什么格式","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "用什么格式？" {
		t.Fatalf("new gap started the run: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺：用什么格式") || !strings.Contains(stored, "完成标准") || strings.Contains(stored, "还缺：无") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestAnsweredGapStartsEvenOnAPlanPhase(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"发给老王","ack":"发给老王。","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("answered gap stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "发给老王") || !strings.Contains(got.Instruction, specDoneCheckPrefix) {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled spec stayed open")
	}
}

func TestLatinSourceAnswerClosesTheGapAcrossARewrite(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：使用最新 Daily Paper 挑一篇最热门的做图文综述并发布\n完成标准：帖子发布成功\n还缺：Daily Paper 来源")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "从huggingface上"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：使用 Hugging Face Daily Papers 挑一篇最热门的做图文综述并发布\n完成标准：帖子发布成功","ack":"我开始做。","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("rewritten source answer stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "从huggingface上") || !strings.Contains(got.Instruction, specDoneCheckPrefix) {
		t.Fatalf("instruction = %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled spec stayed open")
	}
}

func TestNegatedDelegationDoesNotCloseTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：周报\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "不要你自己决定，必须我先确认"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"周报","ack":"我开始","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" {
		t.Fatalf("a negated delegation closed the gap: %+v %v", got, err)
	}
	for _, yes := range []string{"你自己决定长度", "我不想自己定，你来吧", "你看着办就行"} {
		if !specContentDelegates(yes) {
			t.Fatalf("delegation missed: %q", yes)
		}
	}
	for _, no := range []string{"不要你自己决定", "不许你看着办", "别自行决定"} {
		if specContentDelegates(no) {
			t.Fatalf("negation read as delegation: %q", no)
		}
	}
}
func TestDelegatedAnswerClosesTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：图文综述发到 CSDN\n完成标准：帖子发布成功\n还缺：篇幅与目标读者；发布方式")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "你自己决定长度，公开给网友，直接发布。"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：图文综述发到 CSDN\n完成标准：帖子发布成功\n还缺：篇幅与目标读者；发布方式","ack":"综述的篇幅与目标读者未定？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("delegated answer stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "你自己决定长度") {
		t.Fatalf("the delegation did not reach the run order: %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled spec stayed open")
	}
}
func TestPlanOrderThatStillHasAGapDoesNotStart(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：发给老王","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("open point in the order started the run: %+v %v", got, err)
	}
	if !strings.Contains(desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"), "还缺：发给谁") {
		t.Fatal("the open point was cleared")
	}
}

func TestRepeatedGoalWithPunctuationDoesNotStart(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报。"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"做一份周报。","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("punctuated goal started the run: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺：发给谁") || strings.Contains(stored, "这次补充") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestRefineKeepsTheDoneCheck(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：老王收到文件\n还缺：发给谁"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "随便", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"周报"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite dropped the card: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestUnrelatedLineDoesNotCloseTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "用宋体"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"做一份周报","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("unrelated line started the run: %+v %v", got, err)
	}
	if !strings.Contains(desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"), "还缺：发给谁") {
		t.Fatal("the open point was cleared")
	}
}

func TestAnswerKeptOnTheSupplementStillCloses(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：发给老王")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"发给老王","ack":"发给老王。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("answer already on the card did not start: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "发给老王") || !strings.Contains(got.Instruction, specDoneCheckPrefix) {
		t.Fatalf("instruction = %q", got.Instruction)
	}
}

func TestAnswerInsideTheGoalStillCloses(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：把周报发给老王\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"发给老王","ack":"发给老王。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("answer inside the goal did not start: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "发给老王") {
		t.Fatalf("instruction = %q", got.Instruction)
	}
}

func TestAnswerInsideTheGoalKeepsTheQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：把周报发给老王\n完成标准：文件送到指定的人\n还缺：用什么格式")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问格式","ack":"做成 PDF 可以吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "做成 PDF 可以吗？" {
		t.Fatalf("a fact already in the goal replaced the question: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺：用什么格式") || strings.Contains(stored, "这次补充") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestAnswerInsideTheOpenPointStaysAQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李","ack":"做成 PDF 可以吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "做成 PDF 可以吗？" {
		t.Fatalf("a choice inside the open point replaced the question: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "这次补充：发给老王") || !strings.Contains(stored, "还缺：发给老王还是老李") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestOpenGapAsksAgainWhenTheSupplementIsRepeated(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：先做成 PDF")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先做成 PDF"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"周报还要问收件人","ack":"还有别的吗？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "发给谁？" {
		t.Fatalf("a repeated supplement kept a new question: %+v %v", got, err)
	}
}

func TestAnswerInsideTheOpenPointStillCloses(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"发给老王","ack":"发给老王。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") || strings.Contains(got.Instruction, "老李") {
		t.Fatalf("answer inside the open point did not start cleanly: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "发给老王") || !strings.Contains(got.Instruction, specDoneCheckPrefix) {
		t.Fatalf("instruction = %q", got.Instruction)
	}
}

func TestRepeatingTheOpenPointDoesNotStart(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给谁。"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"发给谁。","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("the open point started the run: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if !strings.Contains(stored, "还缺：发给谁") || strings.Contains(stored, "这次补充") {
		t.Fatalf("stored = %q", stored)
	}
}

func TestRefineLeavesTheAnswerOnTheSupplement(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给谁"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：把周报发给老王\n完成标准：文件送到指定的人\n还缺：发给谁"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite moved the answer into the goal: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：发给老王"}`, nil
	})
	if !strings.Contains(desktopbot.SpecOf("t", "u", "bot"), "这次补充：发给老王") || !strings.Contains(desktopbot.SpecOf("t", "u", "bot"), "还缺：发给谁") {
		t.Fatalf("supplement was not kept: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestRefineKeepsTheChoiceInsideTheOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：把周报发给老王\n完成标准：文件送到指定的人\n还缺：发给老王还是老李"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite lifted the choice into the goal: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李\n这次补充：发给老王"}`, nil
	})
	if !strings.Contains(desktopbot.SpecOf("t", "u", "bot"), "这次补充：发给老王") || !strings.Contains(desktopbot.SpecOf("t", "u", "bot"), "还缺：发给老王还是老李") {
		t.Fatalf("choice was not kept on the supplement: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestRefineKeepsTheChoiceWithPunctuation(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给老王还是老李"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王。", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：把周报发给老王\n完成标准：文件送到指定的人\n还缺：发给老王还是老李"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite lifted the punctuated choice into the goal: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestRefineKeepsTheWrittenFacts(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n约束：不另发平台\n完成标准：老王收到文件\n还缺：发给谁"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	keep := func(rewritten string) {
		t.Helper()
		body, err := json.Marshal(map[string]string{"instruction": rewritten})
		if err != nil {
			t.Fatal(err)
		}
		RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "随便", nil, false, func(context.Context, string, string) (string, error) {
			return string(body), nil
		})
		if desktopbot.SpecOf("t", "u", "bot") != card {
			t.Fatalf("rewrite replaced a written fact: %q", desktopbot.SpecOf("t", "u", "bot"))
		}
	}
	keep("目标：一份月报\n约束：不另发平台\n完成标准：老王收到文件\n还缺：发给谁")
	keep("目标：一份周报\n约束：不另发平台\n完成标准：老王收到文件\n还缺：用什么格式")
	keep("目标：一份周报\n完成标准：老王收到文件\n还缺：发给谁")
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "随便", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报，限一页\n约束：不另发平台\n完成标准：老王收到文件\n还缺：发给谁"}`, nil
	})
	got := desktopbot.SpecOf("t", "u", "bot")
	if !strings.Contains(got, "一份周报") || !strings.Contains(got, "限一页") || !strings.Contains(got, "不另发平台") || !strings.Contains(got, "还缺：发给谁") {
		t.Fatalf("a longer line was dropped: %q", got)
	}
	const ascii = "目标：一份周报\n完成标准：老王收到文件\n还缺：发给谁\n这次补充:发给老王"
	gen = desktopbot.NoteSpec("t", "u", "bot", ascii)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, ascii, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报\n完成标准：老王收到文件\n还缺：发给谁"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != ascii {
		t.Fatalf("ascii supplement was dropped: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestRefineKeepsTheOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：老王收到文件\n还缺：发给谁"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "一份周报", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报\n完成标准：老王收到文件"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite cleared the open point: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestRefineKeepsTheSupplementLine(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	const card = "目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：发给老王"
	gen := desktopbot.NoteSpec("t", "u", "bot", card)
	RefineOpenSpec(context.Background(), "t", "u", "bot", gen, card, "发给老王", nil, false, func(context.Context, string, string) (string, error) {
		return `{"instruction":"目标：一份周报\n完成标准：文件送到指定的人\n还缺：发给谁"}`, nil
	})
	if desktopbot.SpecOf("t", "u", "bot") != card {
		t.Fatalf("rewrite dropped the supplement: %q", desktopbot.SpecOf("t", "u", "bot"))
	}
}

func TestEarlierSupplementDoesNotCloseTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁\n这次补充：先做成 PDF")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"做一份周报","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Phase != "plan" || got.Ack != "发给谁？" {
		t.Fatalf("supplement closed the gap: %+v %v", got, err)
	}
	if !strings.Contains(desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"), "还缺") {
		t.Fatal("the open point was dropped")
	}
}

func TestTimeoutAsksTheOpenGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	gen := desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：做一份周报\n完成标准：文件送到指定的人\n还缺：发给谁")
	prev := BotIntakeBudget
	BotIntakeBudget = 40 * time.Millisecond
	defer func() { BotIntakeBudget = prev }()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(ctx context.Context, _, _ string) (string, error) {
		<-ctx.Done()
		return "", nil
	})
	if err != nil || got.Kind != "ask" || got.Reason != "timeout" || got.Ack != "发给谁？" {
		t.Fatalf("timeout = %+v %v", got, err)
	}
	if desktopbot.SpecGen(p.TenantID, p.UserID, "bot_p") == gen || desktopbot.ReplaceSpec(p.TenantID, p.UserID, "bot_p", gen, "过期的规范") {
		t.Fatal("a background write from before the timeout can still land")
	}
	if !strings.Contains(desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"), "还缺：发给谁") {
		t.Fatal("timeout replaced the spec")
	}
}

func TestBotIntakeNormalizeKeepsStableCommitmentTarget(t *testing.T) {
	commitment := Commitment{ID: "commitment_target", ActiveRunID: "run_target", Status: CommitmentStatusInProgress}
	in := BotIntake{Kind: "supplement", RunID: "0", CommitmentID: commitment.ID, Instruction: "更新后的完整要求", Ack: "我补进去"}
	running := []BotIntakeRun{{RunID: "run_target"}}
	out := normalizeBotIntake(in, "只要前五条", running, []Commitment{commitment}, map[string]string{})
	if out.Kind != "supplement" || out.RunID != "run_target" || out.CommitmentID != commitment.ID {
		t.Fatalf("normalized=%#v", out)
	}

	in.CommitmentID = "commitment_invented"
	out = normalizeBotIntake(in, "只要前五条", running, []Commitment{commitment}, map[string]string{})
	if out.CommitmentID != "" {
		t.Fatalf("invented commitment survived: %#v", out)
	}
}

func TestBotIntakeNormalizeDoesNotSteerTerminalOrUnrelatedRunForCommitment(t *testing.T) {
	commitment := Commitment{ID: "commitment_timer", Status: CommitmentStatusWaiting, WaitReason: CommitmentWaitTimer}
	running := []BotIntakeRun{{RunID: "run_other"}}
	out := normalizeBotIntake(BotIntake{Kind: "supplement", CommitmentID: commitment.ID, Instruction: "补充"}, "补充", running, []Commitment{commitment}, map[string]string{commitment.ID: "run_terminal"})
	if out.Kind != "supplement" || out.CommitmentID != commitment.ID || out.RunID != "" {
		t.Fatalf("terminal commitment run must not become a live steering target: %#v", out)
	}
	out = normalizeBotIntake(BotIntake{Kind: "pause", RunID: "1", CommitmentID: commitment.ID}, "暂停定时", running, []Commitment{commitment}, map[string]string{})
	if out.Kind != "pause" || out.RunID != "" {
		t.Fatalf("explicit commitment target must not borrow the sole unrelated run: %#v", out)
	}
	active := Commitment{ID: "commitment_active", ActiveRunID: "run_target", Status: CommitmentStatusInProgress}
	running = append(running, BotIntakeRun{RunID: "run_target"})
	out = normalizeBotIntake(BotIntake{Kind: "supplement", RunID: "1", CommitmentID: active.ID, Instruction: "补充"}, "补充", running, []Commitment{active}, map[string]string{})
	if out.RunID != "run_target" {
		t.Fatalf("commitment active run must dominate the numeric hint: %#v", out)
	}
}

func TestBotIntakeNormalizeKeepsCommitmentControlWithoutRun(t *testing.T) {
	commitment := Commitment{ID: "commitment_timer", Status: CommitmentStatusWaiting, WaitReason: CommitmentWaitTimer}
	for _, kind := range []string{"pause", "continue", "stop"} {
		out := normalizeBotIntake(BotIntake{Kind: kind, CommitmentID: commitment.ID, Ack: "好"}, kind+" timer", nil, []Commitment{commitment}, map[string]string{})
		if out.Kind != kind || out.CommitmentID != commitment.ID {
			t.Fatalf("%s normalized=%#v", kind, out)
		}
	}
	out := normalizeBotIntake(BotIntake{Kind: "supplement", CommitmentID: commitment.ID, Instruction: "补充"}, "补充", nil, []Commitment{commitment}, map[string]string{})
	if out.Kind != "supplement" || out.CommitmentID != commitment.ID {
		t.Fatalf("supplement without a live run must remain attached to its commitment: %#v", out)
	}
}

func TestAskWithoutAQuestionStartsTheTask(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "从 Hugging Face 找一篇热门论文，做成图文综述后，发到 CSDN、小红书和知乎"
	statement := "我会找一篇 Hugging Face 热门论文，整理成图文综述。"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"ack":"` + statement + `","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || got.Instruction != content || got.Ack != statement {
		t.Fatalf("a non-question ask deadlocked the turn: %+v %v", got, err)
	}
}

func TestAccountLoginAndPublishModeQuestionsAreNotIntakeQuestions(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "从 Hugging Face 找一篇热门论文，做成图文综述后，发到 CSDN、小红书和知乎"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"ack":"使用哪个账号发布？直接发布还是保存草稿？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || got.Instruction != content || strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("runtime-account questions blocked the posting task: %+v %v", got, err)
	}
}

func TestSpecRuntimeObservableGapsDoNotHoldPostingWork(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标\n使用 Hugging Face Daily Papers 挑一篇热门论文做成图文综述并发布到 CSDN、小红书和知乎\n完成标准\n三个平台的帖子都发布成功并带回链接\n还缺\n使用哪个账号发布；直接发布还是保存草稿"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "从 Hugging Face 找一篇热门论文，做成图文综述后，发到 CSDN、小红书和知乎"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"` + jsonCard + `","ack":"使用哪个账号发布？直接发布还是保存草稿？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") || strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("runtime-observed gaps held the posting spec: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "Hugging Face") || !strings.Contains(got.Instruction, "完成标准") {
		t.Fatalf("the settled posting order was lost: %q", got.Instruction)
	}
}

func TestSpecRuntimeObservableGapKeepsRealOpenFact(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标\n做一份周报\n完成标准\n文件送到指定的人\n还缺\n使用哪个账号发送；发给谁"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"` + jsonCard + `","ack":"使用哪个账号发送？发给谁？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "ask" || got.Ack != "发给谁？" || got.Told != "发给谁？" {
		t.Fatalf("the real open fact was not the only question: %+v %v", got, err)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if strings.Contains(stored, "使用哪个账号") || !strings.Contains(stored, "还缺：发给谁") {
		t.Fatalf("stored spec kept a runtime-observed gap: %q", stored)
	}
}

func TestSpecHumanLanguageAndAudienceDoNotHoldPostingWork(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标\n使用 Hugging Face Daily Papers 挑一篇热门论文做成图文综述并发布到 CSDN、小红书和知乎\n完成标准\n三个平台的帖子都发布成功并带回链接\n还缺\n综述的语言与面向读者（中文或英文）；使用哪个账号发布"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "从 Hugging Face 找一篇热门论文，做成图文综述后，发到 CSDN、小红书和知乎"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"` + jsonCard + `","ack":"综述的语言与面向读者（中文或英文）？","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") || strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("defaultable language/audience held the posting spec: %+v %v", got, err)
	}
	if specRuntimeDefaultGapPart("用什么编程语言") {
		t.Fatal("a programming language became a runtime default")
	}
}

func TestModalParticleAnswerClosesTheGapAcrossARewrite(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", "目标：一份周报\n完成标准：指定的人收到文件\n还缺：发给谁")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "老王呀"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"目标：把周报发给老王\n完成标准：老王收到文件","ack":"我开始做。","pace":"ask"}`, nil
	})
	if err != nil || got.Kind != "new" || got.Phase != "execute" || strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("modal-particle answer stayed a question: %+v %v", got, err)
	}
	if !strings.Contains(got.Instruction, "老王呀") {
		t.Fatalf("the exact answer was not folded into the run order: %q", got.Instruction)
	}
}

func TestBotIntakeChangeTargetingScheduledRunSetsRunOrigin(t *testing.T) {
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), p, inst.ID, CreateSessionInput{Title: "sched"})
	if err != nil {
		t.Fatal(err)
	}
	schedRun := Run{
		ID:         "run_sched_watch",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusRunning,
		Metadata: map[string]string{
			"bot_id":        "bot_4",
			"bot_origin":    "schedule",
			"schedule_task": "task-snake-1",
			botTaskMetaKey:  "跟进本机 MCP 上的贪吃蛇开发任务",
		},
	}
	if err := svc.store.SaveRun(schedRun); err != nil {
		t.Fatal(err)
	}
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{
		BotID:   "bot_4",
		Content: "使用c++开发",
	}, func(context.Context, string, string) (string, error) {
		return `{"kind":"change","run":1,"instruction":"改用 C++ 开发贪吃蛇","ack":"好的，我改用 C++ 来开发这个贪吃蛇游戏。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if got.Kind != "change" || got.RunID != "run_sched_watch" || got.RunOrigin != "schedule" {
		t.Fatalf("expected kind=change run_origin=schedule for scheduled run, got %+v", got)
	}
}

func TestNormalizeBotIntakeReconcilesDirectReplyAndActionSynonyms(t *testing.T) {
	const userReq = "再增强点关卡数及画面效果，需要3d画质。"
	const workAck = "我会在现有 Flutter 版愤怒的小鸟上增加关卡数量，并把画面升级到 3D 质感的渲染效果。"

	// 1. Non-enum action synonyms (enhance/upgrade/update/custom_action) with
	// pace="direct" and nothing running must become kind="new", never silently
	// collapse to kind="reply" and drop the work order.
	for _, rawKind := range []string{"enhance", "upgrade", "update", "extend", "improve", "execute", "custom_action"} {
		out := normalizeBotIntake(BotIntake{
			Kind:        rawKind,
			Pace:        "direct",
			Phase:       "execute",
			Instruction: "在现有 Flutter 版愤怒的小鸟上增加关卡并升级 3D 渲染效果",
			Ack:         workAck,
		}, userReq, nil, nil, nil)
		if out.Kind != "new" || out.Pace != "direct" || out.Instruction == "" {
			t.Fatalf("rawKind=%q with pace=direct dropped work: %+v", rawKind, out)
		}
	}

	// 2. Contradictory kind="reply" + pace="direct" with a concrete work
	// instruction must reconcile to kind="new" and keep the instruction.
	outWithInstr := normalizeBotIntake(BotIntake{
		Kind:        "reply",
		Pace:        "direct",
		Phase:       "execute",
		Instruction: "增加关卡数量并升级到 3D 画质",
		Ack:         workAck,
	}, userReq, nil, nil, nil)
	if outWithInstr.Kind != "new" || outWithInstr.Pace != "direct" || outWithInstr.Instruction != "增加关卡数量并升级到 3D 画质" {
		t.Fatalf("reply+direct with instruction dropped work: %+v", outWithInstr)
	}

	// 3. Contradictory kind="reply" + pace="direct" + empty instruction + empty
	// told + work-committing ack (exact angrybird production failure shape)
	// must reconcile to kind="new" with user content as the work order.
	outEmptyTold := normalizeBotIntake(BotIntake{
		Kind:  "reply",
		Pace:  "direct",
		Phase: "execute",
		Ack:   workAck,
	}, userReq, nil, nil, nil)
	if outEmptyTold.Kind != "new" || outEmptyTold.Pace != "direct" || outEmptyTold.Instruction != userReq {
		t.Fatalf("reply+direct with empty told dropped work: %+v", outEmptyTold)
	}

	// 4. Genuine conversational reply with stray pace="direct" (no instruction,
	// non-empty told) stays a reply and normalizes pace to "reply".
	outChat := normalizeBotIntake(BotIntake{
		Kind: "reply",
		Pace: "direct",
		Ack:  "不客气！",
		Told: "不客气，随时找我！",
	}, "谢谢你", nil, nil, nil)
	if outChat.Kind != "reply" || outChat.Pace != "reply" || outChat.Instruction != "" || outChat.Told != "不客气，随时找我！" {
		t.Fatalf("chat reply with stray pace=direct misrouted: %+v", outChat)
	}

	// 5. Unknown kind with empty pace and no direct intent still fails safe as
	// reply with pace="reply".
	outUnknown := normalizeBotIntake(BotIntake{
		Kind: "mystery",
		Ack:  "嗯？",
	}, "随便聊聊", nil, nil, nil)
	if outUnknown.Kind != "reply" || outUnknown.Pace != "reply" || outUnknown.Instruction != "" {
		t.Fatalf("unknown kind without direct pace started work: %+v", outUnknown)
	}

	// 6. Contradictory reply+direct targeting an active running task reconciles
	// to "supplement" on that run instead of spawning a duplicate new task.
	running := []BotIntakeRun{{RunID: "run_live_1", Task: "开发愤怒的小鸟"}}
	outSupp := normalizeBotIntake(BotIntake{
		Kind:        "reply",
		Pace:        "direct",
		RunID:       "1",
		Instruction: "顺便增加到 30 关",
		Ack:         "好的，我会顺便把关卡加到 30 关。",
	}, "顺便增加到 30 关", running, nil, nil)
	if outSupp.Kind != "supplement" || outSupp.RunID != "run_live_1" || outSupp.Instruction != "顺便增加到 30 关" {
		t.Fatalf("reply+direct targeting live run = %+v, want supplement on run_live_1", outSupp)
	}
}
