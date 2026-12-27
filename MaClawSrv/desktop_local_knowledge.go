package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/enterpriseknowledge"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// localKnowledgeCloudSearch reads the cloud knowledge base for one owner. It
// is wired at startup from the srv knowledge manager; a nil function means
// the cloud store is not available and only the person's own computer answers.
var localKnowledgeCloudSearch func(ctx context.Context, tenantID, ownerID, query string, limit int) ([]knowledge.SearchResult, error)

// Where a hit came from. The model must be able to tell the person's own
// notes from the cloud library: they are different libraries, and a bot that
// quotes one as the other misleads the person.
const (
	localKnowledgeOriginLocal = "local"
	localKnowledgeOriginCloud = "cloud"
)

// How the local half of the search ended. The bridge to the person's computer
// can fail for reasons the person can fix (the computer is offline) and for
// reasons they cannot (the relay is broken), so the status says which.
const (
	localKnowledgeStatusAnswered = "answered"
	localKnowledgeStatusOffline  = "offline"
	localKnowledgeStatusFailed   = "failed"
	localKnowledgeStatusSkipped  = "skipped"
)

// How the cloud half of the search ended. The cloud library can be missing
// from this service, and then it was never searched: that is not the same as
// searching it and finding nothing.
const (
	localKnowledgeCloudStatusAnswered = "answered"
	localKnowledgeCloudStatusFailed   = "failed"
	localKnowledgeCloudStatusSkipped  = "skipped"
)

