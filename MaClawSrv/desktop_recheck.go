package main

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// desktopMachineConditionClass is the blocker class for a step that could not
// reach a machine that may come back on its own.
//
// The class names a condition, not a fault of the method: the person's own
// computer was closed or asleep, or a private address on their network could
// not be reached. A duty parked on this waits for the machine and checks
// itself; it does not wait for the person to type.
const desktopMachineConditionClass = "person_machine_unreachable"

// desktopPrivateTargetRe finds an address on the person's own network and,
// when the text carries one, its port.
//
// A cloud desktop is a public machine: it can never open 192.168.x.x or 10.x
// on the person's own network by itself. A step that times out on a private
// address therefore says the probe took the wrong route, not that the
// machine at the other end is off — the private network is only reachable
// through the relay in the person's own computer.
//
// (2026-12-13: the Mac mini training probed 192.168.1.155 straight from the
// cloud, read the timeout as "the machine did not answer", and parked the
// task on the person's words while the relay tunnel to that same machine sat
// open on their Windows box.)
var desktopPrivateTargetRe = regexp.MustCompile(`(?:^|[^0-9])((?:10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}|192\.168\.[0-9]{1,3}\.[0-9]{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}))(?::([0-9]{1,5}))?(?:[^0-9]|$)`)

// desktopTargetPortRe names the port in words: "connect to host 192.168.1.155
// port 22". The word boundary keeps "report 22" from being read as a port.
var desktopTargetPortRe = regexp.MustCompile(`\bport[ =:]+([0-9]{1,5})`)

// desktopMachineTimeoutWords are the words that say the probe ran out of
// time or could not get there.
var desktopMachineTimeoutWords = []string{"timeout", "timed out", "unreachable", "no route", "not reachable", "超时", "不可达"}

// desktopMachineConditionForStep names the machine condition a failed step
// ran into, and the machine it was about.
//
// The address matters as much as the condition: the check that comes later
// asks the person's own computer whether that exact machine is back, so the
// duty is only woken when the machine really answers.
func desktopMachineConditionForStep(action, out string, err error) (string, string) {
	if strings.TrimSpace(action) != "bash" {
		return "", ""
	}
	text := out
	if err != nil {
		text = text + "\n" + err.Error()
	}
	focus := desktopMachineTimeoutFocus(text)
	if focus < 0 {
		return "", ""
	}
	host, port := desktopMachineConditionTarget(text, focus)
	if host == "" {
		return "", ""
	}
	target := host
	if port > 0 {
		target = host + ":" + strconv.Itoa(port)
	}
	return desktopMachineConditionClass, target
}

// desktopMachineTimeoutFocus is where the failure is described in the text.
func desktopMachineTimeoutFocus(text string) int {
	low := strings.ToLower(text)
	for _, word := range desktopMachineTimeoutWords {
		if at := strings.Index(low, word); at >= 0 {
			return at
		}
	}
	return -1
}

// desktopMachineConditionTarget reads the private address the failure was
// about.
//
// The address that matters is the one the failure names, not the first one in
// the text: one probe can touch several addresses (the gateway and the
// machine behind it), and the check that comes later has to dial the machine
// that did not answer.
func desktopMachineConditionTarget(text string, focus int) (string, int) {
	matches := desktopPrivateTargetRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return "", 0
	}
	best := matches[0]
	bestDist := -1
	for _, m := range matches {
		dist := focus - m[0]
		if dist < 0 {
			dist = -dist
		}
		if bestDist < 0 || dist < bestDist {
			best, bestDist = m, dist
		}
	}
	if len(best) < 6 || best[2] < 0 {
		return "", 0
	}
	host := text[best[2]:best[3]]
	port := 0
	if best[4] >= 0 && best[5] >= 0 {
		port, _ = strconv.Atoi(text[best[4]:best[5]])
	} else {
		tail := text[best[3]:]
		if len(tail) > 120 {
			tail = tail[:120]
		}
		if m := desktopTargetPortRe.FindStringSubmatch(tail); m != nil {
			port, _ = strconv.Atoi(m[1])
		}
	}
	return host, port
}

