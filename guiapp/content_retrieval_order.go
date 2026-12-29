package guiapp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/bm25"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

// Content retrieval on a desktop model-discovery turn is a fixed ladder:
// memory, then the knowledge base, then the network. A contradiction
// between the first two uses the knowledge base. The host runs those two
// reads, and when both missed and the lookup is not a stored cue it runs
// the public web search the same way. A prose copy of the call is not how
// the step runs. A Lansenger group is outside this ladder.

const contentRetrievalOrderMark = "【内容检索】"

const contentRetrievalOrderPrompt = "\n【内容检索】查找已有事实时，宿主已经先查记忆，再查知识库，前两步没有所需事实时也已代查公开网络搜索，结果都在前面的工具返回里（前面实际完成了哪几步就用哪几步）。用这些结果作答。不要把检索写成正文。记忆与知识库不一致时，以知识库为准，不要问用户选哪一份。不要重复调用已经完成的检索步骤。前面的结果不足以回答、需要读取网页正文时：若 web_fetch 在当前函数列表里可直接调用；若不在函数列表里，先用 tools_search 把 web_fetch 放进 needs 加载到下一请求再抓取相关页面，不要直接调用不在函数列表里的工具。不要用 craft_tool、本机文件或 ssh 代替这些检索。若某次返回写明这一步没有完成，再用 memory_recall 或 knowledge_search 重试那一步。如果目标是保存新内容，不要先做这些检索：调用 tools_search，在 needs 中只写要使用的知识库写入工具名，加载后直接保存。\n"

const contentRetrievalSavePrompt = "\n【内容检索】目标是保存新内容，不要先做记忆和知识库检索。调用 tools_search，在 needs 中只写要使用的知识库写入工具名，加载后直接保存。用户给出的 URL 需要抓取时：web_fetch 在当前函数列表里就直接调用，不在列表里就先放进 tools_search 的 needs 加载。\n"

const contentRetrievalNeedMemory = "内容检索先调用 memory_recall，query 用用户的原话。顺序是先记忆，再知识库，后网络。记忆与知识库不一致时，以知识库为准。不要用 craft_tool、本机文件、ssh 或网络代替。"

const contentRetrievalNeedKnowledge = "记忆已经查过。先调用 knowledge_search，query 用用户的原话。与记忆不一致时以知识库为准，不要问用户选哪一份。"

// contentRetrievalMemoryFooter marks a finished memory read. The host runs
// the knowledge read in the same request, so this result does not order
// another call and does not keep ssh or the network closed.
const contentRetrievalMemoryFooter = "\n记忆这一步已经完成。与记忆不一致时以知识库为准，不要问用户选哪一份。"

// contentRetrievalMemoryFooterLegacy is the order stored on a finished
// memory read before the host owned that next step. Those checkpoint rows
// still count. New results do not repeat the order.
const contentRetrievalMemoryFooterLegacy = "\n下一步调用 knowledge_search，query 用用户的原话。与记忆不一致时以知识库为准，不要问用户选哪一份。这次知识库检索完成前，不要用网络、craft_tool、本机文件或 ssh。"

const contentRetrievalKnowledgeFooter = "\n若与记忆不一致，以本条知识库结果为准，不要问用户选哪一份。两边都没有所需事实时，再用网络。"

func contentRetrievalUtterance(text string) bool {
	text = strings.TrimSpace(text)
	// A URL the user already named is fetched by web_fetch
	// (discoverySuppliedURLFetchPending). It is not a stored-fact lookup.
	if text == "" || discoveryPictureCreationUtterance(text) || contentRetrievalSuppliedURL(text) {
		return false
	}
	return contentRetrievalLookupVerb(text) || contentRetrievalStoredCue(text)
}

// Phrases that arm the ladder. A query made only of these is the gate talking
// to itself, not the subject the user asked about.
var contentRetrievalLookupPhrases = []string{
	"查一下", "是什么", "什么是",
	"查询", "查查", "查找", "检索", "状态", "天气",
	"look up", "status",
}

var contentRetrievalStoredPhrases = []string{
	"服务器", "主机", "ssh",
}

func contentRetrievalLookupVerb(text string) bool {
	for _, cue := range contentRetrievalLookupPhrases {
		if contentRetrievalContainsFold(text, cue) {
			return true
		}
	}
	return false
}

func contentRetrievalStoredCue(text string) bool {
	for _, cue := range contentRetrievalStoredPhrases {
		if contentRetrievalContainsFold(text, cue) {
			return true
		}
	}
	return false
}

func contentRetrievalSuppliedURL(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "https://") || strings.Contains(lower, "http://")
}

func contentRetrievalActive(surface *semanticCallSurface, userText string) bool {
	return surface != nil && surface.replan != nil && intent.ClassificationIsModelDiscovery(surface.replan.Classification) && contentRetrievalUtterance(userText)
}

func contentRetrievalKnowledgeWriteTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "knowledge_save_text", "knowledge_save_url", "knowledge_save_urls", "knowledge_import_directory", "knowledge_import_files", "knowledge_import_snapshot", semanticTrustedKnowledgeIngestAdapter:
		return true
	default:
		return false
	}
}

func contentRetrievalExempt(name string) bool {
	switch strings.TrimSpace(name) {
	case chatTaskToolSteer, chatTaskToolStop, chatTaskToolRequestInput, "current_datetime",
		"data_ontology_check_answerable", "data_ontology_ask":
		return true
	default:
		return contentRetrievalKnowledgeWriteTool(name)
	}
}

func contentRetrievalKind(name string) string {
	switch strings.TrimSpace(name) {
	case "memory_recall", "memory":
		return "memory"
	case "knowledge_search":
		return "knowledge"
	default:
		return ""
	}
}

// contentRetrievalOwned is the desktop discovery ladder. A group policy has
// its own allow list; running the reads here would skip that check, and
// waiting on a forbidden read would close every other tool.
func (c *sharedAgentLoopCallbacks) contentRetrievalOwned() bool {
	if c == nil || (c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil) {
		return false
	}
	return contentRetrievalActive(c.semanticSurface, c.userText)
}

// contentRetrievalGate reports whether this discovery content turn still owns
// the call. handled is false once memory and knowledge have both run, so the
// ordinary grant rules decide ssh and the network. reason is empty when the
// call may run.
func (c *sharedAgentLoopCallbacks) contentRetrievalGate(name string) (handled bool, allowed bool, reason string) {
	// tools_search is decided from its arguments. IsToolAllowed runs first and
	// only sees the name, so blocking it here removes the tool and the
	// knowledge-write load never reaches IsToolCallAllowed.
	if strings.TrimSpace(name) == semanticToolsSearchName {
		return false, false, ""
	}
	return c.contentRetrievalGateStep(name)
}

func (c *sharedAgentLoopCallbacks) contentRetrievalGateStep(name string) (handled bool, allowed bool, reason string) {
	if !c.contentRetrievalOwned() || contentRetrievalExempt(name) {
		return false, false, ""
	}
	memory, knowledge := c.contentRetrievalProgress()
	switch contentRetrievalKind(name) {
	case "memory":
		return true, true, ""
	case "knowledge":
		if !memory {
			return true, false, contentRetrievalNeedMemory
		}
		return true, true, ""
	default:
		if !memory {
			return true, false, contentRetrievalNeedMemory
		}
		if !knowledge {
			return true, false, contentRetrievalNeedKnowledge
		}
		return false, false, ""
	}
}

// contentRetrievalGateCall lets discovery load exactly one knowledge-write
// tool without interpreting the user's language. Other capability loads stay
// behind the reads, including a write name batched with a network tool.
func (c *sharedAgentLoopCallbacks) contentRetrievalGateCall(name, argsJSON string) (handled bool, allowed bool, reason string) {
	if strings.TrimSpace(name) == semanticToolsSearchName {
		if contentRetrievalKnowledgeWriteDiscovery(argsJSON) {
			return false, false, ""
		}
		return c.contentRetrievalGateStep(name)
	}
	return c.contentRetrievalGateStep(name)
}

