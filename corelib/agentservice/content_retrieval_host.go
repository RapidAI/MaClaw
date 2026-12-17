package agentservice

import (
	"encoding/json"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/intent"
)

// A bot reads its own knowledge library before it answers.
//
// The desktop assistant has that ladder (guiapp/content_retrieval_order.go):
// memory, then the knowledge store, then the web. The srv bot had only the
// knowledge_search tool, so its library was read when the model happened to
// ask for it. A bot that answers from its own materials must not depend on
// the model noticing that the question is in the library.
//
// The read travels as an ordinary tool message, not as prompt text: the bot's
// system prompt is pinned for the whole conversation, so a body injected
// there would be stale on the next turn and would break the prompt cache.
// The model keeps the tool and can search deeper on its own.
func (c *coreAgentCallbacks) RunContentRetrievalStep() (name, argsJSON, result string, ok bool) {
	if c != nil && c.onlineHelpEmployee() {
		return c.runOnlineHelpRetrieval()
	}
	if c == nil || !c.contentRetrievalOwned() {
		return "", "", "", false
	}
	// The latch is set before the read: the loop asks the host before every
	// model request, and a library that had nothing this time will not have
	// something on the next iteration.
	c.contentRetrievalHostKnowledgeRan = true
	query := strings.TrimSpace(c.userText)
	if query == "" {
		return "", "", "", false
	}
	args := map[string]interface{}{"query": query}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", "", "", false
	}
	text, hits, failed := c.knowledgeSearch(args, true)
	if failed {
		// A read that failed is not an empty library. The model has to see
		// that difference: a silent drop makes a broken store look like a
		// library with nothing in it, and the bot answers from nothing while
		// the operator sees no reason.
		return "knowledge_search", string(raw), text, true
	}
	if hits == 0 {
		// An empty library is not evidence. The model reads nothing here and
		// can still ask the tool itself.
		return "", "", "", false
	}
	return "knowledge_search", string(raw), text, true
}

// contentRetrievalOwned reports whether this turn reads the library by
// itself.
//
// Only a bot turn owns that read: the library is the account's, and every
// bot of the account searches it. An ordinary assistant conversation keeps
// the behaviour it had — the model decides when to look.
func (c *coreAgentCallbacks) contentRetrievalOwned() bool {
	if c == nil {
		return false
	}
	if strings.TrimSpace(c.botID) == "" {
		return false
	}
	// The library is the store OR the enterprise rows under the data dir.
	// Gating on the store alone would skip the read in a deployment that
	// only has the enterprise one, which is exactly the library the read
	// is for.
	if c.knowledgeStore == nil && strings.TrimSpace(c.dataDir) == "" {
		return false
	}
	if c.contentRetrievalHostKnowledgeRan {
		return false
	}
	// A request to save material is a write, not a question about the
	// library. Reading it first would answer the wrong request.
	return !intent.ExplicitCapabilityRequestTrigger(c.userText)
}