// desktopTargetHostPort reads the address the duty recorded.
func desktopTargetHostPort(target string) (string, int) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", 0
	}
	if at := strings.LastIndex(target, ":"); at > 0 {
		if port, err := strconv.Atoi(target[at+1:]); err == nil {
			return target[:at], port
		}
	}
	return target, 0
}

// installDesktopBlockerRecheckClock handles the machine-condition wakeup.
//
// It is installed last so it sees every wakeup before the other handlers do.
func installDesktopBlockerRecheckClock(svc *agentservice.Service) {
	if svc == nil {
		return
	}
	prev := svc.CommitmentWakeupHandler
	svc.CommitmentWakeupHandler = func(ctx context.Context, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
		if strings.TrimSpace(wakeup.Reason) == agentservice.CommitmentBlockerRecheckReason {
			return desktopHandleBlockerRecheck(ctx, svc, c, wakeup)
		}
		if prev != nil {
			return prev(ctx, c, wakeup)
		}
		return nil
	}
}

// desktopHandleBlockerRecheck re-checks the machine a duty is waiting on.
//
// The check travels the route the work would: the person's own computer,
// through the relay. A check from the cloud desktop would say the opposite
// of the truth, because a cloud machine can never reach a private address.
type desktopConditionRecheckHandler func(context.Context, *agentservice.Service, agentservice.Commitment, desktopRecheckPayload) error

// desktopConditionRecheckHandlers is the one registry of self-checking
// condition kinds. A new wait that can clear by itself joins here instead
// of adding another branch that half the paths forget.
var desktopConditionRecheckHandlers = map[string]desktopConditionRecheckHandler{
	agentservice.CommitmentConditionMachine:        desktopHandleMachineRecheck,
	agentservice.CommitmentConditionDesktopBusy:    desktopHandleDesktopBusyRecheck,
	agentservice.CommitmentConditionDesktopOffline: desktopHandleDesktopOfflineRecheck,
	agentservice.CommitmentConditionLLMCredential:  desktopHandleLLMCredentialRecheck,
}

func desktopHandleBlockerRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitRecheck {
		// The duty moved on (the person answered, or it finished): the
		// check is a no-op.
		return nil
	}
	var payload desktopRecheckPayload
	_ = json.Unmarshal([]byte(wakeup.Payload), &payload)
	desktopHydrateRecheckOwner(ctx, svc, c, &payload)
	kind := strings.TrimSpace(payload.ConditionKind)
	if kind == "" {
		// Older machine waits carried no condition_kind.
		kind = agentservice.CommitmentConditionMachine
	}
	handler, ok := desktopConditionRecheckHandlers[kind]
	if !ok {
		log.Printf("[desktop-recheck] unknown condition kind=%q commitment=%s", kind, c.ID)
		return nil
	}
	return handler(ctx, svc, c, payload)
}