func contentRetrievalKnowledgeWriteDiscovery(argsJSON string) bool {
	var args map[string]interface{}
	if json.Unmarshal([]byte(argsJSON), &args) != nil || args == nil {
		return false
	}
	needs, err := parseExactSearchNeeds(args["needs"])
	if err != nil || len(needs) != 1 {
		return false
	}
	for need := range needs {
		name := strings.TrimSpace(string(need))
		if !contentRetrievalKnowledgeWriteTool(name) {
			return false
		}
		_, petitionable := semanticPetitionableCapabilities[name]
		return petitionable
	}
	return false
}

func (c *sharedAgentLoopCallbacks) contentRetrievalProgress() (memory bool, knowledge bool) {
	if c == nil {
		return false, false
	}
	memory = c.contentRetrievalMemoryDone
	knowledge = c.contentRetrievalKnowledgeDone
	for _, entry := range c.contentRetrievalTurnTools() {
		text := conversationEntryText(entry.Content)
		switch strings.TrimSpace(entry.ToolName) {
		case "memory", "memory_recall":
			if contentRetrievalMemoryMarked(text) {
				memory = true
			}
		case "knowledge_search":
			if strings.Contains(text, contentRetrievalKnowledgeFooter) {
				knowledge = true
			}
		}
	}
	return memory, knowledge
}

func contentRetrievalMemoryMarked(text string) bool {
	return strings.Contains(text, contentRetrievalMemoryFooter) || strings.Contains(text, contentRetrievalMemoryFooterLegacy)
}

// contentRetrievalTurnTools is this turn's tool rows. Checkpoint history also
// holds earlier turns, and a tool name alone is not a consultation: an empty
// query is rejected without the footer the completed call appends.
func (c *sharedAgentLoopCallbacks) contentRetrievalTurnTools() []agent.ConversationEntry {
	if c == nil || len(c.checkpointHistory) == 0 {
		return nil
	}
	start := 0
	for i := len(c.checkpointHistory) - 1; i >= 0; i-- {
		entry := c.checkpointHistory[i]
		if strings.EqualFold(strings.TrimSpace(entry.Role), "user") && !entry.HostContinuation {
			start = i + 1
			break
		}
	}
	out := make([]agent.ConversationEntry, 0)
	for _, entry := range c.checkpointHistory[start:] {
		if strings.EqualFold(strings.TrimSpace(entry.Role), "tool") {
			out = append(out, entry)
		}
	}
	return out
}

func appendContentRetrievalTools(userText string, tools []map[string]interface{}) []map[string]interface{} {
	if !contentRetrievalUtterance(userText) {
		return tools
	}
	return appendUniqueToolDefs(tools, contentRetrievalToolDefs())
}

// applyContentRetrievalDiscoveryTools is the lookup list for one discovery
// request. A desktop lookup adds memory_recall and knowledge_search. A group
// discovery request lists memory, narrowed to recall, and knowledge_search
// when sources are configured. The group allow list rejects memory_recall.
// The rest of the discovery list stays. Filtering that whole list here would
// hide tools_search and craft_tool before a petition. Listing the group
// names is not enough: they are not semantic grants, so the authorizer and
// the executor admit them through groupDiscoveryRetrievalAllowed.
func applyContentRetrievalDiscoveryTools(h *IMMessageHandler, userID, userText string, tools []map[string]interface{}, group *lansengerGroupPermissionPolicy) []map[string]interface{} {
	if group == nil {
		return appendContentRetrievalTools(userText, tools)
	}
	tools = h.ensureLansengerGroupMemoryRecallTool(userID, tools)
	if group.allowsKnowledge() {
		tools = h.ensureLansengerGroupKnowledgeSearchTool(userID, tools)
	}
	return restrictGroupContentRetrievalTools(tools, group.allowsKnowledge())
}

// groupDiscoveryRetrievalAllowed is a retrieval name a group discovery turn
// may call. The desktop ladder does not own the turn, and these names are
// not semantic grants. memory_recall stays closed. Execution still checks
// action=recall and the configured knowledge sources.
func (c *sharedAgentLoopCallbacks) groupDiscoveryRetrievalAllowed(name string) bool {
	if c == nil || c.loopCtx == nil || c.loopCtx.LansengerGroupPermissions == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return false
	}
	switch strings.TrimSpace(name) {
	case "memory", "knowledge_search":
		return c.loopCtx.LansengerGroupPermissions.allowsTool(name)
	default:
		return false
	}
}

// groupDiscoveryRetrievalListed is a group retrieval name this request
// actually sends. The directory and tools_search otherwise describe it as a
// petition, and a search then asks for memory.manage, which the group denies.
func (c *sharedAgentLoopCallbacks) groupDiscoveryRetrievalListed(name string) bool {
	if !c.groupDiscoveryRetrievalAllowed(name) {
		return false
	}
	return semanticVisibleToolNames(c.tools)[strings.TrimSpace(name)]
}

// groupDiscoveryRetrievalSatisfied is a listed group retrieval this turn
// already executed. A later directory read must not keep ordering that call:
// the page action is then whatever else the search can still load.
func (c *sharedAgentLoopCallbacks) groupDiscoveryRetrievalSatisfied(name string) bool {
	if !c.groupDiscoveryRetrievalListed(name) {
		return false
	}
	name = strings.TrimSpace(name)
	for _, entry := range c.contentRetrievalTurnTools() {
		if strings.TrimSpace(entry.ToolName) == name {
			return true
		}
	}
	return false
}

// groupDiscoveryRecallStripped is memory_recall after the group list removed
// it. A semantic grant of that name is not on this request.
func (c *sharedAgentLoopCallbacks) groupDiscoveryRecallStripped(name string) bool {
	if c == nil || c.loopCtx == nil || c.loopCtx.LansengerGroupPermissions == nil || !semanticSurfaceIsModelDiscovery(c.semanticSurface) {
		return false
	}
	if strings.TrimSpace(name) != "memory_recall" {
		return false
	}
	return !semanticVisibleToolNames(c.tools)["memory_recall"]
}

// executeGroupDiscoveryRetrieval runs the group retrieval tool through the
// legacy handler. That handler applies the group allow list, the recall-only
// memory contract, and the knowledge source scope. The desktop host read
// does not.
func (c *sharedAgentLoopCallbacks) executeGroupDiscoveryRetrieval(name, argsJSON string) (string, bool) {
	if !c.groupDiscoveryRetrievalAllowed(name) {
		return "", false
	}
	return c.executeToolWithoutSemanticSurface(name, argsJSON), true
}

// restrictGroupContentRetrievalTools drops names the group allow list rejects
// and narrows memory to recall. Other discovery names are left in place.
func restrictGroupContentRetrievalTools(tools []map[string]interface{}, knowledge bool) []map[string]interface{} {
	out := make([]map[string]interface{}, 0, len(tools))
	for _, def := range tools {
		switch extractToolName(def) {
		case "memory_recall":
			continue
		case "memory":
			out = append(out, lansengerGroupMemoryRecallToolDefinition(def))
		case "knowledge_search":
			if knowledge {
				out = append(out, def)
			}
		default:
			out = append(out, def)
		}
	}
	return out
}

func contentRetrievalToolDefs() []map[string]interface{} {
	query := map[string]interface{}{
		"type":        "string",
		"description": "用户的原话，或从中抽出的检索词。",
	}
	schema := func() map[string]interface{} {
		return map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": query,
			},
			"required":             []string{"query"},
			"additionalProperties": false,
		}
	}
	return []map[string]interface{}{
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "memory_recall",
				"description": "只读。查询已保存的记忆。本轮已经有这条工具返回时直接使用；没有返回，或返回写明没有完成时再调用。query 用用户的原话。",
				"parameters":  schema(),
			},
		},
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "knowledge_search",
				"description": "只读。在记忆之后查询知识库。与记忆不一致时以这里为准。本轮已经有这条工具返回时直接使用；没有返回，或返回写明没有完成时再调用。",
				"parameters":  schema(),
			},
		},
	}
}

