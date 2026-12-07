package guiapp

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func discoveryContentCallbacks(text string) *sharedAgentLoopCallbacks {
	return &sharedAgentLoopCallbacks{
		userText: text,
		userID:   desktopUserID,
		handler:  &IMMessageHandler{},
		semanticSurface: &semanticCallSurface{
			replan: &semanticReplanInput{Classification: intent.ModelDiscoveryClassification()},
		},
		loopCtx: &LoopContext{OfferChatTaskDispatch: true},
	}
}

func TestContentRetrievalUtterance(t *testing.T) {
	if !contentRetrievalUtterance("查询 api2服务器状态") {
		t.Fatal("server status is a content retrieval")
	}
	if !contentRetrievalUtterance("北京天气") {
		t.Fatal("weather is a content retrieval")
	}
	if contentRetrievalUtterance("生成一张图片") {
		t.Fatal("picture creation is not a content retrieval")
	}
	if contentRetrievalUtterance("查一下 https://example.com/status") {
		t.Fatal("a user-supplied URL is fetched directly")
	}
	if contentRetrievalUtterance("给张三发一封邮件") || contentRetrievalUtterance("看一下") {
		t.Fatal("mail and a bare look are not content retrieval")
	}
	base := "api2服务器信息：api2.maclaw.top root [REDACTED]"
	if contentRetrievalUtterance(base+"，保存进知识库") != contentRetrievalUtterance(base) {
		t.Fatal("save wording must not change retrieval activation")
	}
}

func TestContentRetrievalGateOrdersMemoryThenKnowledge(t *testing.T) {
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	for _, name := range []string{"craft_tool", "web_search", "web_fetch", "ssh", "bash", "knowledge_search", chatTaskToolDispatch} {
		handled, allowed, reason := cb.contentRetrievalGate(name)
		if !handled || allowed || !strings.Contains(reason, "memory_recall") {
			t.Fatalf("%s before memory: handled=%v allowed=%v reason=%q", name, handled, allowed, reason)
		}
	}
	if handled, _, _ := cb.contentRetrievalGate("tools_search"); handled {
		t.Fatal("tools_search is decided from its arguments")
	}
	if !cb.IsToolAllowed("tools_search") {
		t.Fatal("tools_search was removed before its arguments could be read")
	}
	if handled, allowed, reason := cb.contentRetrievalGateCall("tools_search", `{"needs":["ssh"]}`); !handled || allowed || !strings.Contains(reason, "memory_recall") {
		t.Fatalf("ssh discovery: handled=%v allowed=%v reason=%q", handled, allowed, reason)
	}
	for _, name := range []string{chatTaskToolSteer, chatTaskToolStop, chatTaskToolRequestInput, "current_datetime"} {
		if handled, _, _ := cb.contentRetrievalGate(name); handled {
			t.Fatalf("%s stays outside the ladder", name)
		}
	}
	if handled, allowed, reason := cb.contentRetrievalGate("memory_recall"); !handled || !allowed || reason != "" {
		t.Fatalf("memory: handled=%v allowed=%v reason=%q", handled, allowed, reason)
	}

	cb.contentRetrievalMemoryDone = true
	for _, name := range []string{"craft_tool", "web_search", "ssh", chatTaskToolDispatch} {
		handled, allowed, reason := cb.contentRetrievalGate(name)
		if !handled || allowed || !strings.Contains(reason, "knowledge_search") || !strings.Contains(reason, "以知识库为准") {
			t.Fatalf("%s before knowledge: handled=%v allowed=%v reason=%q", name, handled, allowed, reason)
		}
	}
	if handled, allowed, _ := cb.contentRetrievalGate("knowledge_search"); !handled || !allowed {
		t.Fatal("knowledge_search after memory must run")
	}

	cb.contentRetrievalKnowledgeDone = true
	for _, name := range []string{"ssh", "web_search", "craft_tool", "tools_search", chatTaskToolDispatch} {
		if handled, _, reason := cb.contentRetrievalGate(name); handled {
			t.Fatalf("%s still owned after both stores: %s", name, reason)
		}
	}
}

func TestContentRetrievalKnowledgeWriteDiscoverySkipsReads(t *testing.T) {
	for _, userText := range []string{
		"api2服务器信息：api2.maclaw.top root [REDACTED]，保存进知识库",
		"save the api2 server status into the knowledge base",
	} {
		cb := discoveryContentCallbacks(userText)
		allowed, reason := cb.IsToolCallAllowed(semanticToolsSearchName, `{"needs":["knowledge_save_text"]}`)
		if !allowed || reason != "" {
			t.Fatalf("write discovery remained behind retrieval for %q: allowed=%v reason=%q", userText, allowed, reason)
		}
		for _, name := range []string{"knowledge_save_text", semanticTrustedKnowledgeIngestAdapter} {
			if handled, _, reason := cb.contentRetrievalGateCall(name, `{"text":"note"}`); handled {
				t.Fatalf("%s was held behind retrieval for %q: %q", name, userText, reason)
			}
		}
	}
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	for _, args := range []string{
		`{"needs":["web_search"]}`,
		`{"needs":["knowledge_save_text","web_search"]}`,
		`{"needs":["knowledge_save_url"]}`,
		`{"needs":["semantic_ingest_trusted_knowledge"]}`,
		`{"needs":"knowledge_save_text"}`,
		`{}`,
	} {
		if handled, allowed, reason := cb.contentRetrievalGateCall(semanticToolsSearchName, args); !handled || allowed || !strings.Contains(reason, "memory_recall") {
			t.Fatalf("non-write discovery escaped retrieval: args=%s handled=%v allowed=%v reason=%q", args, handled, allowed, reason)
		}
	}
}

func TestContentRetrievalGateUsesHistoryAndSkipsOtherTurns(t *testing.T) {
	cb := discoveryContentCallbacks("查询另一台服务器状态")
	cb.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查询 api2服务器状态"},
		{Role: "tool", ToolName: "memory_recall", Content: "old memory" + contentRetrievalMemoryFooter},
		{Role: "tool", ToolName: "knowledge_search", Content: "old knowledge" + contentRetrievalKnowledgeFooter},
		{Role: "assistant", Content: "上一轮已经答完"},
		{Role: "user", Content: "查询另一台服务器状态"},
	}
	if handled, allowed, _ := cb.contentRetrievalGate("craft_tool"); !handled || allowed {
		t.Fatal("an earlier turn's retrieval must not open craft_tool")
	}
	cb.checkpointHistory = append(cb.checkpointHistory, agent.ConversationEntry{
		Role: "tool", ToolName: "memory_recall", Content: "[system rejected] memory_recall_query_required",
	})
	if handled, allowed, _ := cb.contentRetrievalGate("knowledge_search"); !handled || allowed {
		t.Fatal("a rejected memory call is not a consultation")
	}
	cb.checkpointHistory = append(cb.checkpointHistory, agent.ConversationEntry{
		Role: "tool", ToolName: "memory", Content: "No matching memory found." + contentRetrievalMemoryFooter,
	})
	cb.checkpointHistory = append(cb.checkpointHistory, agent.ConversationEntry{
		Role: "user", ToolName: "", Content: "继续", HostContinuation: true,
	})
	if handled, allowed, _ := cb.contentRetrievalGate("knowledge_search"); !handled || !allowed {
		t.Fatal("this turn's memory consultation opens knowledge_search")
	}

	classified := discoveryContentCallbacks("查询 api2服务器状态")
	classified.semanticSurface.replan.Classification = intent.ClassificationResult{Primary: intent.LabelSearch, Reason: "tree"}
	if handled, _, _ := classified.contentRetrievalGate("craft_tool"); handled {
		t.Fatal("a classified turn keeps its own grants")
	}

	direct := discoveryContentCallbacks("打开 https://example.com/status")
	if handled, _, _ := direct.contentRetrievalGate("web_fetch"); handled {
		t.Fatal("a supplied URL is not held behind the ladder")
	}
}

func TestContentRetrievalLegacyMemoryFooterStillCounts(t *testing.T) {
	cb := discoveryContentCallbacks("查询另一台服务器状态")
	cb.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查询另一台服务器状态"},
		{Role: "tool", ToolName: "memory_recall", Content: "old memory" + contentRetrievalMemoryFooterLegacy},
	}
	if handled, allowed, _ := cb.contentRetrievalGate("knowledge_search"); !handled || !allowed {
		t.Fatal("an older memory footer did not open knowledge_search")
	}
	if handled, allowed, _ := cb.contentRetrievalGate("ssh"); !handled || allowed {
		t.Fatal("an older memory footer opened ssh")
	}
}