// desktopHydrateRecheckOwner ensures desktopUserByInstance is populated for
// the commitment's instance before a condition recheck runs. After a maclawsrv
// restart the in-memory map is cold; without hydrating from the persisted
// instance metadata, desktop_offline and desktop_busy probes fall back to the
// service principal ("no docker service is assigned to this user") and falsely
// give up even while the bot's container is online (Bot 1, 2026-12-28 20:33).
func desktopHydrateRecheckOwner(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload *desktopRecheckPayload) {
	if svc == nil || payload == nil {
		return
	}
	instanceID := strings.TrimSpace(payload.InstanceID)
	if instanceID == "" {
		instanceID = strings.TrimSpace(c.BotID)
	}
	if instanceID == "" {
		return
	}
	if _, ok := desktopAccountForInstance(instanceID); ok {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	p := agentservice.Principal{
		TenantID: strings.TrimSpace(c.TenantID),
		UserID:   strings.TrimSpace(c.UserID),
	}
	inst, err := svc.GetInstance(ctx, p, instanceID)
	if (err != nil || inst == nil) && strings.TrimSpace(c.BotID) != "" {
		if list, listErr := svc.ListInstances(ctx, p); listErr == nil {
			wantBot := strings.TrimSpace(c.BotID)
			for i := range list {
				if strings.TrimSpace(list[i].ID) == wantBot ||
					strings.TrimSpace(list[i].Metadata[desktopBotMetadataKey]) == wantBot {
					inst = &list[i]
					err = nil
					break
				}
			}
		}
	}
	if err != nil || inst == nil {
		return
	}
	if strings.TrimSpace(payload.InstanceID) == "" || strings.TrimSpace(payload.InstanceID) != strings.TrimSpace(inst.ID) {
		payload.InstanceID = strings.TrimSpace(inst.ID)
	}
	rememberDesktopOwner(inst.ID, inst.Metadata, c.UserID, c.TenantID)
}

func desktopHandleMachineRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload desktopRecheckPayload) error {
	cleared, detail := desktopMachineConditionCleared(ctx, c, payload)
	if cleared {
		log.Printf("[desktop-recheck] machine is back commitment=%s blocker=%s", c.ID, payload.Blocker)
		return svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "刚才那台机器现在能连上了，接着做。")
	}
	attempt, planned, err := svc.ScheduleMachineCheck(ctx, c.ID, payload.Blocker, payload.InstanceID, payload.Target)
	if err != nil {
		log.Printf("[desktop-recheck] schedule commitment=%s failed: %v", c.ID, err)
		return err
	}
	if !planned {
		log.Printf("[desktop-recheck] giving up commitment=%s blocker=%s detail=%s", c.ID, payload.Blocker, detail)
		return svc.FallbackCommitmentToPerson(ctx, c.ID, "我一直没能连上那台机器（"+detail+"）。你确认一下它开着、和你这台电脑在同一个网段，我就接着做。")
	}
	log.Printf("[desktop-recheck] still waiting commitment=%s blocker=%s attempt=%d detail=%s", c.ID, payload.Blocker, attempt, detail)
	return nil
}

// desktopHandleDesktopBusyRecheck checks whether the person has finished
// using the bot's desktop. While they are still there the duty keeps
// checking; once the desktop is free it continues without a typed reply.
func desktopHandleDesktopBusyRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload desktopRecheckPayload) error {
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitRecheck {
		return nil
	}
	if desktopBusyConditionCleared(ctx, c, payload) {
		log.Printf("[desktop-recheck] desktop is free commitment=%s", c.ID)
		return svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "桌面现在空出来了，接着做。")
	}
	attempt, planned, err := svc.ScheduleDesktopBusyCheck(ctx, c.ID, payload.Blocker, payload.InstanceID)
	if err != nil {
		log.Printf("[desktop-recheck] desktop busy schedule commitment=%s failed: %v", c.ID, err)
		return err
	}
	if !planned {
		log.Printf("[desktop-recheck] desktop busy giving up commitment=%s", c.ID)
		return svc.FallbackCommitmentToPerson(ctx, c.ID, agentservice.CommitmentDesktopBusyFallbackAsk)
	}
	log.Printf("[desktop-recheck] desktop still busy commitment=%s attempt=%d", c.ID, attempt)
	return nil
}

// desktopBusyConditionCleared reports whether nobody is holding the desktop
// for this person any more.
//
// The question is read from the same two sources the step guard uses: the
// ownership pin (desktopPersonInstance) and the supervisor's own state
// (desktopPersonPresent) for the account that owns this instance's display.
// A commitment's UserID may be the service principal, while an isolated bot's
// supervisor state is keyed by owner+bot, so the instance binding is resolved
// first.
func desktopBusyConditionCleared(ctx context.Context, c agentservice.Commitment, payload desktopRecheckPayload) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	tenantID := strings.TrimSpace(c.TenantID)
	userID := strings.TrimSpace(c.UserID)
	instanceID := strings.TrimSpace(payload.InstanceID)
	if account, ok := desktopAccountForInstance(instanceID); ok {
		userID = account.UserID
		if strings.TrimSpace(account.TenantID) != "" {
			tenantID = account.TenantID
		}
	}
	scope := agentruntime.Scope{
		TenantID:   tenantID,
		UserID:     userID,
		InstanceID: instanceID,
		SessionID:  c.SessionID,
	}
	if _, held := desktopPersonInstanceID(scope); held {
		return false
	}
	if present, _ := desktopPersonPresent(ctx, scope); present {
		return false
	}
	return true
}