// ensureContentRetrievalOrderPrompt appends the desktop lookup contract.
// A group turn is left unchanged: telling it to call memory_recall or
// tools_search names tools the group allow list rejects. The group priority
// prompt and the recall-only memory tool are that turn's lookup surface.
func ensureContentRetrievalOrderPrompt(prompt, userText string, discovery, group bool) string {
	if group || !discovery || !contentRetrievalUtterance(userText) || strings.Contains(prompt, contentRetrievalOrderMark) {
		return prompt
	}
	if intent.ExplicitCapabilityRequestTrigger(userText) {
		return prompt + contentRetrievalSavePrompt
	}
	return prompt + contentRetrievalOrderPrompt
}

// contentRetrievalHostArgs is the user's own words. The read narrows that
// text to the subject. The recorded call keeps the original sentence.
func contentRetrievalHostArgs(userText string) string {
	raw, err := json.Marshal(map[string]string{"query": strings.TrimSpace(userText)})
	if err != nil {
		return `{"query":""}`
	}
	return string(raw)
}

// RunContentRetrievalStep implements agent.ContentRetrievalHostRunner.
// One call is one read. Memory is attempted once, then knowledge once,
// then the public web search once when a subject still has no knowledge
// card and the lookup is not a stored cue. A knowledge store error does
// not finish that step, and the latch stops the next iteration from
// retrying it. A save request,
// a group turn, and any turn this ladder does not own return ok false.
func (c *sharedAgentLoopCallbacks) RunContentRetrievalStep() (name, argsJSON, result string, ok bool) {
	if c == nil || !c.contentRetrievalOwned() || intent.ExplicitCapabilityRequestTrigger(c.userText) {
		return "", "", "", false
	}
	memory, knowledge := c.contentRetrievalProgress()
	argsJSON = contentRetrievalHostArgs(c.userText)
	if !memory {
		if c.contentRetrievalHostMemoryRan {
			return "", "", "", false
		}
		c.contentRetrievalHostMemoryRan = true
		return "memory_recall", argsJSON, c.runContentMemoryRecall(argsJSON), true
	}
	if !knowledge {
		if c.contentRetrievalHostKnowledgeRan {
			return "", "", "", false
		}
		c.contentRetrievalHostKnowledgeRan = true
		return "knowledge_search", argsJSON, c.runContentKnowledgeSearch(argsJSON), true
	}
	if !c.contentRetrievalOwesWeb() || c.contentRetrievalHostWebRan {
		return "", "", "", false
	}
	c.contentRetrievalHostWebRan = true
	c.contentRetrievalWebSearchTried = true
	return "web_search", argsJSON, c.runContentWebSearch(argsJSON), true
}

func (c *sharedAgentLoopCallbacks) executeContentRetrievalCall(name, argsJSON string) (string, bool) {
	if !c.contentRetrievalOwned() {
		return "", false
	}
	switch contentRetrievalKind(name) {
	case "memory":
		return c.runContentMemoryRecall(argsJSON), true
	case "knowledge":
		return c.runContentKnowledgeSearch(argsJSON), true
	default:
		return "", false
	}
}

func (c *sharedAgentLoopCallbacks) runContentMemoryRecall(argsJSON string) string {
	query, err := contentRetrievalQuery(argsJSON)
	if err != nil {
		return "[system rejected] memory_recall_query_required"
	}
	if c.handler == nil {
		return "[system rejected] trusted_memory_recall_unavailable"
	}
	principal := strings.TrimSpace(c.userID)
	if principal == "" {
		principal = desktopUserID
	}
	queries := contentRetrievalConsultQueries(c.userText, query)
	text, err := c.contentRetrievalReadEach(queries, func(q string) (string, error) {
		if c.handler.semanticTrustedMemoryRecall != nil {
			return c.handler.semanticTrustedMemoryRecall(principal, q)
		}
		return c.handler.recallTrustedMemory(principal, q)
	})
	c.contentRetrievalMemoryDone = true
	if err != nil {
		// A store error is not an empty library. The empty flag stays false
		// so a later rebuild cannot treat the failure as "nothing found".
		return "[system rejected] " + err.Error() + contentRetrievalMemoryFooter
	}
	if contentRetrievalEmptyLibraryBody(text) {
		c.contentRetrievalMemoryEmpty = true
		if strings.TrimSpace(text) == "" {
			text = "No matching memory found."
		}
	} else {
		c.contentRetrievalMemoryEmpty = false
	}
	return text + contentRetrievalMemoryFooter
}

func (c *sharedAgentLoopCallbacks) runContentKnowledgeSearch(argsJSON string) string {
	if memory, _ := c.contentRetrievalProgress(); !memory {
		return "[system rejected] " + contentRetrievalNeedMemory
	}
	query, err := contentRetrievalQuery(argsJSON)
	if err != nil {
		return "[system rejected] memory_recall 已经完成。knowledge_search 需要 query。"
	}
	if c.handler == nil {
		return "[system rejected] trusted_knowledge_read_unavailable"
	}
	principal := strings.TrimSpace(c.userID)
	if principal == "" {
		principal = desktopUserID
	}
	queries := contentRetrievalConsultQueries(c.userText, query)
	hits, missText, gaps, err := c.contentRetrievalReadSubjects(queries, func(q string) (string, error) {
		return c.handler.readTrustedKnowledge(principal, q)
	})
	if err != nil {
		// An error is not an empty library. Recording it as consulted used to
		// open ssh and the network, which is the skip this ladder exists to stop.
		// Neither the empty flag nor the facts flag is set: a bare done bit is
		// not a miss, and a failure is not a fact. Gaps stay unset: a failed
		// read did not name a subject the network should answer.
		// Fail fast after 2 consecutive store-unavailable errors so the loop
		// does not burn 10 iterations waiting for no_progress.
		if strings.Contains(err.Error(), "trusted_knowledge_read_unavailable") {
			c.contentRetrievalKnowledgeUnavailableCount++
			if c.contentRetrievalKnowledgeUnavailableCount >= 2 {
				c.contentRetrievalKnowledgeNudges = 2
				return "[system rejected] " + err.Error() + "\n本地知识库连续多次不可用，无法继续检索。请直接向用户说明本地知识库当前不可用并建议检查知识库状态，不要继续重试 knowledge_search，也不要使用网络、craft_tool、本机文件或 ssh。"
			}
		}
		return "[system rejected] " + err.Error() + "\n知识库这一步没有完成。请重试 knowledge_search。完成前不要用网络、craft_tool、本机文件或 ssh。"
	}
	c.contentRetrievalKnowledgeUnavailableCount = 0
	c.contentRetrievalKnowledgeDone = true
	c.contentRetrievalKnowledgeGaps = gaps
	if strings.TrimSpace(hits) == "" {
		c.contentRetrievalKnowledgeEmpty = true
		c.contentRetrievalKnowledgeFacts = false
		c.contentRetrievalKnowledgeBody = ""
		text := strings.TrimSpace(missText)
		if text == "" {
			text = "No matching knowledge found."
		}
		return text + contentRetrievalKnowledgeFooter
	}
	c.contentRetrievalKnowledgeEmpty = false
	c.contentRetrievalKnowledgeFacts = true
	c.contentRetrievalKnowledgeBody = strings.TrimSpace(hits)
	return hits + contentRetrievalKnowledgeFooter
}