func TestContentRetrievalCallAllowanceBlocksDispatchUntilKnowledge(t *testing.T) {
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	allowed, reason := cb.IsToolCallAllowed(chatTaskToolDispatch, `{"request":"check the server"}`)
	if allowed || !strings.Contains(reason, "memory_recall") {
		t.Fatalf("dispatch allowed=%v reason=%q", allowed, reason)
	}
	allowed, reason = cb.IsToolCallAllowed("craft_tool", `{"task":"find api2"}`)
	if allowed || !strings.Contains(reason, "memory_recall") {
		t.Fatalf("craft_tool allowed=%v reason=%q", allowed, reason)
	}
	if cb.IsToolAllowed("craft_tool") || cb.IsToolAllowed("knowledge_search") || !cb.IsToolAllowed("memory_recall") {
		t.Fatal("memory_recall is the only retrieval the first wave may run")
	}
	if msg := cb.ToolDenialMessage("craft_tool"); !strings.Contains(msg, "memory_recall") {
		t.Fatalf("denial=%q", msg)
	}
	if allowed, reason = cb.IsToolCallAllowed(chatTaskToolStop, `{}`); !allowed || reason != "" {
		t.Fatalf("stop stays available: allowed=%v reason=%q", allowed, reason)
	}

	cb.contentRetrievalMemoryDone = true
	cb.contentRetrievalKnowledgeDone = true
	if allowed, reason = cb.IsToolCallAllowed("craft_tool", `{"task":"find api2"}`); !allowed {
		t.Fatalf("craft_tool after both stores: %s", reason)
	}
	if _, reason = cb.IsToolCallAllowed("ssh", `{}`); strings.Contains(reason, "memory_recall") {
		t.Fatalf("ssh left the ladder: %s", reason)
	}
}

func TestContentRetrievalExecuteUsesHooks(t *testing.T) {
	h := &IMMessageHandler{}
	h.semanticTrustedMemoryRecall = func(userID, query string) (string, error) {
		if userID != desktopUserID || query != "api2" {
			t.Fatalf("memory principal=%q query=%q", userID, query)
		}
		return "memory says old host", nil
	}
	h.semanticTrustedKnowledgeRead = func(userID, query string) (string, error) {
		if userID != desktopUserID || query != "api2" {
			t.Fatalf("knowledge principal=%q query=%q", userID, query)
		}
		return "knowledge says api2.example.test", nil
	}
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	cb.handler = h

	text, handled := cb.executeContentRetrievalCall("memory_recall", `{}`)
	if !handled || !strings.Contains(text, "memory_recall_query_required") || cb.contentRetrievalMemoryDone {
		t.Fatalf("empty memory query handled=%v done=%v text=%q", handled, cb.contentRetrievalMemoryDone, text)
	}
	text, handled = cb.executeContentRetrievalCall("knowledge_search", `{"query":"api2"}`)
	if !handled || cb.contentRetrievalKnowledgeDone || !strings.Contains(text, "memory_recall") {
		t.Fatalf("knowledge before memory handled=%v done=%v text=%q", handled, cb.contentRetrievalKnowledgeDone, text)
	}

	text, handled = cb.executeContentRetrievalCall("memory_recall", `{"query":"查询 api2服务器状态"}`)
	if !handled || !cb.contentRetrievalMemoryDone || !strings.Contains(text, "old host") || !strings.Contains(text, "记忆这一步已经完成") || !strings.Contains(text, "以知识库为准") {
		t.Fatalf("memory result=%q done=%v", text, cb.contentRetrievalMemoryDone)
	}
	if strings.Contains(text, "下一步调用") || strings.Contains(text, "knowledge_search") || strings.Contains(text, "ssh") {
		t.Fatalf("memory result still orders the next tool: %q", text)
	}
	text, handled = cb.executeContentRetrievalCall("knowledge_search", `{"query":" "}`)
	if !handled || cb.contentRetrievalKnowledgeDone {
		t.Fatalf("empty knowledge query handled=%v done=%v text=%q", handled, cb.contentRetrievalKnowledgeDone, text)
	}
	text, handled = cb.executeContentRetrievalCall("knowledge_search", `{"query":"api2"}`)
	if !handled || !cb.contentRetrievalKnowledgeDone || !strings.Contains(text, "api2.example.test") || !strings.Contains(text, "以本条知识库结果为准") {
		t.Fatalf("knowledge result=%q done=%v", text, cb.contentRetrievalKnowledgeDone)
	}
	if _, handled = cb.executeContentRetrievalCall("ssh", `{}`); handled {
		t.Fatal("ssh is not a ladder call")
	}
}

func TestContentRetrievalKnowledgeErrorDoesNotOpenSSH(t *testing.T) {
	h := &IMMessageHandler{}
	h.semanticTrustedMemoryRecall = func(string, string) (string, error) {
		return "", errors.New("memory store down")
	}
	h.semanticTrustedKnowledgeRead = func(string, string) (string, error) {
		return "", errors.New("database is locked")
	}
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	cb.handler = h
	text, handled := cb.executeContentRetrievalCall("memory_recall", `{"query":"查询 api2服务器状态"}`)
	if !handled || !cb.contentRetrievalMemoryDone || cb.contentRetrievalMemoryEmpty || !strings.Contains(text, "记忆这一步已经完成") || strings.Contains(text, "下一步调用") {
		t.Fatalf("memory error: handled=%v done=%v empty=%v text=%q", handled, cb.contentRetrievalMemoryDone, cb.contentRetrievalMemoryEmpty, text)
	}
	if handled, allowed, _ := cb.contentRetrievalGate("knowledge_search"); !handled || !allowed {
		t.Fatal("knowledge stayed closed after memory failed")
	}
	if handled, allowed, _ := cb.contentRetrievalGate("ssh"); !handled || allowed {
		t.Fatal("ssh opened before knowledge")
	}

	text, handled = cb.executeContentRetrievalCall("knowledge_search", `{"query":"api2"}`)
	if !handled || cb.contentRetrievalKnowledgeDone || cb.contentRetrievalKnowledgeEmpty || cb.contentRetrievalKnowledgeFacts || strings.Contains(text, contentRetrievalKnowledgeFooter) || !strings.Contains(text, "database is locked") {
		t.Fatalf("knowledge error: handled=%v done=%v empty=%v facts=%v text=%q", handled, cb.contentRetrievalKnowledgeDone, cb.contentRetrievalKnowledgeEmpty, cb.contentRetrievalKnowledgeFacts, text)
	}
	if handled, allowed, _ := cb.contentRetrievalGate("ssh"); !handled || allowed {
		t.Fatal("ssh opened after a failed knowledge read")
	}
	cb.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查询 api2服务器状态"},
		{Role: "tool", ToolName: "memory_recall", Content: "memory failed" + contentRetrievalMemoryFooter},
		{Role: "tool", ToolName: "knowledge_search", Content: text},
	}
	cb.contentRetrievalMemoryDone = false
	cb.contentRetrievalKnowledgeDone = false
	if handled, allowed, _ := cb.contentRetrievalGate("ssh"); !handled || allowed {
		t.Fatal("a recorded knowledge error opened ssh")
	}

	empty := discoveryContentCallbacks("查询 api2服务器状态")
	empty.handler = &IMMessageHandler{
		semanticTrustedKnowledgeRead: func(string, string) (string, error) {
			return "No matching knowledge found.", nil
		},
	}
	empty.contentRetrievalMemoryDone = true
	got, handled := empty.executeContentRetrievalCall("knowledge_search", `{"query":"api2"}`)
	if !handled || !empty.contentRetrievalKnowledgeDone || !empty.contentRetrievalKnowledgeEmpty || empty.contentRetrievalKnowledgeFacts || !strings.Contains(got, contentRetrievalKnowledgeFooter) {
		t.Fatalf("empty knowledge: handled=%v done=%v empty=%v facts=%v text=%q", handled, empty.contentRetrievalKnowledgeDone, empty.contentRetrievalKnowledgeEmpty, empty.contentRetrievalKnowledgeFacts, got)
	}
	if handled, _, _ := empty.contentRetrievalGate("ssh"); handled {
		t.Fatal("an empty knowledge result still held ssh")
	}
}