// desktopOfflineConditionCleared reports whether the bot's remote desktop is
// reachable again. Resolves the isolated desktop account binding first so
// Hub/supervisor reconnect probes use the bot's real desktop owner account
// rather than the service principal. Swappable in tests.
var desktopOfflineConditionCleared = func(ctx context.Context, c agentservice.Commitment, payload desktopRecheckPayload) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithTimeout(ctx, desktopRecheckProbeBudget)
	defer cancel()
	tenantID := strings.TrimSpace(c.TenantID)
	userID := strings.TrimSpace(c.UserID)
	instanceID := strings.TrimSpace(payload.InstanceID)
	if account, ok := desktopAccountForInstance(instanceID); ok {
		userID = account.UserID
		if strings.TrimSpace(account.TenantID) != "" {
			tenantID = account.TenantID
		}
	}
	scope := agentruntime.Scope{
		TenantID:   tenantID,
		UserID:     userID,
		InstanceID: instanceID,
		SessionID:  c.SessionID,
	}
	return strings.TrimSpace(desktopOutageReconnect(rctx, scope)) == ""
}

// desktopHandleDesktopOfflineRecheck checks whether an unreachable remote
// desktop has come back online. Once reachable, it continues the duty without
// waiting for a human message.
func desktopHandleDesktopOfflineRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload desktopRecheckPayload) error {
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitRecheck {
		return nil
	}
	if desktopOfflineConditionCleared(ctx, c, payload) {
		log.Printf("[desktop-recheck] remote desktop is back online commitment=%s", c.ID)
		return svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "远程桌面已经重新连上了，接着做刚才未完成的任务。")
	}
	attempt, planned, err := svc.ScheduleDesktopOfflineCheck(ctx, c.ID, payload.Blocker, payload.InstanceID)
	if err != nil {
		log.Printf("[desktop-recheck] desktop offline schedule commitment=%s failed: %v", c.ID, err)
		return err
	}
	if !planned {
		log.Printf("[desktop-recheck] desktop offline giving up commitment=%s", c.ID)
		return svc.FallbackCommitmentToPerson(ctx, c.ID, agentservice.CommitmentDesktopOfflineFallbackAsk)
	}
	log.Printf("[desktop-recheck] remote desktop still offline commitment=%s attempt=%d", c.ID, attempt)
	return nil
}

// desktopLLMCredentialConditionCleared reports whether the user's LLM config
// has been updated since the commitment parked (e.g., GUI re-login or API key
// sync). Swappable in tests.
var desktopLLMCredentialConditionCleared = func(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload desktopRecheckPayload) bool {
	if svc == nil {
		return false
	}
	cfg, err := svc.GetRawUserConfig(ctx, agentservice.Principal{TenantID: c.TenantID, UserID: c.UserID})
	if err != nil || cfg == nil {
		return false
	}
	if !agentservice.ValidateAppConfig(cfg.AppConfig).Valid {
		return false
	}
	parkedUnix, err := strconv.ParseInt(strings.TrimSpace(payload.ParkedAt), 10, 64)
	if err != nil || parkedUnix <= 0 {
		return false
	}
	return cfg.UpdatedAt.UTC().Unix() > parkedUnix
}