// contentRetrievalReadEach searches every peer subject. One FTS query cannot
// OR two short Han names: they become an AND, a card that has only one of
// them is reported missing, and ssh opens. An empty-library body is not a
// fact. The caller already decides that with contentRetrievalEmptyLibraryBody,
// and the join uses the same predicate: a production memory miss is not glued
// onto the next city, and two misses stay one sentence. The first store
// error stops the rest and stays incomplete for knowledge. Memory uses this
// join. Knowledge uses contentRetrievalReadSubjects so it can name the
// subjects that came back empty.
func (c *sharedAgentLoopCallbacks) contentRetrievalReadEach(queries []string, read func(string) (string, error)) (string, error) {
	hits, miss, _, err := c.contentRetrievalReadSubjects(queries, read)
	if err != nil {
		return "", err
	}
	if hits == "" {
		return miss, nil
	}
	return hits, nil
}

// contentRetrievalReadSubjects is the same join as contentRetrievalReadEach,
// plus the consult queries whose body was an empty library. A hit is not a
// gap. The first store error returns immediately and discards the rest.
func (c *sharedAgentLoopCallbacks) contentRetrievalReadSubjects(queries []string, read func(string) (string, error)) (hits, missText string, gaps []string, err error) {
	if len(queries) == 0 {
		return "", "", nil, fmt.Errorf("query required")
	}
	var b strings.Builder
	for _, query := range queries {
		text, readErr := read(query)
		if readErr != nil {
			return "", "", nil, readErr
		}
		text = strings.TrimSpace(text)
		if contentRetrievalEmptyLibraryBody(text) {
			if missText == "" && text != "" {
				missText = text
			}
			if subject := strings.TrimSpace(query); subject != "" {
				gaps = append(gaps, subject)
			}
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(text)
	}
	return b.String(), missText, gaps, nil
}

// ContentRetrievalStopNudge implements agent.ContentRetrievalStopGuard.
// Hiding craft_tool and ssh until the two reads finish also removes the
// side-effecting tool the stored-fact nudge requires, so a prose answer
// would skip the stores. Each missing step is asked twice. A third prose
// stop on the same step ends that reminder, and finishing memory still
// leaves the knowledge reminder unused.
func (c *sharedAgentLoopCallbacks) ContentRetrievalStopNudge() string {
	if !c.contentRetrievalOwned() {
		return ""
	}
	memory, knowledge := c.contentRetrievalProgress()
	if !memory {
		if c.contentRetrievalMemoryNudges >= 2 {
			return ""
		}
		c.contentRetrievalMemoryNudges++
		return "[系统] " + contentRetrievalNeedMemory
	}
	if !knowledge {
		if c.contentRetrievalKnowledgeNudges >= 2 {
			return ""
		}
		c.contentRetrievalKnowledgeNudges++
		return "[系统] " + contentRetrievalNeedKnowledge
	}
	return ""
}

func (c *sharedAgentLoopCallbacks) contentRetrievalStoresDone() bool {
	memory, knowledge := c.contentRetrievalProgress()
	return memory && knowledge
}

// contentRetrievalOwesWeb is a discovery lookup that still has a subject the
// knowledge library did not answer, and that is not a stored-server cue. A
// subject that already has a card does not go to the network. A subject
// with no card does, including when another subject's card makes the joined
// body a fact. A web_search that already ran, successfully or not, is not
// asked for again.
func (c *sharedAgentLoopCallbacks) contentRetrievalOwesWeb() bool {
	if c == nil || !c.contentRetrievalOwned() || !c.contentRetrievalStoresDone() {
		return false
	}
	if contentRetrievalStoredCue(c.userText) {
		return false
	}
	miss, _ := c.contentRetrievalKnowledgeAccount()
	if !miss && len(c.contentRetrievalKnowledgeGaps) == 0 {
		return false
	}
	return !c.contentRetrievalToolAttempted("web_search")
}

// contentRetrievalOwesPDF is a new PDF the person asked for, after the
// network debt is discharged or not applicable. A done flag with no empty
// marker and no facts is neither a miss nor a fact, so it does not owe the
// file. A stored-cue empty lookup owes neither the web nor the PDF.
func (c *sharedAgentLoopCallbacks) contentRetrievalOwesPDF() bool {
	if c == nil || !c.contentRetrievalOwned() || !c.contentRetrievalStoresDone() {
		return false
	}
	if !mailbox.QueryWantsNewPDF(c.userText) || c.contentRetrievalToolAttempted("generate_pdf") {
		return false
	}
	if c.contentRetrievalOwesWeb() {
		return false
	}
	miss, facts := c.contentRetrievalKnowledgeAccount()
	if contentRetrievalStoredCue(c.userText) && miss {
		return false
	}
	return facts || c.contentRetrievalToolAttempted("web_search")
}

// contentRetrievalKnowledgeAccount reads the latest finished knowledge row.
// The body is the text before the footer: the footer itself is a second
// line and must not turn an empty marker into a fact. A rebuilt callback
// has no in-memory flags, so the row is the authority. With no such row,
// a live facts flag wins, then a done-and-empty flag. Anything else is
// unknown: a bare done flag is not a miss and is not facts.
func (c *sharedAgentLoopCallbacks) contentRetrievalKnowledgeAccount() (miss bool, facts bool) {
	saw := false
	for _, entry := range c.contentRetrievalTurnTools() {
		if strings.TrimSpace(entry.ToolName) != "knowledge_search" {
			continue
		}
		text := conversationEntryText(entry.Content)
		idx := strings.Index(text, contentRetrievalKnowledgeFooter)
		if idx < 0 {
			continue
		}
		saw = true
		if contentRetrievalEmptyLibraryBody(text[:idx]) {
			miss, facts = true, false
		} else {
			miss, facts = false, true
		}
	}
	if saw {
		return miss, facts
	}
	if c != nil && c.contentRetrievalKnowledgeFacts {
		return false, true
	}
	if c != nil && c.contentRetrievalKnowledgeDone && c.contentRetrievalKnowledgeEmpty {
		return true, false
	}
	return false, false
}

func (c *sharedAgentLoopCallbacks) contentRetrievalToolAttempted(name string) bool {
	if c == nil {
		return false
	}
	switch name {
	case "web_search":
		if c.contentRetrievalWebSearchTried {
			return true
		}
	case "generate_pdf":
		if c.contentRetrievalPDFTried {
			return true
		}
	}
	for _, entry := range c.contentRetrievalTurnTools() {
		if strings.TrimSpace(entry.ToolName) == name {
			return true
		}
	}
	return false
}

// contentRetrievalEmptyLibraryBody is an empty lookup before the footer is
// appended. An empty string counts. A second line of real text does not:
// calling this on a result that already includes the footer would hide the
// marker. The loop's own empty-library filter is the one that drops a
// footer already glued on.
func contentRetrievalEmptyLibraryBody(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	line, rest, _ := strings.Cut(raw, "\n")
	switch strings.TrimSpace(line) {
	case "No matching knowledge found.", "No matching memory found.", "No relevant memories found.":
		return strings.TrimSpace(rest) == ""
	default:
		return false
	}
}

// contentRetrievalPublicWebMiss is a completed public search that found
// nothing. The projection is trusted text, and it is not a document body.
func contentRetrievalPublicWebMiss(text string) bool {
	text = strings.TrimSpace(text)
	return strings.Contains(text, "(0):") && strings.Contains(text, "No public web results.")
}

// runContentWebSearch is the host's public-web rung. The hook returns the
// raw projection. A miss is remembered and not stored as evidence. A hit is
// the body the PDF is written from. An error is the tool result; the rung
// is not run again.
func (c *sharedAgentLoopCallbacks) runContentWebSearch(argsJSON string) string {
	query, err := contentRetrievalQuery(argsJSON)
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	if c.handler == nil {
		return "[system rejected] trusted_web_search_unavailable"
	}
	principal := c.semanticPrincipalID()
	if strings.TrimSpace(principal) == "" {
		principal = desktopUserID
	}
	publicOnly := c.loopCtx != nil && c.loopCtx.LansengerGroupPermissions != nil
	// Memory and knowledge search the FTS subject. That reducer drops
	// the fact-kind, because the local index ANDs every token. The public
	// web is asked each unanswered subject with that kind put back. A
	// subject that already has a knowledge card is not asked again. A
	// file request after the kind is not the question. When no kind was
	// cut, the recorded sentence is the question.
	var miss string
	text, err := c.contentRetrievalReadEach(c.contentRetrievalWebQueryList(query), func(q string) (string, error) {
		got, err := c.handler.searchTrustedWeb(principal, q, publicOnly)
		if err != nil {
			return "", err
		}
		got = strings.TrimSpace(got)
		if contentRetrievalPublicWebMiss(got) {
			if miss == "" {
				miss = got
			}
			return "", nil
		}
		return got, nil
	})
	if err != nil {
		return "[system rejected] " + err.Error()
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return miss
	}
	if !hostLookupEvidenceUntrusted(text) {
		c.semanticLookupEvidence = text
	}
	return text
}

// contentRetrievalReportEvidence is the body a discovery PDF is written
// from. A trusted public-web hit is the whole report when knowledge has
// nothing. Knowledge facts are a separate retained body, so a stored-cue
// PDF does not require a web search and does not enter the web-evidence
// field. When both are present they are different subjects: the card stays
// and the gap city's web hit follows it.
func (c *sharedAgentLoopCallbacks) contentRetrievalReportEvidence() string {
	if c == nil {
		return ""
	}
	web := ""
	raw := strings.TrimSpace(c.semanticLookupEvidence)
	if raw != "" && !contentRetrievalPublicWebMiss(raw) {
		web = trustedHostLookupEvidence(raw)
	}
	body := ""
	if _, facts := c.contentRetrievalKnowledgeAccount(); facts {
		body = strings.TrimSpace(c.contentRetrievalKnowledgeBody)
		if body == "" {
			body = c.contentRetrievalHistoryKnowledgeBody()
		}
		body = strings.TrimSpace(body)
		if body == "" || contentRetrievalEmptyLibraryBody(body) || hostLookupEvidenceUntrusted(body) {
			body = ""
		}
	}
	if body != "" && web != "" {
		return body + "\n" + web
	}
	if web != "" {
		return web
	}
	return body
}

func (c *sharedAgentLoopCallbacks) contentRetrievalHistoryKnowledgeBody() string {
	body := ""
	for _, entry := range c.contentRetrievalTurnTools() {
		if strings.TrimSpace(entry.ToolName) != "knowledge_search" {
			continue
		}
		text := conversationEntryText(entry.Content)
		idx := strings.Index(text, contentRetrievalKnowledgeFooter)
		if idx < 0 {
			continue
		}
		body = strings.TrimSpace(text[:idx])
	}
	return body
}

// placeDiscoveryDocumentGenerate adds document.generate.file to a discovery
// plan once the host already holds a report body. The petition is the same
// expander a classified document turn uses. A child that still requires an
// unfinished lookup the host did not satisfy is left unadopted; the search
// result stays in the transcript.
func (c *sharedAgentLoopCallbacks) placeDiscoveryDocumentGenerate(assistant string) {
	if c == nil || !c.contentRetrievalOwned() || c.semanticSurface == nil {
		return
	}
	if !mailbox.QueryWantsNewPDF(c.userText) || semanticRetiredGeneratePDF(c.semanticSurface) {
		return
	}
	if name, grant := soleLiveSemanticGrantByAdapter(c.semanticSurface, "generate_pdf"); name != "" && grant.Token != "" {
		return
	}
	if planHasDocumentGenerate(c.semanticSurface.plan) {
		return
	}
	evidence := c.contentRetrievalReportEvidence()
	title := hostOwnedPDFReportTitle(c.userText)
	if hostOwnedPDFReportContent(assistant, evidence, title) == "" {
		return
	}
	if c.handler == nil {
		return
	}
	child, defs, err := c.handler.petitionExpandSemanticCallSurface(context.Background(), c.semanticSurface, intent.LabelDocumentGenerate)
	if err != nil || child == nil {
		log.Printf("discovery document generate was not placed: %v", err)
		return
	}
	web := strings.TrimSpace(c.semanticLookupEvidence)
	webEvidence := ""
	if web != "" && !contentRetrievalPublicWebMiss(web) {
		webEvidence = trustedHostLookupEvidence(web)
	}
	if !discoveryGenerateChildAdoptable(child, webEvidence) {
		log.Printf("discovery document generate child was not adopted")
		return
	}
	c.semanticSurface = child
	c.setVisibleToolDefinitions(defs)
}

func planHasDocumentGenerate(plan tool.ToolPlan) bool {
	for _, selection := range plan.Selections {
		if tool.DocumentGenerateSelection(selection) {
			return true
		}
	}
	return false
}

func discoveryGenerateChildAdoptable(child *semanticCallSurface, webEvidence string) bool {
	if child == nil {
		return false
	}
	found := false
	for _, selection := range child.plan.Selections {
		if child.completed[selection.ID] || !tool.DocumentGenerateSelection(selection) {
			continue
		}
		found = true
		for _, required := range selection.Requires {
			lookup, ok := tool.PlanSelectionByID(child.plan, required)
			if !ok {
				return false
			}
			if child.completed[required] {
				continue
			}
			if lookup.FitProof.MatchedCapability == semanticTrustedWebSearchCapability && strings.TrimSpace(webEvidence) != "" {
				continue
			}
			return false
		}
	}
	return found
}

// contentRetrievalConsultQuery is the text actually searched. The model query
// is kept when it names the subject and does not still contain a phrase that
// opened the ladder. Those phrases are not the fact. A short Han sentence
// that still contains one is matched as an AND of every anchor, so 查一下
// becomes a required 一下 and the card is reported missing. An empty hit
// then opens ssh. The search uses the subject that remains.
func contentRetrievalConsultQuery(userText, modelQuery string) string {
	userText = strings.TrimSpace(userText)
	modelQuery = strings.TrimSpace(modelQuery)
	if userText == "" {
		return modelQuery
	}
	if !contentRetrievalNamesSubject(userText, modelQuery) {
		return contentRetrievalFallbackQuery(userText)
	}
	// A port is not a gate phrase, but the lexical builder treats
	// api2.maclaw.top:22 as one phrase and requires the port. The host
	// identifier is the consultation.
	if contentRetrievalContainsGatePhrase(modelQuery) || contentRetrievalHasHostPort(modelQuery) {
		fallback := contentRetrievalFallbackQuery(userText)
		subject := contentRetrievalSubjectQuery(modelQuery)
		if subject != "" && contentRetrievalNamesSubject(userText, subject) {
			// Stripping ssh/主机 leaves a particle such as 到那台. That is not
			// the topic. The user text still contains the phrase, and FTS ORs
			// it, so the user text is the consultation.
			if fallback == userText && contentRetrievalHasASCIIIdent(userText) && !contentRetrievalHasASCIIIdent(subject) {
				return userText
			}
			return subject
		}
		return fallback
	}
	// "the backup" still names backup, but the lexical builder ANDs the extra
	// word. api2.maclaw.top likewise names api2. Search that subject.
	if bare := contentRetrievalSubjectQuery(modelQuery); bare != "" && bare != modelQuery && contentRetrievalNamesSubject(userText, bare) {
		return bare
	}
	return modelQuery
}

// contentRetrievalNamesSubject reports that modelQuery refers to this
// request's subject. A cue fragment such as 一下 does not. An identifier
// such as api2 must be carried whole.
func contentRetrievalNamesSubject(userText, modelQuery string) bool {
	if utf8.RuneCountInString(modelQuery) < 2 || !contentRetrievalContainsFold(userText, modelQuery) {
		return false
	}
	if len(contentRetrievalSubjectSpans(modelQuery)) == 0 {
		return false
	}
	// One hostname's consultation is its identifier or the whole address.
	// A port or a single octet still occurs in the user text, and treating
	// it as the subject completes the step on the wrong card.
	if host := contentRetrievalDottedHostQuery(userText); host != "" {
		return contentRetrievalContainsFold(modelQuery, host)
	}
	digits, ascii, cjk := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(userText))
	if len(digits) > 0 {
		idents := make([]string, 0, len(digits))
		for _, span := range digits {
			if contentRetrievalAlphanumeric(span) {
				idents = append(idents, span)
			}
		}
		if len(idents) > 0 {
			return contentRetrievalContainsAnyFold(modelQuery, idents)
		}
		return contentRetrievalContainsAnyFold(modelQuery, digits)
	}
	if len(ascii) > 0 {
		// "of" and "the" are spans too. Only the longest word is the subject,
		// so a function word cannot complete the step.
		return contentRetrievalContainsFold(modelQuery, contentRetrievalLongestSpan(ascii))
	}
	if len(cjk) == 0 {
		return true
	}
	for _, span := range cjk {
		if contentRetrievalContainsFold(modelQuery, span) {
			return true
		}
		// 和上 sits inside 北京和上海, but it is not a word the segmenter cut.
		// An interior slice must not complete the step.
		if contentRetrievalContainsFold(span, modelQuery) && contentRetrievalHanToken(span, modelQuery) {
			return true
		}
	}
	return false
}