func TestContentRetrievalStopNudgeAndGroupBoundary(t *testing.T) {
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	if nudge := cb.ContentRetrievalStopNudge(); !strings.Contains(nudge, "memory_recall") {
		t.Fatalf("nudge=%q", nudge)
	}
	cb.contentRetrievalMemoryDone = true
	if nudge := cb.ContentRetrievalStopNudge(); !strings.Contains(nudge, "knowledge_search") || !strings.Contains(nudge, "以知识库为准") {
		t.Fatalf("nudge=%q", nudge)
	}
	if msg := cb.ToolDenialMessage("ssh"); !strings.Contains(msg, "knowledge_search") {
		t.Fatalf("denial=%q", msg)
	}
	cb.contentRetrievalKnowledgeDone = true
	if cb.ContentRetrievalStopNudge() != "" {
		t.Fatal("a finished ladder still nudged")
	}
	if discoveryContentCallbacks("生成一张图片").ContentRetrievalStopNudge() != "" {
		t.Fatal("picture creation was nudged onto the ladder")
	}

	group := discoveryContentCallbacks("查询 api2服务器状态")
	group.loopCtx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{}
	if handled, _, _ := group.contentRetrievalGate("ssh"); handled {
		t.Fatal("a group turn entered the desktop ladder")
	}
	if _, handled := group.executeContentRetrievalCall("memory_recall", `{"query":"查询 api2服务器状态"}`); handled {
		t.Fatal("a group turn read memory outside allowsTool")
	}
	if group.ContentRetrievalStopNudge() != "" {
		t.Fatal("a group turn was nudged onto the desktop ladder")
	}
	if group.IsToolAllowed("memory_recall") {
		t.Fatal("group policy listed memory_recall without a grant")
	}
}

func TestContentRetrievalStopNudgeKeepsTheKnowledgeReminder(t *testing.T) {
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	if cb.ContentRetrievalStopNudge() == "" || cb.ContentRetrievalStopNudge() == "" {
		t.Fatal("memory step allows two reminders")
	}
	if cb.ContentRetrievalStopNudge() != "" {
		t.Fatal("memory step nudged a third time")
	}
	cb.contentRetrievalMemoryDone = true
	nudge := cb.ContentRetrievalStopNudge()
	if !strings.Contains(nudge, "knowledge_search") {
		t.Fatalf("knowledge reminder was spent on memory: %q", nudge)
	}
}

func TestContentRetrievalJunkQuerySearchesTheUserText(t *testing.T) {
	h := &IMMessageHandler{}
	var memoryQuery, knowledgeQuery string
	h.semanticTrustedMemoryRecall = func(_, query string) (string, error) {
		memoryQuery = query
		return "", nil
	}
	h.semanticTrustedKnowledgeRead = func(_, query string) (string, error) {
		knowledgeQuery = query
		return "api2.example.test", nil
	}
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	cb.handler = h
	if _, handled := cb.executeContentRetrievalCall("memory_recall", `{"query":"."}`); !handled {
		t.Fatal("memory call was not handled")
	}
	if memoryQuery != "api2" {
		t.Fatalf("memory query=%q", memoryQuery)
	}
	for _, cue := range []string{"a", "查询", "状态", "服务器状态"} {
		if _, handled := cb.executeContentRetrievalCall("knowledge_search", `{"query":"`+cue+`"}`); !handled {
			t.Fatalf("knowledge call %q was not handled", cue)
		}
		if knowledgeQuery != "api2" {
			t.Fatalf("knowledge query for %q=%q", cue, knowledgeQuery)
		}
	}
	focused := discoveryContentCallbacks("查询 api2服务器状态")
	focused.handler = &IMMessageHandler{
		semanticTrustedKnowledgeRead: func(_, query string) (string, error) {
			knowledgeQuery = query
			return "api2.example.test", nil
		},
	}
	focused.contentRetrievalMemoryDone = true
	if _, handled := focused.executeContentRetrievalCall("knowledge_search", `{"query":"api2"}`); !handled {
		t.Fatal("focused knowledge call was not handled")
	}
	if knowledgeQuery != "api2" {
		t.Fatalf("focused query=%q", knowledgeQuery)
	}
	if _, handled := focused.executeContentRetrievalCall("knowledge_search", `{"query":"api2服务器"}`); !handled {
		t.Fatal("wider extract was not handled")
	}
	if knowledgeQuery != "api2" {
		t.Fatalf("wider extract=%q", knowledgeQuery)
	}
}

func TestContentRetrievalTwoCitiesAreBothSearched(t *testing.T) {
	var got []string
	cb := discoveryContentCallbacks("查一下北京，上海的天气")
	cb.contentRetrievalMemoryDone = true
	cb.handler = &IMMessageHandler{
		semanticTrustedKnowledgeRead: func(_, query string) (string, error) {
			got = append(got, query)
			if query == "上海" {
				return "上海晴", nil
			}
			return "No matching knowledge found.", nil
		},
	}
	text, handled := cb.executeContentRetrievalCall("knowledge_search", `{"query":"天气"}`)
	if !handled || !cb.contentRetrievalKnowledgeDone || strings.Join(got, ",") != "北京,上海" || !strings.Contains(text, "上海晴") || strings.Contains(text, "No matching knowledge found.") {
		t.Fatalf("handled=%v done=%v queries=%v text=%q", handled, cb.contentRetrievalKnowledgeDone, got, text)
	}
}

