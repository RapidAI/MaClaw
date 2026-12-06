package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/RapidAI/CodeClaw/hub/internal/auth"
	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

// mobileBotRunner runs one question on one of the person's own bots.
//
// The mobile assistant can hand a question to a bot: the client sends the
// bot id with the question (「让张三 …」). The bot runs it with its own
// instance, its tools and its memory, and the answer comes back over the
// same SSE the assistant's own answers use — the phone needs no second
// kind of turn.
//
// The bot path is the bot's own pipeline: one message in, one reply out.
// There is no token stream, so the answer arrives as one delta when the run
// finishes. An interface, so the mobile handlers can be tested without a
// MaClawSrv.
type mobileBotRunner interface {
	PostMessagePhaseIn(ctx context.Context, tenantID, userID, botID, content, phase, clientMessageID, continueSession string) (botmgmt.Reply, error)
	// BotsForUser lists the bots the person owns. The mobile path checks
	// the target against it before the run starts: a bot id from another
	// account must not reach the pipeline at all.
	BotsForUser(ctx context.Context, tenantID, userID string) ([]botmgmt.Bot, error)
}

// errMobileBotUnavailable means the Hub has no bot service wired (a Hub
// without bots, or a test without a runner).
var errMobileBotUnavailable = errors.New("bot service unavailable")

// mobileBotLookup finds the bot the person addressed.
//
// The list is the person's own: a bot id that is not in it is somebody
// else's bot, and the answer is a clean 404 — not a run against a bot the
// person may not use.
func mobileBotLookup(ctx context.Context, runner mobileBotRunner, principal *auth.ViewerPrincipal, botID string) (botmgmt.Bot, error) {
	if runner == nil {
		return botmgmt.Bot{}, errMobileBotUnavailable
	}
	bots, err := runner.BotsForUser(ctx, principal.TenantID, mobilePrincipalOwnerID(principal))
	if err != nil {
		return botmgmt.Bot{}, err
	}
	for _, bot := range bots {
		if bot.ID == botID {
			return bot, nil
		}
	}
	return botmgmt.Bot{}, botmgmt.ErrNotFound
}

// mobileBotName is the name the person knows the bot by.
func mobileBotName(bot botmgmt.Bot) string {
	if name := strings.TrimSpace(bot.Name); name != "" {
		return name
	}
	return strings.TrimSpace(bot.ID)
}

// mobileBotAnswerText is what the bot said: the text meant for the person,
// or the plain reply text when the instance answered with that.
func mobileBotAnswerText(reply botmgmt.Reply) string {
	if text := strings.TrimSpace(reply.SendToUser); text != "" {
		return text
	}
	return strings.TrimSpace(reply.Text)
}

// mobileBotRun asks the bot and returns what it said.
//
// clientMessageID is the per-turn key of the phone's turn: the same key
// asks the same question again instead of starting a second run, so a
// phone that lost the answer can fall back to the job route without
// paying for the work twice.
//
// continueSession is the bot id: the question is a new message in that
// bot's own conversation, not a follow-up somewhere else. The bot keeps
// the context of the earlier questions asked from this phone.
func mobileBotRun(ctx context.Context, runner mobileBotRunner, principal *auth.ViewerPrincipal, botID, query, clientMessageID string) (string, error) {
	if runner == nil {
		return "", errMobileBotUnavailable
	}
	reply, err := runner.PostMessagePhaseIn(
		ctx,
		principal.TenantID,
		mobilePrincipalOwnerID(principal),
		botID,
		query,
		"",
		clientMessageID,
		botID,
	)
	if err != nil {
		return "", err
	}
	return mobileBotAnswerText(reply), nil
}

// mobileBotErrorMessage is what the phone is told when the bot could not
// answer.
//
// The bot pipeline answers with a message meant for the person (the desktop
// is busy, the node is offline). Those say more than a generic failure, so
// a short one is passed through; a long or internal one is not.
func mobileBotErrorMessage(err error) string {
	if err == nil {
		return "the bot could not answer"
	}
	msg := strings.TrimSpace(err.Error())
	switch {
	case errors.Is(err, botmgmt.ErrNotFound):
		return "bot not found"
	case errors.Is(err, botmgmt.ErrDisabled):
		return "bot feature is disabled for this account"
	case errors.Is(err, errMobileBotUnavailable):
		return "bot service unavailable"
	}
	if msg == "" {
		return "the bot could not answer"
	}
	if runes := []rune(msg); len(runes) > 120 {
		return "the bot could not answer"
	}
	return msg
}

// mobileWriteBotLookupError answers a bot target that does not belong to
// the person (or an account without bots).
func mobileWriteBotLookupError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, botmgmt.ErrNotFound):
		writeError(w, http.StatusNotFound, "BOT_NOT_FOUND", "bot not found")
	case errors.Is(err, botmgmt.ErrDisabled):
		writeError(w, http.StatusForbidden, "BOT_DISABLED", "bot feature is disabled for this account")
	case errors.Is(err, errMobileBotUnavailable):
		writeError(w, http.StatusServiceUnavailable, "BOT_UNAVAILABLE", "bot service unavailable")
	default:
		writeError(w, http.StatusServiceUnavailable, "BOT_UNAVAILABLE", "bot service unavailable")
	}
}

// mobileBotTurnCarriesAttachment says whether a bot turn would carry an
// attachment.
//
// The bot's pipeline takes one message of text: a bound draft or a
// recording would be dropped on the way, and the person would believe
// their document had been read. Refuse instead of pretending.
func mobileBotTurnCarriesAttachment(documentID, recordingID string) bool {
	return strings.TrimSpace(documentID) != "" || strings.TrimSpace(recordingID) != ""
}