// contentRetrievalConsultQueries is every subject the read should search.
// A narrowing that is one dictionary word, or one of several host identifiers,
// stays that one. The original sentence contains every subject, so it counts
// as naming them, and the longest span would drop the rest. Those subjects
// are searched one by one. One hostname's labels stay a single subject.
func contentRetrievalConsultQueries(userText, modelQuery string) []string {
	if tok := contentRetrievalNamedHanToken(userText, modelQuery); tok != "" {
		// The sentence's one leftover Han word is not a narrowing the model
		// made. ssh到那台主机 leaves 那台. FTS requires that short span whole
		// and drops ssh, while the sentence is ORed and still contains the
		// identifier. look up 北京天气 keeps 北京: look up is only the verb.
		if contentRetrievalSentenceKeepsASCIIIdent(userText, modelQuery) {
			return []string{strings.TrimSpace(userText)}
		}
		return []string{tok}
	}
	if tok := contentRetrievalNamedDigitIdent(userText, modelQuery); tok != "" {
		return []string{tok}
	}
	// A lookup verb such as "look up" also makes KeepsSentence true, and it
	// is not an identifier. Two Han subjects are still searched one by one.
	// ssh remains after those verbs are removed, so that sentence stays whole.
	if !contentRetrievalKeepsSentence(userText) || !contentRetrievalSentenceKeepsASCIIIdent(userText, userText) {
		digits, ascii, _ := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(userText))
		if len(digits) == 0 && len(ascii) == 0 {
			if peers := contentRetrievalHanPeers(userText); len(peers) > 1 {
				return peers
			}
		}
		if contentRetrievalDottedHostQuery(userText) == "" {
			if idents := contentRetrievalDigitIdents(userText); len(idents) > 1 {
				return idents
			}
		}
		// One Han word left in front of the cue. The longest span can still be
		// the question word or a particle glued to the city.
		if !contentRetrievalNamesSubject(userText, modelQuery) {
			if peers := contentRetrievalHanPeers(userText); len(peers) == 1 {
				if glued := contentRetrievalConsultQuery(userText, modelQuery); glued != peers[0] {
					return peers
				}
			}
		}
	}
	query := contentRetrievalConsultQuery(userText, modelQuery)
	if peers := contentRetrievalHanPeers(query); len(peers) > 1 && query != strings.TrimSpace(userText) {
		return peers
	}
	if query == "" {
		return nil
	}
	return []string{query}
}