func TestContentRetrievalConsultQueryUsesTheSubject(t *testing.T) {
	weather := "查一下北京天气"
	for _, query := range []string{"天气", "查一下", "一下", "下北", "北京天气", weather} {
		if got := contentRetrievalConsultQuery(weather, query); got != "北京" {
			t.Fatalf("weather query %q searched %q", query, got)
		}
	}
	if got := contentRetrievalConsultQuery(weather, "北京"); got != "北京" {
		t.Fatalf("weather subject=%q", got)
	}
	if got := contentRetrievalConsultQuery("查一下北京和上海的天气", "北京"); got != "北京" {
		t.Fatalf("one city=%q", got)
	}
	if got := contentRetrievalConsultQuery("查询 api2服务器状态", "查询 api2服务器状态"); got != "api2" {
		t.Fatalf("full status utterance=%q", got)
	}
	if got := contentRetrievalConsultQuery("ssh到那台主机", "主机"); got != "ssh到那台主机" {
		t.Fatalf("host cue query=%q", got)
	}
	if got := contentRetrievalConsultQuery("ssh到那台主机", "ssh到那台主机"); got != "ssh到那台主机" {
		t.Fatalf("host utterance=%q", got)
	}
	if got := contentRetrievalConsultQuery("查询状态", "状态"); got != "查询状态" {
		t.Fatalf("cue-only utterance=%q", got)
	}
	if got := contentRetrievalConsultQuery("查询 maclaw 状态", "状态"); got != "maclaw" {
		t.Fatalf("name query=%q", got)
	}
	both := "查询 api2 与 web1 的状态"
	if got := contentRetrievalConsultQuery(both, "状态"); got != both {
		t.Fatalf("two hosts were ANDed: %q", got)
	}
	if got := contentRetrievalConsultQuery(both, "web1"); got != "web1" {
		t.Fatalf("one of two hosts=%q", got)
	}
	if got := contentRetrievalConsultQuery("check the status of the backup", "status"); got != "backup" {
		t.Fatalf("english status query=%q", got)
	}
	for _, query := range []string{"of", "the", "of the", "the backup"} {
		if got := contentRetrievalConsultQuery("check the status of the backup", query); got != "backup" {
			t.Fatalf("english function word %q searched %q", query, got)
		}
	}
	if got := contentRetrievalConsultQuery("look up api2.maclaw.top status", "api2.maclaw.top"); got != "api2" {
		t.Fatalf("repeated hostname=%q", got)
	}
	commaCities := "查一下北京，上海的天气"
	if got := strings.Join(contentRetrievalConsultQueries(commaCities, "天气"), ","); got != "北京,上海" {
		t.Fatalf("two cities=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries(commaCities, commaCities), ","); got != "北京,上海" {
		t.Fatalf("original two-city sentence=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries(commaCities, "北京"), ","); got != "北京" {
		t.Fatalf("one city of two=%q", got)
	}
	twoNames := "check the status of api2 and web1"
	if got := strings.Join(contentRetrievalConsultQueries(twoNames, twoNames), ","); got != "api2,web1" {
		t.Fatalf("two identifiers=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries(twoNames, "web1"), ","); got != "web1" {
		t.Fatalf("one identifier=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries(both, both), ","); got != "api2,web1" {
		t.Fatalf("two host sentence=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries("查一下北京和上海的天气", "和上"), ","); got != "北京,上海" {
		t.Fatalf("interior slice=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries("查一下北京和上海的天气", "上海的"), ","); got != "上海" {
		t.Fatalf("particle glued to the city=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries("查一下北京天气怎么样", "天气"), ","); got != "北京" {
		t.Fatalf("question tail=%q", got)
	}
	if got := contentRetrievalConsultQuery("查一下北京天气怎么样", "怎么样"); got != "北京" {
		t.Fatalf("question word completed the step: %q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries("查一下北京天气怎么样", "怎么样"), ","); got != "北京" {
		t.Fatalf("question word as query=%q", got)
	}
	if got := strings.Join(contentRetrievalConsultQueries("ssh到那台主机", "主机"), ","); got != "ssh到那台主机" {
		t.Fatalf("host sentence=%q", got)
	}
	if got := contentRetrievalConsultQuery("look up api2.maclaw.top status", "status"); got != "api2" {
		t.Fatalf("domain label searched instead of the host id: %q", got)
	}
	for _, query := range []string{"状态", "查询 api2.maclaw.top 状态"} {
		if got := contentRetrievalConsultQuery("查询 api2.maclaw.top 状态", query); got != "api2" {
			t.Fatalf("chinese host query %q searched %q", query, got)
		}
	}
	if got := contentRetrievalConsultQuery("look up files.maclaw.top status", "status"); got != "files.maclaw.top" {
		t.Fatalf("letter host=%q", got)
	}
	if got := contentRetrievalConsultQuery("查询 192.168.0.1 状态", "状态"); got != "192.168.0.1" {
		t.Fatalf("address=%q", got)
	}
	twoDotted := "查询 api2.maclaw.top 与 web1.maclaw.top 的状态"
	if got := contentRetrievalConsultQuery(twoDotted, "状态"); got != twoDotted {
		t.Fatalf("two dotted hosts=%q", got)
	}
	ported := "查询 api2.maclaw.top:22 状态"
	for _, query := range []string{"状态", "22", "api2.maclaw.top:22", ported} {
		if got := contentRetrievalConsultQuery(ported, query); got != "api2" {
			t.Fatalf("ported host query %q searched %q", query, got)
		}
	}
	if got := contentRetrievalConsultQuery("look up api2.maclaw.top:22 status", "22"); got != "api2" {
		t.Fatalf("english port=%q", got)
	}
	address := "查询 192.168.0.1 状态"
	if got := contentRetrievalConsultQuery(address, "192"); got != "192.168.0.1" {
		t.Fatalf("octet=%q", got)
	}
	if got := contentRetrievalConsultQuery("查询 192.168.0.1:22 状态", "22"); got != "192.168.0.1" {
		t.Fatalf("address port=%q", got)
	}
	twoPorts := "查询 api2.maclaw.top:22 与 web1.maclaw.top:443 的状态"
	if got := contentRetrievalConsultQuery(twoPorts, "22"); got != twoPorts {
		t.Fatalf("two ported hosts=%q", got)
	}
}

func TestContentRetrievalOrderPromptAndTools(t *testing.T) {
	got := ensureContentRetrievalOrderPrompt("base", "查询 api2服务器状态", true, false)
	if !strings.Contains(got, contentRetrievalOrderMark) || !strings.Contains(got, "以知识库为准") || !strings.Contains(got, "memory_recall") || !strings.Contains(got, "宿主已经先查记忆") || !strings.Contains(got, "不要把检索写成正文") {
		t.Fatalf("prompt=%q", got)
	}
	if strings.Contains(got, "先调用 memory_recall") {
		t.Fatalf("lookup prompt still tells the model to emit the read: %q", got)
	}
	group := ensureContentRetrievalOrderPrompt("base", "查询 api2服务器状态", true, true)
	if group != "base" {
		t.Fatalf("group prompt=%q", group)
	}
	save := ensureContentRetrievalOrderPrompt("base", "把 api2服务器信息保存到知识库", true, false)
	if !strings.Contains(save, "不要先做记忆") || strings.Contains(save, "宿主已经先查记忆") {
		t.Fatalf("save prompt=%q", save)
	}
	groupSave := ensureContentRetrievalOrderPrompt("base", "把 api2服务器信息保存到知识库", true, true)
	if groupSave != "base" {
		t.Fatalf("group save prompt=%q", groupSave)
	}
	if again := ensureContentRetrievalOrderPrompt(got, "查询 api2服务器状态", true, false); again != got {
		t.Fatal("content retrieval prompt was appended twice")
	}
	if ensureContentRetrievalOrderPrompt("base", "查询 api2服务器状态", false, false) != "base" {
		t.Fatal("classified turns do not get the discovery sentence")
	}
	if ensureContentRetrievalOrderPrompt("base", "生成一张图片", true, false) != "base" {
		t.Fatal("picture turns do not get the discovery sentence")
	}
	if ensureContentRetrievalOrderPrompt("base", "查一下 https://example.com/a", true, true) != "base" {
		t.Fatal("a supplied URL does not get the discovery sentence")
	}

	tools := appendContentRetrievalTools("查询 api2服务器状态", nil)
	have := map[string]bool{}
	for _, def := range tools {
		have[extractToolName(def)] = true
	}
	if !have["memory_recall"] || !have["knowledge_search"] {
		t.Fatalf("tools=%v", have)
	}
	for _, def := range tools {
		fn, _ := def["function"].(map[string]interface{})
		desc, _ := fn["description"].(string)
		if strings.Contains(desc, "宿主已经") || strings.Contains(desc, "宿主在记忆之后") {
			t.Fatalf("tool description claims a host read: %s", desc)
		}
	}
	if again := appendContentRetrievalTools("查询 api2服务器状态", tools); len(again) != len(tools) {
		t.Fatalf("tools duplicated: %d", len(again))
	}
	if len(appendContentRetrievalTools("给张三发一封邮件", nil)) != 0 {
		t.Fatal("a non-lookup lists no retrieval tools")
	}
	if !strings.Contains(got, "保存新内容") || !strings.Contains(got, semanticToolsSearchName) {
		t.Fatal("the retrieval prompt does not offer the tool-driven write path")
	}
}

func TestGroupContentRetrievalListsRecallNotMemoryRecall(t *testing.T) {
	registry := NewToolRegistry()
	for _, name := range []string{"memory", "knowledge_search"} {
		if err := registry.Register(RegisteredTool{Name: name, Category: ToolCategoryBuiltin, Status: RegToolAvailable, Handler: func(map[string]interface{}) string { return "ok" }}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	h := &IMMessageHandler{registry: registry}
	wideMemory := map[string]interface{}{
		"type": "function",
		"function": map[string]interface{}{
			"name":        "memory",
			"description": "full memory",
			"parameters": map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"action":       map[string]interface{}{"type": "string"},
					"query":        map[string]interface{}{"type": "string"},
					"content":      map[string]interface{}{"type": "string"},
					"project_path": map[string]interface{}{"type": "string"},
				},
				"required": []string{"action"},
			},
		},
	}
	base := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": semanticToolsSearchName, "parameters": map[string]interface{}{"type": "object"}}},
		{"type": "function", "function": map[string]interface{}{"name": "memory_recall", "parameters": map[string]interface{}{"type": "object"}}},
		{"type": "function", "function": map[string]interface{}{"name": "craft_tool", "parameters": map[string]interface{}{"type": "object"}}},
		wideMemory,
		{"type": "function", "function": map[string]interface{}{"name": "knowledge_search", "parameters": map[string]interface{}{"type": "object"}}},
	}
	closed := applyContentRetrievalDiscoveryTools(h, "lansenger:group:tools", "查询 api2服务器状态", base, &lansengerGroupPermissionPolicy{})
	closedNames := extractToolNames(closed)
	if closedNames["memory_recall"] || closedNames["knowledge_search"] || !closedNames["memory"] || !closedNames[semanticToolsSearchName] || !closedNames["craft_tool"] {
		t.Fatalf("closed group tools=%v", closedNames)
	}
	assertLansengerGroupMemoryRecallSchema(t, closed)

	open := applyContentRetrievalDiscoveryTools(h, "lansenger:group:tools", "查询 api2服务器状态", base, &lansengerGroupPermissionPolicy{KnowledgeSourceIDs: []string{"approved"}})
	openNames := extractToolNames(open)
	if openNames["memory_recall"] || !openNames["knowledge_search"] || !openNames["memory"] || !openNames[semanticToolsSearchName] || !openNames["craft_tool"] {
		t.Fatalf("knowledge group tools=%v", openNames)
	}
	assertLansengerGroupMemoryRecallSchema(t, open)

	restored := applyContentRetrievalDiscoveryTools(h, "lansenger:group:tools", "查询 api2服务器状态", []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": semanticToolsSearchName}},
	}, &lansengerGroupPermissionPolicy{KnowledgeSourceIDs: []string{"approved"}})
	restoredNames := extractToolNames(restored)
	if restoredNames["memory_recall"] || !restoredNames["memory"] || !restoredNames["knowledge_search"] || !restoredNames[semanticToolsSearchName] {
		t.Fatalf("restored group tools=%v", restoredNames)
	}
	assertLansengerGroupMemoryRecallSchema(t, restored)

	mail := applyContentRetrievalDiscoveryTools(h, "lansenger:group:tools", "给张三发一封邮件", base, &lansengerGroupPermissionPolicy{})
	mailNames := extractToolNames(mail)
	if mailNames["memory_recall"] || mailNames["knowledge_search"] || !mailNames["memory"] || !mailNames[semanticToolsSearchName] || !mailNames["craft_tool"] {
		t.Fatalf("non-lookup group tools=%v", mailNames)
	}
	assertLansengerGroupMemoryRecallSchema(t, mail)
	desktop := applyContentRetrievalDiscoveryTools(nil, "desktop-user", "查询 api2服务器状态", nil, nil)
	desktopNames := extractToolNames(desktop)
	if !desktopNames["memory_recall"] || !desktopNames["knowledge_search"] || desktopNames["memory"] {
		t.Fatalf("desktop tools=%v", desktopNames)
	}
}

func TestGroupDiscoveryRetrievalSurvivesTheAuthorizer(t *testing.T) {
	var recalled []string
	registry := NewToolRegistry()
	if err := registry.Register(RegisteredTool{
		Name: "memory", Category: ToolCategoryBuiltin, Status: RegToolAvailable,
		Handler: func(args map[string]interface{}) string {
			recalled = append(recalled, fmt.Sprint(args["action"]))
			return "group memory recalled"
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(RegisteredTool{
		Name: "knowledge_search", Category: ToolCategoryBuiltin, Status: RegToolAvailable,
		Handler: func(map[string]interface{}) string { return "knowledge ran" },
	}); err != nil {
		t.Fatal(err)
	}
	owner := "lansenger:group:retrieval"
	h := &IMMessageHandler{registry: registry}
	ctx := NewLoopContext("lansenger-group", 1, nil)
	ctx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{}
	h.setSessionLoopCtx(owner, ctx)
	t.Cleanup(func() { h.setSessionLoopCtx(owner, nil) })

	cb := discoveryContentCallbacks("给张三发一封邮件")
	cb.userID = owner
	cb.handler = h
	cb.loopCtx = ctx
	defs := []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "memory"}},
		{"type": "function", "function": map[string]interface{}{"name": "memory_recall"}},
		{"type": "function", "function": map[string]interface{}{"name": "knowledge_search"}},
		{"type": "function", "function": map[string]interface{}{"name": semanticToolsSearchName}},
		{"type": "function", "function": map[string]interface{}{"name": "craft_tool"}},
	}
	filtered := agent.FilterToolDefinitionsByAuthorizer(cb, defs)
	names := extractToolNames(filtered)
	if !names["memory"] || names["memory_recall"] || names["knowledge_search"] || !names[semanticToolsSearchName] || !names["craft_tool"] {
		t.Fatalf("closed authorizer=%v", names)
	}
	cb.tools = filtered
	closedDir := discoveryDirectoryBody(cb)
	assertDirectoryCallsListedTool(t, closedDir, "memory")
	assertDirectoryStillPetitions(t, closedDir, "knowledge_search")
	assertDirectoryStillPetitions(t, closedDir, "bash")
	if row := discoveryDirectoryRow(closedDir, "memory_recall"); strings.Contains(row, "已在当前函数列表里") {
		t.Fatalf("closed recall row = %q", row)
	}
	if status := semanticToolsSearchStatus(cb, "memory"); status != "[已在当前工具面]" {
		t.Fatalf("memory status = %q", status)
	}
	if status := semanticToolsSearchStatus(cb, "knowledge_search"); status == "[已在当前工具面]" || !strings.Contains(status, "可请愿") {
		t.Fatalf("closed knowledge status = %q", status)
	}
	if status := semanticToolsSearchStatus(cb, "craft_tool"); status == "[已在当前工具面]" {
		t.Fatalf("craft_tool status = %q", status)
	}
	if !cb.discoverySearchNeedCallable("memory") || cb.discoverySearchNeedCallable("knowledge_search") || cb.discoverySearchNeedCallable("bash") || cb.discoverySearchNeedCallable("craft_tool") {
		t.Fatal("closed callable set does not match the function list")
	}
	memoryNotes, memoryAdmitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"memory"})
	if !memoryAdmitted || strings.Contains(memoryNotes, "未装载") || semanticGrantNamedForTest(cb, "memory") {
		t.Fatalf("memory search petitioned: admitted=%v notes=%q", memoryAdmitted, memoryNotes)
	}
	if allowed, reason := cb.IsToolCallAllowed("memory", `{"action":"recall","query":"邮件"}`); !allowed {
		t.Fatalf("memory call rejected: %s", reason)
	}
	if allowed, _ := cb.IsToolCallAllowed("memory_recall", `{"query":"邮件"}`); allowed {
		t.Fatal("memory_recall was admitted on a group discovery turn")
	}
	if got := cb.ExecuteTool("memory", `{"action":"save","query":"邮件"}`); !strings.Contains(got, "action=recall") || len(recalled) != 0 {
		t.Fatalf("save ran or missed the recall gate: %q recalled=%v", got, recalled)
	}
	if got := cb.ExecuteTool("memory", `{"action":"recall","query":"邮件"}`); got != "group memory recalled" || len(recalled) != 1 {
		t.Fatalf("recall=%q calls=%v", got, recalled)
	}
	if got := cb.executeSemanticToolCallWithEpoch("memory", `{"action":"recall","query":"邮件"}`, "call-1", "epoch"); got != "group memory recalled" {
		t.Fatalf("epoch recall=%q", got)
	}
	if got := cb.ExecuteTool("knowledge_search", `{"query":"邮件"}`); got == "knowledge ran" || cb.IsToolAllowed("knowledge_search") {
		t.Fatalf("closed knowledge=%q", got)
	}

	ctx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{KnowledgeSourceIDs: []string{"approved"}}
	if !cb.IsToolAllowed("knowledge_search") {
		t.Fatal("authorised knowledge_search was dropped")
	}
	open := agent.FilterToolDefinitionsByAuthorizer(cb, defs)
	if !extractToolNames(open)["knowledge_search"] || extractToolNames(open)["memory_recall"] {
		t.Fatalf("open authorizer=%v", extractToolNames(open))
	}
	cb.tools = open
	openDir := discoveryDirectoryBody(cb)
	assertDirectoryCallsListedTool(t, openDir, "memory")
	assertDirectoryCallsListedTool(t, openDir, "knowledge_search")
	assertDirectoryStillPetitions(t, openDir, "bash")
	if row := discoveryDirectoryRow(openDir, "memory_recall"); strings.Contains(row, "已在当前函数列表里") {
		t.Fatalf("open recall row = %q", row)
	}
	if status := semanticToolsSearchStatus(cb, "knowledge_search"); status != "[已在当前工具面]" {
		t.Fatalf("open knowledge status = %q", status)
	}
	if !cb.discoverySearchNeedCallable("knowledge_search") {
		t.Fatal("listed knowledge_search was still a petition")
	}
	unavailable := true
	cb.knowledgeUnavailable = &unavailable
	knowledgeNotes, knowledgeAdmitted, _, _ := cb.admitDiscoverySearchNeeds([]string{"knowledge_search"})
	cb.knowledgeUnavailable = nil
	if !knowledgeAdmitted || strings.Contains(knowledgeNotes, "未装载") || semanticGrantNamedForTest(cb, "knowledge_search") {
		t.Fatalf("knowledge search petitioned: admitted=%v notes=%q", knowledgeAdmitted, knowledgeNotes)
	}
	if cb.semanticSurface.grants == nil {
		cb.semanticSurface.grants = map[string]tool.InvocationGrant{}
	}
	cb.semanticSurface.grants["memory_recall"] = tool.InvocationGrant{Token: "recall-grant"}
	if status := semanticToolsSearchStatus(cb, "memory_recall"); status == "[已在当前工具面]" || cb.discoverySearchNeedCallable("memory_recall") {
		t.Fatalf("stripped recall stayed callable: status=%q", semanticToolsSearchStatus(cb, "memory_recall"))
	}
	if row := discoveryDirectoryRow(discoveryDirectoryBody(cb), "memory_recall"); strings.Contains(row, "已在当前函数列表里") {
		t.Fatalf("grant still claims recall is listed: %q", row)
	}
	delete(cb.semanticSurface.grants, "memory_recall")

	desktop := discoveryContentCallbacks("查询 api2服务器状态")
	desktop.tools = []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "memory_recall"}},
		{"type": "function", "function": map[string]interface{}{"name": "knowledge_search"}},
	}
	desktopDir := discoveryDirectoryBody(desktop)
	assertDirectoryStillPetitions(t, desktopDir, "memory")
	assertDirectoryStillPetitions(t, desktopDir, "knowledge_search")
	if semanticToolsSearchStatus(desktop, "knowledge_search") == "[已在当前工具面]" || desktop.discoverySearchNeedCallable("knowledge_search") || desktop.discoverySearchNeedCallable("memory") {
		t.Fatal("desktop discovery treated the group list as its own")
	}
	if !desktop.IsToolAllowed("memory_recall") || !desktop.contentRetrievalOwned() || desktop.groupDiscoveryRetrievalAllowed("memory") {
		t.Fatal("desktop ladder no longer owns memory_recall")
	}
	if _, _, _, ok := cb.RunContentRetrievalStep(); ok {
		t.Fatal("group discovery ran the desktop host read")
	}
}

func discoveryDirectoryBody(cb *sharedAgentLoopCallbacks) string {
	var b strings.Builder
	result := intent.ModelDiscoveryClassification()
	if cb != nil && cb.semanticSurface != nil && cb.semanticSurface.replan != nil {
		result = cb.semanticSurface.replan.Classification
	}
	writeSemanticTurnDirectory(&b, result, cb.semanticDirectoryExposure())
	return b.String()
}

func discoveryDirectoryRow(body, name string) string {
	prefix := "- " + name + " — "
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, prefix) {
			return line
		}
	}
	return ""
}