// mobileHandleBotTurn answers a question that was addressed to one of the
// person's own bots.
//
// The branch sits before the web search: a question for a bot is not a web
// search, and a search failure must not swallow it. The answer travels the
// same road as the assistant's own — SSE for a phone that watches, a
// background job for a phone that does not.
func mobileHandleBotTurn(
	w http.ResponseWriter,
	r *http.Request,
	principal *auth.ViewerPrincipal,
	runner mobileBotRunner,
	req mobileSearchRequest,
) {
	botID := strings.TrimSpace(req.BotID)
	if runner == nil {
		writeError(w, http.StatusServiceUnavailable, "BOT_UNAVAILABLE", "bot service unavailable")
		return
	}
	bot, err := mobileBotLookup(r.Context(), runner, principal, botID)
	if err != nil {
		mobileWriteBotLookupError(w, err)
		return
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "INVALID_INPUT", "query is required")
		return
	}
	if mobileBotTurnCarriesAttachment(req.DocumentID, req.RecordingID) {
		writeError(w, http.StatusBadRequest, "BOT_ATTACHMENT_UNSUPPORTED", "a bot turn cannot carry an attachment yet")
		return
	}

	if req.Async {
		job, err := mobileEnqueueAgentJobFromSearch(r, principal, nil, runner, req, &bot)
		if err != nil {
			mobileWriteAgentJobEnqueueError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, mobileAgentJobAcceptedPayload(job, principal, query))
		return
	}

	if req.Stream {
		if err := mobileStreamBotAnswer(r, w, principal, runner, bot, query, req.SessionID, req.ClientMessageID); err != nil {
			mobileWriteSearchSSEError(w, "MOBILE_BOT_FAILED", "the bot could not answer")
		}
		return
	}

	answer, err := mobileBotRun(r.Context(), runner, principal, bot.ID, query, req.ClientMessageID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "MOBILE_BOT_FAILED", mobileBotErrorMessage(err))
		return
	}
	if strings.TrimSpace(answer) == "" {
		writeError(w, http.StatusBadGateway, "MOBILE_BOT_FAILED", "the bot did not answer")
		return
	}
	mobileRecordSessionTurnForBot(
		principal.TenantID,
		mobilePrincipalOwnerID(principal),
		req.SessionID,
		query,
		answer,
		nil,
		bot.ID,
		mobileBotName(bot),
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"answer":    answer,
		"query":     query,
		"status":    "ready",
		"agent":     true,
		"bot_id":    bot.ID,
		"bot_name":  mobileBotName(bot),
		"tenant_id": principal.TenantID,
		"user_id":   principal.UserID,
	})
}

// mobileStreamBotAnswer runs the question on the bot and streams the answer
// back the way the assistant's own answers come.
//
// The meta frame goes out before the bot runs, so the phone sees the turn
// start right away instead of waiting on a silent connection: a desktop
// agent can take a while, and a person watching a spinner learns nothing.
//
// The bot has no token stream, so the answer arrives as one chunk of
// deltas when the run ends. The phone shows it as it would any other
// answer.
func mobileStreamBotAnswer(
	r *http.Request,
	w http.ResponseWriter,
	principal *auth.ViewerPrincipal,
	runner mobileBotRunner,
	bot botmgmt.Bot,
	query string,
	sessionID string,
	clientMessageID string,
) error {
	ownerID := mobilePrincipalOwnerID(principal)
	mode := "maclaw_bot"
	botName := mobileBotName(bot)
	meta := mobileSearchBasePayload(principal, query, nil, mode, "")
	meta["agent"] = true
	meta["bot_id"] = bot.ID
	meta["bot_name"] = botName
	flusher, err := mobileBeginSearchSSE(w, meta)
	if err != nil {
		// No flusher: the answer is one payload.
		answer, runErr := mobileBotRun(r.Context(), runner, principal, bot.ID, query, clientMessageID)
		if runErr != nil {
			return runErr
		}
		if strings.TrimSpace(answer) == "" {
			return fmt.Errorf("the bot did not answer")
		}
		mobileRecordSessionTurnForBot(principal.TenantID, ownerID, sessionID, query, answer, nil, bot.ID, botName)
		payload := mobileSearchBasePayload(principal, query, nil, mode, "")
		payload["answer"] = answer
		payload["agent"] = true
		payload["bot_id"] = bot.ID
		payload["bot_name"] = botName
		mobileWriteSearchSSE(w, payload)
		return nil
	}
	answer, runErr := mobileBotRun(r.Context(), runner, principal, bot.ID, query, clientMessageID)
	if runErr != nil {
		mobileEmitSSEClientError(w, flusher, "MOBILE_BOT_FAILED", mobileBotErrorMessage(runErr))
		return nil
	}
	if strings.TrimSpace(answer) == "" {
		mobileEmitSSEClientError(w, flusher, "MOBILE_BOT_FAILED", "the bot did not answer")
		return nil
	}
	// The turn belongs to the assistant session like any other turn: the
	// phone reads the transcript back from there.
	mobileRecordSessionTurnForBot(principal.TenantID, ownerID, sessionID, query, answer, nil, bot.ID, botName)
	mobileWriteAnswerDeltas(w, flusher, answer)
	payload := mobileSearchBasePayload(principal, query, nil, mode, "")
	payload["answer"] = answer
	payload["agent"] = true
	payload["bot_id"] = bot.ID
	payload["bot_name"] = botName
	mobileFinishSearchSSE(w, flusher, payload)
	return nil
}