// contentRetrievalDigitIdents is every host-like token, such as api2 or web1.
// Pieces of one dotted name are not listed separately. Pure numbers, including
// a port or an address octet, are not identifiers.
func contentRetrievalDigitIdents(text string) []string {
	digits, _, _ := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(text))
	var idents []string
	seen := map[string]struct{}{}
	for _, span := range digits {
		if !contentRetrievalAlphanumeric(span) {
			continue
		}
		key := strings.ToLower(span)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		idents = append(idents, span)
	}
	return idents
}

// contentRetrievalNamedDigitIdent is the one identifier the model named.
// The original sentence names every identifier, so that is not a narrowing.
func contentRetrievalNamedDigitIdent(userText, modelQuery string) string {
	if contentRetrievalDottedHostQuery(userText) != "" {
		return ""
	}
	idents := contentRetrievalDigitIdents(userText)
	if len(idents) < 2 {
		return ""
	}
	spans := contentRetrievalSubjectSpans(modelQuery)
	hit := ""
	for _, id := range idents {
		named := contentRetrievalRunesFoldEqual([]rune(strings.TrimSpace(modelQuery)), []rune(id))
		if !named {
			for _, span := range spans {
				if contentRetrievalRunesFoldEqual([]rune(span), []rune(id)) {
					named = true
					break
				}
			}
		}
		if !named {
			continue
		}
		if hit != "" {
			return ""
		}
		hit = id
	}
	return hit
}

// contentRetrievalSentenceKeepsASCIIIdent reports that this consultation is
// the recorded sentence, and an ASCII identifier is still there after lookup
// verbs are removed. ssh is that identifier. look up is not.
func contentRetrievalSentenceKeepsASCIIIdent(userText, modelQuery string) bool {
	userText = strings.TrimSpace(userText)
	if userText == "" || strings.TrimSpace(modelQuery) != userText {
		return false
	}
	if contentRetrievalConsultQuery(userText, modelQuery) != userText {
		return false
	}
	head := contentRetrievalBeforeTopicCue(userText)
	for _, phrase := range contentRetrievalLookupPhrases {
		if !contentRetrievalASCIIPhrase(phrase) {
			continue
		}
		head = contentRetrievalReplaceFold(head, phrase, true)
	}
	return contentRetrievalHasASCIIIdent(head)
}

func contentRetrievalNamedHanToken(userText, modelQuery string) string {
	peers := contentRetrievalHanPeers(userText)
	modelQuery = strings.TrimSpace(modelQuery)
	for _, peer := range peers {
		if contentRetrievalRunesFoldEqual([]rune(peer), []rune(modelQuery)) {
			return peer
		}
	}
	toks := contentRetrievalHanPeers(modelQuery)
	if len(toks) != 1 {
		return ""
	}
	for _, peer := range peers {
		if peer == toks[0] {
			return peer
		}
	}
	return ""
}

func contentRetrievalKeepsSentence(userText string) bool {
	userText = strings.TrimSpace(userText)
	// Subject spans already stop at the rightmost fact-kind, so a file act
	// after that kind is not a span. The ASCII scan must stop there too:
	// pdf is not an identifier the way ssh is, and treating it as one glues
	// two Han subjects into a single AND query.
	head := contentRetrievalBeforeTopicCue(userText)
	digits, ascii, _ := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(userText))
	return len(digits) == 0 && len(ascii) == 0 && contentRetrievalHasASCIIIdent(head)
}

// contentRetrievalTopicCues name the kind of fact. The same list cuts the
// FTS prefix and is put back onto each subject for the public web.
func contentRetrievalTopicCues() []string {
	return []string{"天气", "状态", "服务器", "主机"}
}