func assertDirectoryCallsListedTool(t *testing.T, body, name string) {
	t.Helper()
	row := discoveryDirectoryRow(body, name)
	if row == "" || !strings.Contains(row, "已在当前函数列表里") || strings.Contains(row, "可请愿") {
		t.Fatalf("%s directory row = %q", name, row)
	}
}

func assertDirectoryStillPetitions(t *testing.T, body, name string) {
	t.Helper()
	row := discoveryDirectoryRow(body, name)
	if row == "" || !strings.Contains(row, "可请愿，不在当前函数列表里") || strings.Contains(row, "已在当前函数列表里") {
		t.Fatalf("%s directory row = %q", name, row)
	}
}

func semanticGrantNamedForTest(cb *sharedAgentLoopCallbacks, name string) bool {
	return cb != nil && cb.semanticGrantNamed(name)
}

func TestGroupDiscoveryFloorDoesNotCloseTheSearchPage(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "查看服务器状态", discovery)
	cb.loopCtx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{KnowledgeSourceIDs: []string{"approved"}}
	cb.tools = []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "memory"}},
		{"type": "function", "function": map[string]interface{}{"name": "knowledge_search"}},
		{"type": "function", "function": map[string]interface{}{"name": semanticToolsSearchName}},
	}
	floor := []semanticToolsSearchEntry{
		{name: "memory", summary: "mem", capability: tool.CapabilityMemoryManageAgent},
		{name: "knowledge_search", summary: "kb", capability: tool.CapabilityKnowledgeReadLocal},
		{name: "web_search", summary: "web", capability: "information.search.web"},
	}
	floorStatus := func(name string) string {
		switch name {
		case "memory", "knowledge_search":
			return "[已在当前工具面]"
		default:
			return "[可请愿]"
		}
	}
	decision := semanticToolsSearchSurfaceDecision(cb, floor, floorStatus, false, true)
	floorLine := semanticToolsSearchFloorCallLine([]string{"knowledge_search", "memory"})
	if decision.listed || decision.closing != floorLine || !strings.Contains(decision.text, floorLine) || strings.Contains(decision.closing, "没有未列出的计划步骤") {
		t.Fatalf("uncalled group floor decision: %+v", decision)
	}
	named := semanticToolsSearchSurfaceDecision(cb, floor, floorStatus, false, false)
	if named.listed || named.text != "" || semanticToolsSearchClosingLine(named) != "" {
		t.Fatalf("a named search took the floor action: %+v", named)
	}
	cb.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查看服务器状态"},
		{Role: "tool", ToolName: "memory", Content: "recalled"},
	}
	partial := semanticToolsSearchSurfaceDecision(cb, floor, floorStatus, false, true)
	partialLine := semanticToolsSearchFloorCallLine([]string{"knowledge_search"})
	if partial.closing != partialLine || strings.Contains(partial.closing, "memory") {
		t.Fatalf("a half-run floor named the finished tool: %+v", partial)
	}
	cb.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查看服务器状态"},
		{Role: "tool", ToolName: "memory", Content: "recalled"},
		{Role: "tool", ToolName: "knowledge_search", Content: "none"},
	}
	done := semanticToolsSearchSurfaceDecision(cb, floor, floorStatus, false, true)
	if done.listed || done.text != "" || semanticToolsSearchClosingLine(done) != "" {
		t.Fatalf("a finished floor still decided the page: %+v", done)
	}
	cb.checkpointHistory = nil
	withGrant := semanticToolsSearchSurfaceDecision(cb, floor, func(name string) string {
		switch name {
		case "memory", "knowledge_search", "web_search":
			return "[已在当前工具面]"
		default:
			return "[可请愿]"
		}
	}, false, true)
	if !withGrant.listed || !strings.Contains(withGrant.text, "web_search") || strings.Contains(withGrant.text, "memory") || strings.Contains(withGrant.text, "knowledge_search") {
		t.Fatalf("a real grant was dropped with the floor: %+v", withGrant)
	}

	page := cb.runSemanticToolsSearch(`{"query":"查看服务器状态"}`)
	if !strings.HasSuffix(strings.TrimSpace(page), floorLine) || strings.Contains(page, "没有未列出的计划步骤") {
		t.Fatalf("directory page did not call the open floor:\n%s", page)
	}
	_, _, follow := turnDirectoryPlannedSurface(t, "查看服务器状态", discovery)
	follow.loopCtx.LansengerGroupPermissions = cb.loopCtx.LansengerGroupPermissions
	follow.tools = cb.tools
	if first := follow.runSemanticToolsSearch(`{"query":"查看服务器状态"}`); !strings.HasSuffix(strings.TrimSpace(first), floorLine) {
		t.Fatalf("follow browse did not call the open floor:\n%s", first)
	}
	follow.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查看服务器状态"},
		{Role: "tool", ToolName: "memory", Content: "recalled"},
	}
	half := follow.runSemanticToolsSearch(`{"query":"查看服务器状态"}`)
	halfLast := semanticToolsSearchLastLine(half)
	halfMemory := discoveryDirectoryRow(half, "memory")
	if half == semanticToolsSearchDirectedExhausted || halfLast != semanticToolsSearchFloorCallLine([]string{"knowledge_search"}) || !strings.Contains(halfMemory, "本轮已调用") {
		t.Fatalf("half-run browse last=%q row=%q\n%s", halfLast, halfMemory, half)
	}
	follow.checkpointHistory = append(follow.checkpointHistory, agent.ConversationEntry{Role: "tool", ToolName: "knowledge_search", Content: "none"})
	again := follow.runSemanticToolsSearch(`{"query":"查看服务器状态"}`)
	if again == semanticToolsSearchDirectedExhausted || !strings.HasSuffix(strings.TrimSpace(again), semanticToolsSearchDiscoveryLoadLine) || strings.Contains(semanticToolsSearchLastLine(again), semanticToolsSearchListedDirectivePrefix) {
		t.Fatalf("satisfied browse was closed as the old directive:\n%s", again)
	}
	repeated := follow.runSemanticToolsSearch(`{"query":"查看服务器状态"}`)
	if repeated != semanticToolsSearchDirectedExhausted {
		t.Fatalf("a repeated satisfied browse stayed open: %q", repeated)
	}
	_, _, calledFloor := turnDirectoryPlannedSurface(t, "查看服务器状态", discovery)
	calledFloor.loopCtx.LansengerGroupPermissions = cb.loopCtx.LansengerGroupPermissions
	calledFloor.tools = cb.tools
	calledFloor.checkpointHistory = []agent.ConversationEntry{
		{Role: "user", Content: "查看服务器状态"},
		{Role: "tool", ToolName: "memory", Content: "recalled"},
		{Role: "tool", ToolName: "knowledge_search", Content: "none"},
	}
	after := calledFloor.runSemanticToolsSearch(`{"query":"查看服务器状态"}`)
	if !strings.HasSuffix(strings.TrimSpace(after), semanticToolsSearchDiscoveryLoadLine) || strings.Contains(after, "没有未列出的计划步骤") || strings.Contains(semanticToolsSearchLastLine(after), semanticToolsSearchListedDirectivePrefix) {
		t.Fatalf("finished floor still closed the directory:\n%s", after)
	}
	memoryRow := discoveryDirectoryRow(page, "memory")
	bashRow := discoveryDirectoryRow(page, "bash")
	if !strings.Contains(memoryRow, "[已在当前工具面]") || strings.Contains(memoryRow, "可请愿") {
		t.Fatalf("memory search row = %q", memoryRow)
	}
	if !strings.Contains(bashRow, "[可请愿]") {
		t.Fatalf("bash search row = %q", bashRow)
	}
	called := cb.runSemanticToolsSearch(`{"query":"查看服务器状态","needs":["memory"]}`)
	last := semanticToolsSearchLastLine(called)
	if !strings.HasPrefix(last, semanticToolsSearchListedDirectivePrefix) || !strings.Contains(last, "memory") || strings.Contains(called, "未装载") || cb.semanticGrantNamed("memory") {
		t.Fatalf("memory search last=%q granted=%v\n%s", last, cb.semanticGrantNamed("memory"), called)
	}

	_, _, recallCB := turnDirectoryPlannedSurface(t, "查看服务器状态", discovery)
	recallCB.loopCtx.LansengerGroupPermissions = cb.loopCtx.LansengerGroupPermissions
	recallCB.tools = cb.tools
	recallPage := recallCB.runSemanticToolsSearch(`{"query":"查看服务器状态","needs":["memory_recall"]}`)
	recallLast := semanticToolsSearchLastLine(recallPage)
	if strings.HasPrefix(recallLast, semanticToolsSearchListedDirectivePrefix) || !strings.Contains(recallPage, "未装载") || !strings.Contains(recallPage, "memory_recall") || !strings.HasSuffix(strings.TrimSpace(recallPage), semanticToolsSearchDiscoveryLoadLine) {
		t.Fatalf("stripped recall search last=%q\n%s", recallLast, recallPage)
	}

	_, _, bashCB := turnDirectoryPlannedSurface(t, "查看服务器状态", discovery)
	bashCB.loopCtx.LansengerGroupPermissions = cb.loopCtx.LansengerGroupPermissions
	bashCB.tools = cb.tools
	bashPage := bashCB.runSemanticToolsSearch(`{"query":"查看服务器状态","needs":["bash"]}`)
	bashLast := semanticToolsSearchLastLine(bashPage)
	if strings.HasPrefix(bashLast, semanticToolsSearchListedDirectivePrefix) || !strings.Contains(bashPage, "未装载") || !strings.Contains(bashPage, "bash") || bashLast != semanticToolsSearchDiscoveryNextStep {
		t.Fatalf("bash petition last=%q\n%s", bashLast, bashPage)
	}
}