// desktopHandleLLMCredentialRecheck checks whether the user's LLM credentials
// have recovered since the duty parked. GUI updates also trigger immediate
// resumption via UpdateUserConfig -> ResumeLLMCredentialCommitmentsForUser;
// this periodic check acts as a durable safety net.
func desktopHandleLLMCredentialRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, payload desktopRecheckPayload) error {
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitRecheck {
		return nil
	}
	if desktopLLMCredentialConditionCleared(ctx, svc, c, payload) {
		log.Printf("[desktop-recheck] llm credential recovered commitment=%s", c.ID)
		return svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "模型服务凭证已恢复，接着做刚才中断的任务。")
	}
	attempt, planned, err := svc.ScheduleLLMCredentialCheck(ctx, c.ID, payload.Blocker, payload.InstanceID)
	if err != nil {
		log.Printf("[desktop-recheck] llm credential schedule commitment=%s failed: %v", c.ID, err)
		return err
	}
	if !planned {
		log.Printf("[desktop-recheck] llm credential giving up commitment=%s", c.ID)
		return svc.FallbackCommitmentToPerson(ctx, c.ID, agentservice.CommitmentLLMCredentialFallbackAsk)
	}
	log.Printf("[desktop-recheck] llm credential still unavailable commitment=%s attempt=%d", c.ID, attempt)
	return nil
}

// desktopRecheckProbeBudget is how long one machine check may take.
//
// It is shorter than the wakeup handler's own budget on purpose: the probe
// has to come back with a verdict (the machine is there, or it is not) so
// the handler can plan the next check or ask the person. A probe that is cut
// off half-way leaves the duty waiting for an answer it never got.
const desktopRecheckProbeBudget = 30 * time.Second

// desktopRecheckPayload is what a machine-condition check needs to know.
type desktopRecheckPayload struct {
	ConditionKind string `json:"condition_kind"`
	Blocker       string `json:"blocker"`
	Attempt       string `json:"attempt"`
	InstanceID    string `json:"instance_id"`
	TenantID      string `json:"tenant_id"`
	UserID        string `json:"user_id"`
	SessionID     string `json:"session_id"`
	Target        string `json:"target"`
	ParkedAt      string `json:"parked_at"`
}

// desktopMachineConditionCleared asks whether the machine the duty needs is
// really back.
//
// The check travels the person's own computers, because a cloud machine can
// never see a private address. When the duty recorded the address it was
// about, the question is exact: can one of those computers dial that
// address? Only a real dial answers it. Without an address the weaker
// question is asked — is the person's computer there at all.
func desktopMachineConditionCleared(ctx context.Context, c agentservice.Commitment, payload desktopRecheckPayload) (bool, string) {
	scope := agentruntime.Scope{
		TenantID:   c.TenantID,
		UserID:     c.UserID,
		InstanceID: strings.TrimSpace(payload.InstanceID),
		SessionID:  c.SessionID,
	}
	// The probe has to answer INSIDE the wakeup handler's budget (45s): a
	// probe that is cut off mid-dial returns no verdict at all, and the
	// duty then waits another whole cycle for an answer it could have
	// had. Thirty seconds is enough for a dial on the person's own
	// network and leaves the handler time to write the next check.
	rctx, cancel := context.WithTimeout(ctx, desktopRecheckProbeBudget)
	defer cancel()
	host, port := desktopTargetHostPort(payload.Target)
	if host == "" {
		if _, err := localRelayCall(rctx, scope, "status", nil); err != nil {
			if localrelay.CodeOf(err) == localrelay.CodeOffline {
				return false, "你的电脑现在还没连上"
			}
			return false, strings.TrimSpace(err.Error())
		}
		return true, ""
	}
	if port <= 0 {
		port = 22
	}
	// The person may have several computers on different networks, so
	// every one of them is asked: the machine is back when one of them
	// can reach it. A computer that cannot reach it does not hold the
	// duty back when another one can.
	report, err := localRelayFindHost(rctx, scope, map[string]any{"host": host, "port": port})
	if err != nil {
		if localrelay.CodeOf(err) == localrelay.CodeOffline {
			return false, "你的电脑现在还没连上"
		}
		return false, strings.TrimSpace(err.Error())
	}
	for _, line := range strings.Split(report, "\n") {
		if strings.Contains(line, "CAN REACH") {
			return true, ""
		}
	}
	return false, "那台机器现在还连不上"
}