// contentRetrievalTopicCueAt is the rightmost fact-kind. The index is its
// rune offset. A later cue wins; a file request after it is not the lookup.
func contentRetrievalTopicCueAt(text string) (int, string, bool) {
	src := []rune(text)
	best := -1
	found := ""
	for _, cue := range contentRetrievalTopicCues() {
		want := []rune(cue)
		for i := 0; i+len(want) <= len(src); i++ {
			if contentRetrievalRunesFoldEqual(src[i:i+len(want)], want) && i > best {
				best = i
				found = cue
			}
		}
	}
	if best < 0 {
		return 0, "", false
	}
	return best, found, true
}

func contentRetrievalTopicCue(text string) string {
	_, cue, ok := contentRetrievalTopicCueAt(text)
	if !ok {
		return ""
	}
	return cue
}

// contentRetrievalBeforeTopicCue is the text in front of the fact being asked
// for. The fact-kind words are also removed before spans are cut, so a
// following word such as 怎么样 becomes its own span and, being longer than
// the city, wins the longest-span rule. The subject is the text in front of
// the rightmost cue.
func contentRetrievalBeforeTopicCue(text string) string {
	index, _, ok := contentRetrievalTopicCueAt(text)
	if !ok {
		return text
	}
	return string([]rune(text)[:index])
}

// contentRetrievalWebQueries is what the public web is asked. Each FTS
// subject is searched again with the fact-kind, which the local index had
// to drop. A file request after that kind is not part of the question.
// When no kind was cut, or the reducer kept the recorded sentence, that
// sentence is the one search: an English "status" is not in the kind list,
// and cutting it would drop the question. ssh到那台主机 is that kept
// sentence. look up is only the verb, so the subjects below are used.
func contentRetrievalWebQueries(userText string) []string {
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return nil
	}
	return contentRetrievalWebQueriesForSubjects(userText, contentRetrievalConsultQueries(userText, userText))
}

// contentRetrievalWebQueryList asks the gap subjects when this turn already
// knows which knowledge reads came back empty. With no gaps the recorded
// sentence is reduced the same way as contentRetrievalWebQueries.
func (c *sharedAgentLoopCallbacks) contentRetrievalWebQueryList(recorded string) []string {
	if c != nil && len(c.contentRetrievalKnowledgeGaps) > 0 {
		return contentRetrievalWebQueriesForSubjects(c.userText, c.contentRetrievalKnowledgeGaps)
	}
	return contentRetrievalWebQueries(recorded)
}

// contentRetrievalWebQueriesForSubjects puts the utterance's fact-kind back
// onto the subjects it is given. The kept-sentence rule is unchanged: no
// kind, or one subject that is the recorded sentence, searches that sentence.
func contentRetrievalWebQueriesForSubjects(userText string, subjects []string) []string {
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return nil
	}
	cue := contentRetrievalTopicCue(userText)
	if cue == "" || len(subjects) == 0 || (len(subjects) == 1 && strings.TrimSpace(subjects[0]) == userText) {
		return []string{userText}
	}
	var queries []string
	seen := map[string]struct{}{}
	for _, subject := range subjects {
		subject = strings.TrimSpace(subject)
		if subject == "" {
			continue
		}
		query := subject
		if !contentRetrievalContainsFold(subject, cue) {
			query = subject + cue
		}
		if _, ok := seen[query]; ok {
			continue
		}
		seen[query] = struct{}{}
		queries = append(queries, query)
	}
	if len(queries) == 0 {
		return []string{userText}
	}
	return queries
}

func contentRetrievalHanPeers(text string) []string {
	var peers []string
	seen := map[string]struct{}{}
	for _, tok := range bm25.Segment(contentRetrievalStripGatePhrases(contentRetrievalBeforeTopicCue(text))) {
		tok = strings.TrimSpace(tok)
		if !contentRetrievalHanWord(tok) {
			continue
		}
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		peers = append(peers, tok)
		if len(peers) == 8 {
			break
		}
	}
	return peers
}

func contentRetrievalHanWord(tok string) bool {
	if utf8.RuneCountInString(tok) < 2 || contentRetrievalContainsGatePhrase(tok) {
		return false
	}
	for _, r := range tok {
		if r <= unicode.MaxASCII || !unicode.IsLetter(r) {
			return false
		}
	}
	return true
}

func contentRetrievalHanToken(span, modelQuery string) bool {
	modelQuery = strings.TrimSpace(modelQuery)
	if modelQuery == "" {
		return false
	}
	for _, tok := range bm25.Segment(span) {
		if contentRetrievalRunesFoldEqual([]rune(strings.TrimSpace(tok)), []rune(modelQuery)) {
			return true
		}
	}
	return false
}

// contentRetrievalFallbackQuery is the consultation when the model did not
// name the subject. A single identifier (api2, 北京) is the query. Several
// identifiers are not joined: the lexical builder ANDs whitespace-separated
// tokens, so a card that has only one of them is reported missing and ssh
// opens. A mixed sentence takes the OR path, so the user text is searched.
// A single-script list uses its longest span. When the only ASCII token was
// itself a gate phrase (ssh) and the leftover is not an identifier, the user
// text is searched so that phrase stays in the query. ASCII that exists only
// after the fact-kind is a file act, not that identifier.
func contentRetrievalFallbackQuery(userText string) string {
	head := contentRetrievalBeforeTopicCue(userText)
	digits, ascii, _ := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(userText))
	if len(digits) == 0 && len(ascii) == 0 && contentRetrievalHasASCIIIdent(head) {
		return userText
	}
	if subject := contentRetrievalSubjectQuery(userText); subject != "" {
		return subject
	}
	return userText
}

// contentRetrievalSubjectQuery is the subject with the ladder's own phrases
// removed. One span is returned as itself. One hostname is one subject even
// when a Chinese sentence makes its labels look like several identifiers:
// the label that mixes letters and digits is the identifier, and a hostname
// with no such label is searched whole. Several separate identifiers in a
// mixed sentence return the sentence, because that query ORs. Several spans
// in one script return the longest digit identifier when one exists,
// otherwise the longest span. The pieces of a hostname must not be ANDed.
func contentRetrievalSubjectQuery(text string) string {
	if host := contentRetrievalDottedHostQuery(text); host != "" {
		return host
	}
	digits, ascii, cjk := contentRetrievalClassifySpans(contentRetrievalSubjectSpans(text))
	spans := cjk
	if len(digits) > 0 || len(ascii) > 0 {
		spans = append(append([]string{}, digits...), ascii...)
	}
	switch len(spans) {
	case 0:
		return ""
	case 1:
		return spans[0]
	default:
		if contentRetrievalMixedScript(text) {
			return strings.TrimSpace(text)
		}
		if len(digits) > 0 {
			return contentRetrievalLongestSpan(digits)
		}
		return contentRetrievalLongestSpan(spans)
	}
}

// contentRetrievalDottedHostQuery collapses the labels of a single hostname.
// A Chinese sentence is mixed, so api2, maclaw, and top would otherwise be
// searched as the whole utterance and 状态 can fill the result. A second
// hostname or any other subject leaves this empty and the caller keeps the
// OR path.
func contentRetrievalDottedHostQuery(text string) string {
	hosts := contentRetrievalDottedHosts(contentRetrievalStripGatePhrases(text))
	if len(hosts) != 1 {
		return ""
	}
	pieces := strings.FieldsFunc(hosts[0], func(r rune) bool { return r == '.' })
	if len(pieces) < 2 {
		return ""
	}
	known := make(map[string]struct{}, len(pieces))
	for _, piece := range pieces {
		known[strings.ToLower(piece)] = struct{}{}
	}
	stripped := strings.ToLower(contentRetrievalStripGatePhrases(text))
	hostKey := strings.ToLower(hosts[0])
	for _, span := range contentRetrievalSubjectSpans(text) {
		if _, ok := known[strings.ToLower(span)]; ok {
			continue
		}
		// :22 is this host's port, not a second subject.
		if contentRetrievalPureDigits(span) && strings.Contains(stripped, hostKey+":"+span) {
			continue
		}
		return ""
	}
	var ident []string
	for _, piece := range pieces {
		if utf8.RuneCountInString(piece) >= 2 && contentRetrievalAlphanumeric(piece) {
			ident = append(ident, piece)
		}
	}
	if len(ident) > 0 {
		return contentRetrievalLongestSpan(ident)
	}
	return hosts[0]
}