func TestContentRetrievalHostRunsTheReadsBeforeTheModel(t *testing.T) {
	var memoryQueries, knowledgeQueries []string
	h := &IMMessageHandler{}
	h.semanticTrustedMemoryRecall = func(_, query string) (string, error) {
		memoryQueries = append(memoryQueries, query)
		return "memory says old host", nil
	}
	h.semanticTrustedKnowledgeRead = func(_, query string) (string, error) {
		knowledgeQueries = append(knowledgeQueries, query)
		return "knowledge says api2.example.test", nil
	}
	cb := discoveryContentCallbacks("查询 api2服务器状态")
	cb.handler = h

	name, args, result, ok := cb.RunContentRetrievalStep()
	if !ok || name != "memory_recall" || !strings.Contains(args, "查询 api2服务器状态") || !strings.Contains(result, "old host") || !strings.Contains(result, "记忆这一步已经完成") || strings.Contains(result, "下一步调用") || strings.Contains(result, "knowledge_search") || !cb.contentRetrievalMemoryDone || !cb.contentRetrievalHostMemoryRan {
		t.Fatalf("memory step name=%s ok=%v done=%v args=%s result=%q", name, ok, cb.contentRetrievalMemoryDone, args, result)
	}
	if strings.Join(memoryQueries, ",") != "api2" {
		t.Fatalf("memory searched %v", memoryQueries)
	}
	name, _, result, ok = cb.RunContentRetrievalStep()
	if !ok || name != "knowledge_search" || !strings.Contains(result, "api2.example.test") || !cb.contentRetrievalKnowledgeDone || !cb.contentRetrievalHostKnowledgeRan {
		t.Fatalf("knowledge step name=%s ok=%v done=%v result=%q", name, ok, cb.contentRetrievalKnowledgeDone, result)
	}
	if strings.Join(knowledgeQueries, ",") != "api2" {
		t.Fatalf("knowledge searched %v", knowledgeQueries)
	}
	if _, _, _, ok = cb.RunContentRetrievalStep(); ok {
		t.Fatal("a finished ladder ran another host read")
	}
	if handled, _, _ := cb.contentRetrievalGate("ssh"); handled {
		t.Fatal("ssh stayed behind the ladder after both host reads")
	}

	if _, _, _, ok = discoveryContentCallbacks("生成一张图片").RunContentRetrievalStep(); ok {
		t.Fatal("picture creation ran a host read")
	}
	group := discoveryContentCallbacks("查询 api2服务器状态")
	group.loopCtx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{}
	group.handler = h
	if _, _, _, ok = group.RunContentRetrievalStep(); ok {
		t.Fatal("a group turn ran a host read")
	}
	saveTurn := discoveryContentCallbacks("把 api2服务器信息保存到知识库")
	saveTurn.handler = h
	if _, _, _, ok = saveTurn.RunContentRetrievalStep(); ok || len(memoryQueries) != 1 {
		t.Fatal("a save request ran a host read")
	}

	failed := discoveryContentCallbacks("查询 api2服务器状态")
	knowledgeCalls := 0
	failed.handler = &IMMessageHandler{
		semanticTrustedMemoryRecall: func(string, string) (string, error) {
			return "memory card", nil
		},
		semanticTrustedKnowledgeRead: func(string, string) (string, error) {
			knowledgeCalls++
			return "", errors.New("database is locked")
		},
	}
	if _, _, _, ok = failed.RunContentRetrievalStep(); !ok || !failed.contentRetrievalMemoryDone {
		t.Fatal("memory did not complete before the knowledge error")
	}
	_, _, knowledgeResult, ok := failed.RunContentRetrievalStep()
	if !ok || failed.contentRetrievalKnowledgeDone || !strings.Contains(knowledgeResult, "database is locked") || !strings.HasPrefix(strings.TrimSpace(knowledgeResult), "[system rejected]") {
		t.Fatalf("knowledge error ok=%v done=%v result=%q", ok, failed.contentRetrievalKnowledgeDone, knowledgeResult)
	}
	if _, _, _, ok = failed.RunContentRetrievalStep(); ok || knowledgeCalls != 1 {
		t.Fatalf("failed knowledge was retried by the host: ok=%v calls=%d", ok, knowledgeCalls)
	}
	if handled, allowed, _ := failed.contentRetrievalGate("ssh"); !handled || allowed {
		t.Fatal("a failed host knowledge read opened ssh")
	}
}