// localKnowledgeSearch answers one knowledge question from both libraries:
// the cloud store the srv keeps, and the knowledge base on the person's own
// computer, which is reached through the relay bridge.
//
// A bot that talks to the person needs both halves. The cloud library holds
// what was published or shared; the person's computer holds what they saved
// there, and it is the only place a machine address or a login path lives.
// The two halves are searched independently and merged into one page, and the
// payload states which halves answered: an empty result from a bridge that
// never reached the computer must not read as "the person has no such note".
func localKnowledgeSearch(ctx context.Context, request agentruntime.TurnRequest, query string, limit int, localText, localMachine string, localErr error) (string, error) {
	localResults, localRecall, localStatus, localMessage := localKnowledgeLocalHalf(localText, localErr)
	cloudResults, cloudStatus, cloudErr := localKnowledgeCloudHalf(ctx, request, query, limit)
	merged := mergeLocalKnowledgeHits(localResults, cloudResults, limit)

	// The computer the person is talking from, and the computer that
	// answered. They are not always the same one: a turn the service
	// resumed carries no sender machine, and the bridge then answers on
	// another computer of the same account. Another computer holds another
	// library, so the page has to say which library was read — otherwise the
	// person reads another machine's notes as their own.
	senderMachine := desktopSenderMachine(request)
	answeringMachine := strings.TrimSpace(localMachine)
	otherMachine := localKnowledgeAnsweredElsewhere(senderMachine, answeringMachine)

	guidance := localKnowledgeGuidance(len(merged), localStatus, localMessage, cloudStatus, cloudErr, senderMachine, answeringMachine)
	// The computer that answered is named: the person may have several, on
	// different networks, and a note without its computer cannot be told
	// apart from one about the machine in front of them. A computer that is
	// not confirmed to be the person's own is named as such, so the model
	// cannot present another machine's library as the one in front of them.
	if answeringMachine != "" && localStatus == localKnowledgeStatusAnswered {
		switch {
		case otherMachine && len(merged) == 0:
			// The empty page already names the computer that was searched.
		case otherMachine:
			guidance += " These local hits come from the computer " + answeringMachine + ", which is not confirmed to be the computer the person is talking from; name that computer, and do not present this library as the one in front of them."
		default:
			guidance += " The local hits come from the person's computer " + answeringMachine + "."
		}
	}
	payload := map[string]any{
		"ok":            true,
		"query":         query,
		"count":         len(merged),
		"results":       merged,
		"sources":       map[string]any{localKnowledgeOriginLocal: len(localResults), localKnowledgeOriginCloud: len(cloudResults)},
		"local_status":  localStatus,
		"local_machine": answeringMachine,
		"cloud_status":  cloudStatus,
		"guidance":      guidance,
	}
	if senderMachine != "" {
		payload["sender_machine"] = senderMachine
	}
	if otherMachine {
		payload["answered_by_other_machine"] = true
	}
	if localMessage != "" {
		payload["local_error"] = localMessage
	}
	if cloudErr != nil {
		payload["cloud_error"] = cloudErr.Error()
	}
	// The recall of the person's long-term memory rides along with the local
	// half: operational facts land in memory before they reach a document.
	if localRecall != "" {
		payload["memory_recall"] = localRecall
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// localKnowledgeLocalHalf reads the answer the person's computer sent. The
// payload is the GUI's own knowledge_search shape, so the results are the
// same cards the person sees in the app.
func localKnowledgeLocalHalf(localText string, localErr error) ([]knowledge.SearchResult, string, string, string) {
	if localErr != nil {
		return nil, "", localKnowledgeErrorStatus(localErr), strings.TrimSpace(localErr.Error())
	}
	text := strings.TrimSpace(localText)
	if text == "" {
		return nil, "", localKnowledgeStatusFailed, "the person's computer answered with nothing"
	}
	var payload struct {
		OK           bool                     `json:"ok"`
		Error        string                   `json:"error"`
		Results      []knowledge.SearchResult `json:"results"`
		MemoryRecall string                   `json:"memory_recall"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		return nil, "", localKnowledgeStatusFailed, "the person's computer answered with an unreadable payload"
	}
	if !payload.OK {
		msg := strings.TrimSpace(payload.Error)
		if msg == "" {
			msg = "the person's computer refused the search"
		}
		return nil, "", localKnowledgeStatusFailed, msg
	}
	return payload.Results, strings.TrimSpace(payload.MemoryRecall), localKnowledgeStatusAnswered, ""
}

// localKnowledgeErrorStatus separates "the computer is not there" from a
// broken bridge. The person can switch a computer on; they cannot repair a
// relay, and the model should not ask them to try.
func localKnowledgeErrorStatus(err error) string {
	if err == nil {
		return localKnowledgeStatusSkipped
	}
	switch localrelay.CodeOf(err) {
	case localrelay.CodeOffline, localrelay.CodeTimeout:
		return localKnowledgeStatusOffline
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "not online") || strings.Contains(msg, "offline") || strings.Contains(msg, "did not answer") {
		return localKnowledgeStatusOffline
	}
	return localKnowledgeStatusFailed
}

// localKnowledgeCloudHalf reads the cloud library. The person's cloud rows may
// be filed under the desktop account that owns this turn or under the Hub
// account of the same person, so both are searched and merged.
//
// The status says whether the library was searched at all. A service without
// a cloud store never searched it, and that must not read as "searched, found
// nothing".
func localKnowledgeCloudHalf(ctx context.Context, request agentruntime.TurnRequest, query string, limit int) ([]knowledge.SearchResult, string, error) {
	if !localKnowledgeCloudSearchEnabled() {
		return nil, localKnowledgeCloudStatusSkipped, nil
	}
	owners := localKnowledgeCloudOwners(request)
	if len(owners) == 0 {
		return nil, localKnowledgeCloudStatusSkipped, nil
	}
	var out []knowledge.SearchResult
	indexByKey := map[string]int{}
	var firstErr error
	for _, owner := range owners {
		results, err := localKnowledgeCloudSearch(ctx, owner.tenantID, owner.userID, query, limit)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, hit := range results {
			// The same row can be filed under both of the person's
			// identities; keep the highest-scoring copy once.
			key := localKnowledgeHitKey(hit)
			if key != "" {
				if idx, ok := indexByKey[key]; ok {
					if hit.Score > out[idx].Score {
						out[idx] = hit
					}
					continue
				}
				indexByKey[key] = len(out)
			}
			out = append(out, hit)
		}
	}
	if firstErr != nil {
		return out, localKnowledgeCloudStatusFailed, firstErr
	}
	return out, localKnowledgeCloudStatusAnswered, nil
}

// localKnowledgeOwner is one identity the cloud library may hold under.
type localKnowledgeOwner struct {
	tenantID string
	userID   string
}

// localKnowledgeCloudOwners lists the identities the cloud library may be
// filed under for this person: the desktop account that owns this turn, and
// the Hub account the person signs in with.
func localKnowledgeCloudOwners(request agentruntime.TurnRequest) []localKnowledgeOwner {
	var owners []localKnowledgeOwner
	seen := map[string]bool{}
	add := func(tenantID, userID string) {
		tenantID = strings.TrimSpace(tenantID)
		userID = strings.TrimSpace(userID)
		if tenantID == "" || userID == "" {
			return
		}
		key := tenantID + "\x00" + userID
		if seen[key] {
			return
		}
		seen[key] = true
		owners = append(owners, localKnowledgeOwner{tenantID: tenantID, userID: userID})
	}
	if inst, ok := turnInstance(request); ok {
		add(inst.TenantID, inst.UserID)
		// The Hub account of the person. The notes their own computers
		// publish to the Hub are filed under it, so a bot that asks
		// under the desktop account only would read an empty library and
		// say the person never wrote the note down.
		add(strings.TrimSpace(inst.Metadata["hub_tenant_id"]), strings.TrimSpace(inst.Metadata["hub_user_id"]))
	}
	scope := desktopOwner(request.Scope)
	add(scope.TenantID, scope.UserID)
	if owner, _ := desktop.SplitDesktopUser(scope.UserID); owner != "" {
		add(scope.TenantID, owner)
	}
	return owners
}

// mergeLocalKnowledgeHits puts the person's own hits first and the cloud hits
// after them, with the same page discipline the GUI uses for its own two
// libraries: every source is on the page once before a second fact of a
// source already on it. Each hit is labelled with where it came from.
func mergeLocalKnowledgeHits(localResults, cloudResults []knowledge.SearchResult, limit int) []map[string]any {
	if limit <= 0 {
		limit = 8
	}
	merged := enterpriseknowledge.MergeSearchResults(localResults, cloudResults, limit, false)
	localKeys := map[string]bool{}
	for _, hit := range localResults {
		if key := localKnowledgeHitKey(hit); key != "" {
			localKeys[key] = true
		}
	}
	out := make([]map[string]any, 0, len(merged))
	for _, hit := range merged {
		origin := localKnowledgeOriginCloud
		if key := localKnowledgeHitKey(hit); key != "" && localKeys[key] {
			origin = localKnowledgeOriginLocal
		}
		data, err := json.Marshal(hit)
		if err != nil {
			continue
		}
		var row map[string]any
		if err := json.Unmarshal(data, &row); err != nil {
			continue
		}
		row["origin"] = origin
		// Which computer a hit came from is a fact about the note, not
		// about the computer that answered: the payload's local_machine
		// names the answerer, this names the library the note lives on.
		if machine := strings.TrimSpace(hit.Source.MachineID); machine != "" {
			row["source_machine"] = machine
		}
		out = append(out, row)
	}
	return out
}

// localKnowledgeHitKey identifies one hit across the two libraries.
func localKnowledgeHitKey(hit knowledge.SearchResult) string {
	if id := strings.TrimSpace(hit.CardID); id != "" {
		return "card:" + id
	}
	if id := strings.TrimSpace(hit.NodeID); id != "" {
		return "node:" + id
	}
	if id := strings.TrimSpace(hit.FactID); id != "" {
		return "fact:" + id
	}
	if id := strings.TrimSpace(hit.Source.ID); id != "" {
		return "source:" + id + "|" + strings.TrimSpace(hit.Citation)
	}
	return ""
}

// localKnowledgeGuidance tells the model what it may and may not conclude.
// An empty answer from a bridge that never reached the computer is not
// evidence that the person has no such note.
func localKnowledgeGuidance(count int, localStatus, localMessage, cloudStatus string, cloudErr error, senderMachine, answeringMachine string) string {
	senderMachine = strings.TrimSpace(senderMachine)
	answeringMachine = strings.TrimSpace(answeringMachine)
	other := localKnowledgeAnsweredElsewhere(senderMachine, answeringMachine)
	switch {
	case count > 0:
		guidance := knowledge.SearchResultsHeader
		if localStatus == localKnowledgeStatusOffline {
			guidance += " The person's own computer did not answer (offline), so these hits are the cloud library only; their notes on that computer were not searched."
		}
		if cloudStatus == localKnowledgeCloudStatusFailed {
			guidance += " The cloud knowledge base could not be read completely (" + cloudErr.Error() + "), so this page is incomplete."
		} else if cloudStatus == localKnowledgeCloudStatusSkipped {
			guidance += " The cloud knowledge base is not available on this service, so these hits are the person's own computer only."
		}
		return guidance
	case localStatus == localKnowledgeStatusOffline:
		return "The person's own computer did not answer, so their notes and saved memory were NOT searched. These are cloud-library hits only. Say that their computer was unreachable instead of concluding the information does not exist."
	case localStatus == localKnowledgeStatusFailed && localMessage != "":
		return "The search over the person's own computer failed (" + localMessage + "), so their notes and saved memory were NOT searched. Say the search failed instead of concluding the information does not exist."
	case other && localStatus == localKnowledgeStatusAnswered:
		// Nothing anywhere. If the local half answered on a computer that is
		// not confirmed to be the person's own, this empty page is that
		// computer's library and nothing more: the person asked about their
		// own notes, and those were not read.
		return localKnowledgeOtherComputerEmptyText(senderMachine, answeringMachine)
	case cloudStatus == localKnowledgeCloudStatusFailed && cloudErr != nil:
		return "The cloud knowledge base could not be read (" + cloudErr.Error() + "). Say the search failed instead of concluding the information does not exist."
	case cloudStatus == localKnowledgeCloudStatusSkipped:
		return "The cloud knowledge base is not available on this service, so it was NOT searched; only the person's own computer was searched. Say the cloud library is unavailable instead of concluding the information does not exist."
	default:
		return knowledge.EmptySearchResultMessage
	}
}

// localKnowledgeAnsweredElsewhere reports that the library that was read is
// not the one of the computer the person is talking from. A turn the service
// resumed carries no sender machine at all; the bridge then answers on
// whichever computer of the account is online, and that computer holds
// another library (2026-12-12: the bot read another Windows machine's
// library and told the person their own notes held no Mac mini address).
func localKnowledgeAnsweredElsewhere(senderMachine, answeringMachine string) bool {
	answeringMachine = strings.TrimSpace(answeringMachine)
	if answeringMachine == "" {
		return false
	}
	senderMachine = strings.TrimSpace(senderMachine)
	return senderMachine == "" || senderMachine != answeringMachine
}

// localKnowledgeOtherComputerEmptyText says what an empty page from another
// computer means. The person asked about their own notes; this page is
// another computer's library, so it cannot answer that question.
func localKnowledgeOtherComputerEmptyText(senderMachine, answeringMachine string) string {
	senderMachine = strings.TrimSpace(senderMachine)
	answeringMachine = strings.TrimSpace(answeringMachine)
	if senderMachine == "" {
		return "Nothing was found in the knowledge library of computer " + answeringMachine + ". This turn did not record which computer the person is talking from, so this library cannot be confirmed to be the one in front of them; their own notes may hold the answer and were NOT searched. Name the computer that was searched and do not conclude that the information does not exist."
	}
	return "Nothing was found in the knowledge library of computer " + answeringMachine + ", which is NOT the computer the person is talking from (" + senderMachine + "); the computer in front of them was NOT searched, so their own notes may hold the answer. Say which computer was searched and do not conclude that the information does not exist."
}

// localKnowledgeCloudSearchEnabled reports whether the cloud library can be
// searched at all. Tests and a store-less srv leave it unwired.
func localKnowledgeCloudSearchEnabled() bool {
	return localKnowledgeCloudSearch != nil
}

// localKnowledgeDescribeOwners names the identities the cloud search uses,
// for diagnostics that must not leak the ids into the model context.
func localKnowledgeDescribeOwners(request agentruntime.TurnRequest) string {
	owners := localKnowledgeCloudOwners(request)
	parts := make([]string, 0, len(owners))
	for _, owner := range owners {
		parts = append(parts, fmt.Sprintf("%s/%s", owner.tenantID, owner.userID))
	}
	return strings.Join(parts, ", ")
}