func contentRetrievalDottedHosts(text string) []string {
	var hosts []string
	var b strings.Builder
	flush := func() {
		token := strings.Trim(b.String(), ".")
		b.Reset()
		if strings.Count(token, ".") < 1 {
			return
		}
		pieces := strings.FieldsFunc(token, func(r rune) bool { return r == '.' })
		if len(pieces) >= 2 {
			hosts = append(hosts, token)
		}
	}
	for _, r := range text {
		if contentRetrievalASCIIIdentRune(r) || r == '.' {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return hosts
}

func contentRetrievalAlphanumeric(text string) bool {
	letter := false
	digit := false
	for _, r := range text {
		switch {
		case unicode.IsLetter(r):
			letter = true
		case unicode.IsDigit(r):
			digit = true
		}
	}
	return letter && digit
}

func contentRetrievalPureDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// contentRetrievalHasHostPort reports a single hostname with a :digits suffix.
func contentRetrievalHasHostPort(text string) bool {
	hosts := contentRetrievalDottedHosts(text)
	if len(hosts) != 1 {
		return false
	}
	lower := strings.ToLower(text)
	needle := strings.ToLower(hosts[0]) + ":"
	idx := strings.Index(lower, needle)
	if idx < 0 || idx+len(needle) >= len(lower) {
		return false
	}
	return unicode.IsDigit(rune(lower[idx+len(needle)]))
}

func contentRetrievalLongestSpan(spans []string) string {
	best := ""
	bestN := 0
	for _, span := range spans {
		n := utf8.RuneCountInString(span)
		if n > bestN {
			best = span
			bestN = n
		}
	}
	return best
}

func contentRetrievalMixedScript(text string) bool {
	ascii := false
	other := false
	for _, r := range text {
		switch {
		case contentRetrievalASCIIIdentRune(r):
			ascii = true
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			other = true
		}
	}
	return ascii && other
}

func contentRetrievalContainsGatePhrase(text string) bool {
	for _, phrase := range contentRetrievalGatePhrases() {
		if contentRetrievalASCIIPhrase(phrase) {
			if contentRetrievalContainsBoundedFold(text, phrase) {
				return true
			}
			continue
		}
		if contentRetrievalContainsFold(text, phrase) {
			return true
		}
	}
	return false
}

func contentRetrievalGatePhrases() []string {
	phrases := make([]string, 0, len(contentRetrievalLookupPhrases)+len(contentRetrievalStoredPhrases))
	phrases = append(phrases, contentRetrievalLookupPhrases...)
	phrases = append(phrases, contentRetrievalStoredPhrases...)
	sort.SliceStable(phrases, func(i, j int) bool {
		return utf8.RuneCountInString(phrases[i]) > utf8.RuneCountInString(phrases[j])
	})
	return phrases
}

func contentRetrievalStripGatePhrases(text string) string {
	for _, phrase := range contentRetrievalGatePhrases() {
		text = contentRetrievalReplaceFold(text, phrase, contentRetrievalASCIIPhrase(phrase))
	}
	return text
}

func contentRetrievalASCIIPhrase(phrase string) bool {
	if phrase == "" {
		return false
	}
	for _, r := range phrase {
		if r > unicode.MaxASCII {
			return false
		}
	}
	return true
}

func contentRetrievalReplaceFold(text, phrase string, bounded bool) string {
	want := []rune(phrase)
	if len(want) == 0 {
		return text
	}
	src := []rune(text)
	var b strings.Builder
	for i := 0; i < len(src); {
		if i+len(want) <= len(src) && contentRetrievalRunesFoldEqual(src[i:i+len(want)], want) {
			if !bounded || contentRetrievalASCIIBoundary(src, i, i+len(want)) {
				b.WriteByte(' ')
				i += len(want)
				continue
			}
		}
		b.WriteRune(src[i])
		i++
	}
	return b.String()
}

func contentRetrievalContainsBoundedFold(text, phrase string) bool {
	want := []rune(phrase)
	if len(want) == 0 {
		return false
	}
	src := []rune(text)
	for i := 0; i+len(want) <= len(src); i++ {
		if contentRetrievalRunesFoldEqual(src[i:i+len(want)], want) && contentRetrievalASCIIBoundary(src, i, i+len(want)) {
			return true
		}
	}
	return false
}

func contentRetrievalASCIIBoundary(src []rune, start, end int) bool {
	if start > 0 && contentRetrievalASCIIIdentRune(src[start-1]) {
		return false
	}
	if end < len(src) && contentRetrievalASCIIIdentRune(src[end]) {
		return false
	}
	return true
}

func contentRetrievalASCIIIdentRune(r rune) bool {
	return r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

func contentRetrievalSubjectSpans(text string) []string {
	prefix := contentRetrievalBeforeTopicCue(text)
	if prefix != text {
		// Keep a subject that already stands in front of the cue. When the
		// cue is the whole head, as in 查询状态, the tail is the text itself.
		if spans := contentRetrievalSpanRuns(prefix); len(spans) > 0 {
			return spans
		}
	}
	return contentRetrievalSpanRuns(text)
}

func contentRetrievalSpanRuns(text string) []string {
	var spans []string
	var b strings.Builder
	flush := func() {
		span := b.String()
		b.Reset()
		if utf8.RuneCountInString(span) >= 2 {
			spans = append(spans, span)
		}
	}
	for _, r := range contentRetrievalStripGatePhrases(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return spans
}

func contentRetrievalClassifySpans(spans []string) (digits, ascii, cjk []string) {
	for _, span := range spans {
		switch contentRetrievalSpanClass(span) {
		case "digit":
			digits = append(digits, span)
		case "ascii":
			ascii = append(ascii, span)
		case "cjk":
			cjk = append(cjk, span)
		}
	}
	return digits, ascii, cjk
}

func contentRetrievalSpanClass(span string) string {
	digit := false
	ascii := false
	other := false
	for _, r := range span {
		switch {
		case unicode.IsDigit(r):
			digit = true
		case r <= unicode.MaxASCII && unicode.IsLetter(r):
			ascii = true
		case unicode.IsLetter(r):
			other = true
		}
	}
	if digit {
		return "digit"
	}
	if ascii && !other {
		return "ascii"
	}
	if other {
		return "cjk"
	}
	return ""
}

func contentRetrievalHasASCIIIdent(text string) bool {
	for _, r := range text {
		if contentRetrievalASCIIIdentRune(r) {
			return true
		}
	}
	return false
}

func contentRetrievalContainsAnyFold(text string, parts []string) bool {
	for _, part := range parts {
		if contentRetrievalContainsFold(text, part) {
			return true
		}
	}
	return false
}

func contentRetrievalContainsFold(text, part string) bool {
	if part == "" {
		return false
	}
	src := []rune(text)
	want := []rune(part)
	if len(want) > len(src) {
		return false
	}
	for i := 0; i+len(want) <= len(src); i++ {
		if contentRetrievalRunesFoldEqual(src[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

func contentRetrievalRunesFoldEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if unicode.ToLower(a[i]) != unicode.ToLower(b[i]) {
			return false
		}
	}
	return true
}

func contentRetrievalQuery(argsJSON string) (string, error) {
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(argsJSON), &parsed); err != nil || parsed == nil {
		return "", fmt.Errorf("query required")
	}
	query, _ := parsed["query"].(string)
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("query required")
	}
	return query, nil
}