func TestContentRetrievalMemoryEmptyMarker(t *testing.T) {
	cb := discoveryContentCallbacks("北京天气")
	cb.handler = &IMMessageHandler{
		semanticTrustedMemoryRecall: func(string, string) (string, error) {
			return "No relevant memories found.", nil
		},
	}
	text, handled := cb.executeContentRetrievalCall("memory_recall", `{"query":"北京天气"}`)
	if !handled || !cb.contentRetrievalMemoryDone || !cb.contentRetrievalMemoryEmpty {
		t.Fatalf("handled=%v done=%v empty=%v text=%q", handled, cb.contentRetrievalMemoryDone, cb.contentRetrievalMemoryEmpty, text)
	}
	if !strings.Contains(text, "No relevant memories found.") || !strings.Contains(text, "记忆这一步已经完成") {
		t.Fatalf("text=%q", text)
	}
}

func emptyWeatherPDFCallbacks() *sharedAgentLoopCallbacks {
	cb := discoveryContentCallbacks("北京天气，生成pdf")
	cb.contentRetrievalMemoryDone = true
	cb.contentRetrievalKnowledgeDone = true
	cb.contentRetrievalKnowledgeEmpty = true
	return cb
}

func contentRetrievalFinishedHistory(user, knowledgeBody string) []agent.ConversationEntry {
	return []agent.ConversationEntry{
		{Role: "user", Content: user},
		{Role: "tool", ToolName: "memory_recall", Content: "No relevant memories found." + contentRetrievalMemoryFooter},
		{Role: "tool", ToolName: "knowledge_search", Content: knowledgeBody + contentRetrievalKnowledgeFooter},
	}
}

func TestContentRetrievalRoutedWorkOwesWebThenPDF(t *testing.T) {
	cb := emptyWeatherPDFCallbacks()
	if cb.ContentRetrievalStopNudge() != "" {
		t.Fatal("a finished ladder still nudged")
	}
	cb.OnToolExecuted("memory_recall", `{}`, "No relevant memories found.", true)
	cb.OnToolExecuted("knowledge_search", `{}`, "No matching knowledge found.", true)
	if cb.contentRetrievalWebSearchTried || cb.contentRetrievalPDFTried {
		t.Fatal("library calls counted as the network or the PDF")
	}
	for i := 0; i < 2; i++ {
		nudge := cb.RoutedWorkStopNudge()
		if !strings.Contains(nudge, "tools_search") || !strings.Contains(nudge, `["web_search"]`) || strings.Contains(nudge, "请直接调用 web_search") {
			t.Fatalf("web nudge %d=%q", i, nudge)
		}
	}
	if cb.RoutedWorkStopNudge() != "" {
		t.Fatal("web was nudged a third time")
	}
	unresolved := cb.UnresolvedRoutedWork()
	if !strings.Contains(unresolved, "还没有调用 web_search") || !strings.Contains(unresolved, "PDF 也还没有生成。") {
		t.Fatalf("unresolved=%q", unresolved)
	}

	early := emptyWeatherPDFCallbacks()
	if early.UnresolvedRoutedWork() != "" {
		t.Fatalf("unresolved before reminders: %q", early.UnresolvedRoutedWork())
	}

	listed := emptyWeatherPDFCallbacks()
	listed.tools = []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "web_search"}},
	}
	if got := listed.RoutedWorkStopNudge(); got != "[系统] 当前事实还没有检索到。请直接调用 web_search，不要只说明将要查询。" {
		t.Fatalf("listed web nudge=%q", got)
	}
	granted := emptyWeatherPDFCallbacks()
	granted.semanticSurface.grants = map[string]tool.InvocationGrant{"web_search": {}}
	if got := granted.RoutedWorkStopNudge(); got != "[系统] 当前事实还没有检索到。请直接调用 web_search，不要只说明将要查询。" {
		t.Fatalf("granted web nudge=%q", got)
	}

	afterWeb := emptyWeatherPDFCallbacks()
	afterWeb.OnToolExecuted("web_search", `{"query":"北京天气"}`, "search failed", false)
	for i := 0; i < 2; i++ {
		nudge := afterWeb.RoutedWorkStopNudge()
		if !strings.Contains(nudge, "tools_search") || !strings.Contains(nudge, `["generate_pdf"]`) || strings.Contains(nudge, "请直接调用 generate_pdf") {
			t.Fatalf("pdf nudge %d=%q", i, nudge)
		}
	}
	if afterWeb.RoutedWorkStopNudge() != "" {
		t.Fatal("generate_pdf was nudged a third time")
	}
	if got := afterWeb.UnresolvedRoutedWork(); got != "这一步没有调用 generate_pdf，文件还没有生成。" {
		t.Fatalf("pdf unresolved=%q", got)
	}

	listedPDF := emptyWeatherPDFCallbacks()
	listedPDF.OnToolExecuted("web_search", `{}`, "北京今天晴", true)
	listedPDF.tools = []map[string]interface{}{
		{"type": "function", "function": map[string]interface{}{"name": "generate_pdf"}},
	}
	if got := listedPDF.RoutedWorkStopNudge(); got != "[系统] 请直接调用 generate_pdf，传入完整 Markdown。不要只说明将要生成 PDF。" {
		t.Fatalf("listed pdf nudge=%q", got)
	}

	noPDF := discoveryContentCallbacks("北京天气")
	noPDF.contentRetrievalMemoryDone = true
	noPDF.contentRetrievalKnowledgeDone = true
	noPDF.contentRetrievalKnowledgeEmpty = true
	noPDF.OnToolExecuted("web_search", `{}`, "search failed", false)
	if noPDF.RoutedWorkStopNudge() != "" || noPDF.UnresolvedRoutedWork() != "" {
		t.Fatal("a failed search with no PDF debt still stopped the turn")
	}
}

func TestContentRetrievalRoutedWorkSkipsStoredCueAndBareDone(t *testing.T) {
	stored := discoveryContentCallbacks("查询 api2服务器状态")
	stored.contentRetrievalMemoryDone = true
	stored.contentRetrievalKnowledgeDone = true
	stored.contentRetrievalKnowledgeEmpty = true
	if stored.RoutedWorkStopNudge() != "" || stored.UnresolvedRoutedWork() != "" {
		t.Fatal("a stored-cue empty lookup was forced onto the web")
	}
	storedPDF := discoveryContentCallbacks("查询 api2服务器状态，生成pdf")
	storedPDF.contentRetrievalMemoryDone = true
	storedPDF.contentRetrievalKnowledgeDone = true
	storedPDF.contentRetrievalKnowledgeEmpty = true
	if storedPDF.RoutedWorkStopNudge() != "" || storedPDF.UnresolvedRoutedWork() != "" {
		t.Fatal("a stored-cue empty lookup owed a PDF")
	}

	bare := discoveryContentCallbacks("北京天气，生成pdf")
	bare.contentRetrievalMemoryDone = true
	bare.contentRetrievalKnowledgeDone = true
	if bare.ContentRetrievalStopNudge() != "" {
		t.Fatal("a finished ladder still nudged")
	}
	if bare.RoutedWorkStopNudge() != "" || bare.UnresolvedRoutedWork() != "" {
		t.Fatal("a done flag with no empty marker and no facts owed the network")
	}

	open := discoveryContentCallbacks("北京天气，生成pdf")
	open.contentRetrievalMemoryDone = true
	if open.RoutedWorkStopNudge() != "" || open.UnresolvedRoutedWork() != "" {
		t.Fatal("knowledge that has not finished owed the network")
	}

	plain := &sharedAgentLoopCallbacks{}
	if plain.RoutedWorkStopNudge() != "" || plain.UnresolvedRoutedWork() != "" {
		t.Fatal("a turn that is not discovery owed a retrieval")
	}
	group := discoveryContentCallbacks("北京天气，生成pdf")
	group.loopCtx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{}
	group.contentRetrievalMemoryDone = true
	group.contentRetrievalKnowledgeDone = true
	group.contentRetrievalKnowledgeEmpty = true
	if group.RoutedWorkStopNudge() != "" || group.UnresolvedRoutedWork() != "" {
		t.Fatal("a group turn owed the desktop retrieval")
	}
}

func TestContentRetrievalRoutedWorkHistoryAndFacts(t *testing.T) {
	rebuilt := discoveryContentCallbacks("北京天气，生成pdf")
	rebuilt.checkpointHistory = contentRetrievalFinishedHistory("北京天气，生成pdf", "No matching knowledge found.")
	nudge := rebuilt.RoutedWorkStopNudge()
	if !strings.Contains(nudge, `["web_search"]`) {
		t.Fatalf("rebuilt empty knowledge nudge=%q", nudge)
	}

	real := discoveryContentCallbacks("北京天气，生成pdf")
	real.contentRetrievalKnowledgeEmpty = true
	real.checkpointHistory = contentRetrievalFinishedHistory("北京天气，生成pdf", "北京今天晴，18度。")
	nudge = real.RoutedWorkStopNudge()
	if !strings.Contains(nudge, `["generate_pdf"]`) || strings.Contains(nudge, "还没有检索到") {
		t.Fatalf("real knowledge was sent to the web: %q", nudge)
	}

	live := discoveryContentCallbacks("北京天气，生成pdf")
	live.contentRetrievalMemoryDone = true
	live.handler = &IMMessageHandler{
		semanticTrustedKnowledgeRead: func(string, string) (string, error) {
			return "北京今天晴，18度。", nil
		},
	}
	if _, handled := live.executeContentRetrievalCall("knowledge_search", `{"query":"北京天气"}`); !handled || !live.contentRetrievalKnowledgeFacts || live.contentRetrievalKnowledgeEmpty {
		t.Fatalf("facts=%v empty=%v", live.contentRetrievalKnowledgeFacts, live.contentRetrievalKnowledgeEmpty)
	}
	nudge = live.RoutedWorkStopNudge()
	if !strings.Contains(nudge, `["generate_pdf"]`) || strings.Contains(nudge, "还没有检索到") {
		t.Fatalf("live facts nudge=%q", nudge)
	}

	storedFacts := discoveryContentCallbacks("查询 api2服务器状态，生成pdf")
	storedFacts.contentRetrievalMemoryDone = true
	storedFacts.contentRetrievalKnowledgeDone = true
	storedFacts.contentRetrievalKnowledgeFacts = true
	nudge = storedFacts.RoutedWorkStopNudge()
	if !strings.Contains(nudge, `["generate_pdf"]`) || strings.Contains(nudge, "web_search") {
		t.Fatalf("stored cue with facts nudge=%q", nudge)
	}
}
