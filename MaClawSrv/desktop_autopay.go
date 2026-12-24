package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

const (
	desktopAutoPayConfirmContext   = "autopay-confirm;"
	desktopAutoPaySecretContext    = "autopay-secret;"
	desktopAutoPayRetentionContext = "autopay-retention;"
)

var (
	// desktopShoppingHostRe matches URLs/hostnames structurally (domain tokens,
	// not natural-language keywords) so navigate/current-URL site detection
	// works in any language.
	desktopShoppingHostRe = regexp.MustCompile(`(?i)(?:^|[\./])(jd\.com|taobao\.com|tmall\.com|pinduoduo\.com|yangkeduo\.com|suning\.com|vip\.com|meituan\.com|ele\.me|amazon\.(?:com|cn|co\.jp|co\.uk)|rakuten\.co\.jp|walmart\.com|ebay\.com|shopee\.[a-z.]+|lazada\.[a-z.]+)(?:/|$)`)
)

type desktopIntakeAutoPaySignal struct {
	ShoppingIntent bool
	ShoppingSite   string
	AutoPayChoice  string
	PayRetention   string
	RecordedAt     time.Time
}

var (
	desktopIntakeAutoPayMu     sync.Mutex
	desktopIntakeAutoPayByInst = map[string]desktopIntakeAutoPaySignal{}
)

// desktopRecordIntakeAutoPay stores the multilingual semantic shopping/auto-pay
// classification produced by BotIntake so desktopInitTurnAutoPay never relies
// on keyword regexes.
func desktopRecordIntakeAutoPay(_ agentservice.Principal, instanceID string, out agentservice.BotIntake) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	sig := desktopIntakeAutoPaySignal{
		ShoppingIntent: out.ShoppingIntent,
		ShoppingSite:   normalizePayVaultSite(out.ShoppingSite),
		AutoPayChoice:  strings.ToLower(strings.TrimSpace(out.AutoPayChoice)),
		PayRetention:   strings.ToLower(strings.TrimSpace(out.PayRetention)),
		RecordedAt:     desktopAutoPayNow(),
	}
	if !sig.ShoppingIntent && sig.ShoppingSite == "" && sig.AutoPayChoice == "" && sig.PayRetention == "" {
		return
	}
	desktopIntakeAutoPayMu.Lock()
	desktopIntakeAutoPayByInst[instanceID] = sig
	desktopIntakeAutoPayMu.Unlock()
}

func desktopConsumeIntakeAutoPay(instanceID string) (desktopIntakeAutoPaySignal, bool) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return desktopIntakeAutoPaySignal{}, false
	}
	desktopIntakeAutoPayMu.Lock()
	defer desktopIntakeAutoPayMu.Unlock()
	sig, ok := desktopIntakeAutoPayByInst[instanceID]
	if !ok {
		return desktopIntakeAutoPaySignal{}, false
	}
	delete(desktopIntakeAutoPayByInst, instanceID)
	if desktopAutoPayNow().Sub(sig.RecordedAt) > 2*time.Minute {
		return desktopIntakeAutoPaySignal{}, false
	}
	return sig, true
}

func desktopActionIndicatesShopping(action string, args map[string]any) bool {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "shop_pick", "shop_buy", "shop_checkout", "shop_submit", "shop_pay":
		return true
	case "navigate":
		return desktopShoppingHostRe.MatchString(desktopArg(args, "url"))
	default:
		return false
	}
}

// parseAutoPayConfirmAnswer parses either the structured semantic enum from
// BotIntake ("enable"/"disable") or an exact UI button choice label. Free-text
// multilingual replies are classified semantically by BotIntake instead of
// keyword matching.
func parseAutoPayConfirmAnswer(text string) (enabled bool, decided bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "enable", "开启自动支付":
		return true, true
	case "disable", "手动支付（下单前让我确认）", "手动支付":
		return false, true
	default:
		return false, false
	}
}

// desktopExtractShoppingSiteFromURL extracts a canonical shopping domain from a
// URL/hostname token (structural, language-independent). Natural-language site
// names in any language are normalized by BotIntake into shopping_site.
func desktopExtractShoppingSiteFromText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if m := desktopShoppingHostRe.FindStringSubmatch(text); len(m) >= 2 {
		return normalizePayVaultSite(m[1])
	}
	return ""
}

func desktopCurrentShoppingSite(scope agentruntime.Scope, action string, args map[string]any) string {
	if s := normalizePayVaultSite(desktopArg(args, "site")); s != "" {
		return s
	}
	if strings.EqualFold(strings.TrimSpace(action), "navigate") {
		if m := desktopShoppingHostRe.FindStringSubmatch(desktopArg(args, "url")); len(m) >= 2 {
			return normalizePayVaultSite(m[1])
		}
	}
	if s := desktopInstanceShoppingSite(scope.InstanceID); s != "" {
		return s
	}
	if session := desktopAttachedBrowserSession(scope); session != nil {
		if cur := strings.TrimSpace(session.CurrentURL()); cur != "" {
			if m := desktopShoppingHostRe.FindStringSubmatch(cur); len(m) >= 2 {
				return normalizePayVaultSite(m[1])
			}
		}
	}
	return ""
}

func desktopPayVaultKeyForScope(scope agentruntime.Scope, site string) string {
	owner := desktopPayVaultOwner(scope)
	if strings.TrimSpace(site) == "" {
		site = desktopInstanceShoppingSite(scope.InstanceID)
	}
	return desktopPayVaultScopeKey(owner, site)
}

// desktopCapturePayVaultSecretFromMeta intercepts PAYMENT_PASSWORD carried in
// guiapp message metadata (bot_secret_name/bot_secret_value or
// bot_secret.PAYMENT_PASSWORD), encrypts and stores it in desktopPayVault
// (never putting it into bash env turn.secrets or logs), and removes the raw
// value from meta.
func desktopCapturePayVaultSecretFromMeta(scope agentruntime.Scope, meta map[string]string) bool {
	if meta == nil {
		return false
	}
	var value string
	var secretSite string
	if rawName := strings.TrimSpace(meta["bot_secret_name"]); rawName != "" {
		if parsedSite, ok := parsePaymentPasswordSecretName(rawName); ok {
			value = strings.TrimSpace(meta["bot_secret_value"])
			secretSite = parsedSite
			delete(meta, "bot_secret_value")
			delete(meta, "bot_secret_name")
		}
	}
	for k, v := range meta {
		if rest, ok := strings.CutPrefix(k, "bot_secret."); ok {
			if parsedSite, isPay := parsePaymentPasswordSecretName(rest); isPay {
				if value == "" {
					value = strings.TrimSpace(v)
				}
				if secretSite == "" {
					secretSite = parsedSite
				}
				delete(meta, k)
			}
		}
	}
	if value == "" {
		return false
	}
	site := secretSite
	if site == "" {
		site = desktopInstanceShoppingSite(scope.InstanceID)
	}
	if site != "" {
		desktopSetInstanceShoppingSite(scope.InstanceID, site)
	}
	vaultKey := desktopPayVaultKeyForScope(scope, site)
	if err := desktopPayVaultStore(vaultKey, value, ""); err != nil {
		return false
	}
	return true
}

// desktopInitTurnAutoPay initializes auto-pay state at the start of an execute
// turn:
//   - Scheduled run with meta["auto_pay"]=="true": enables run-scoped auto-pay
//     without asking the user.
//   - Answer to host-issued autopay-confirm / autopay-retention ask: records
//     the choice directly in host state so the flow never depends on the model.
//   - Brand-new interactive user turn (not answering an ask_user and not a
//     continuation): resets the instance's interactive auto-pay grant so every
//     new shopping intent must ask the user again.
func desktopInitTurnAutoPay(scope agentruntime.Scope, request agentruntime.TurnRequest, msgText string, meta map[string]string) {
	if meta != nil && strings.EqualFold(strings.TrimSpace(meta["bot_origin"]), "schedule") {
		ap := strings.TrimSpace(meta["auto_pay"])
		enabled := strings.EqualFold(ap, "true") || ap == "1"
		desktopSetRunAutoPay(scope.RunID, enabled, true)
		if site := normalizePayVaultSite(meta["auto_pay_site"]); site != "" {
			desktopSetInstanceShoppingSite(scope.InstanceID, site)
		}
		return
	}
	isAskReply := false
	pendingCtx := ""
	if meta != nil {
		if strings.TrimSpace(meta["bot_ask_run"]) != "" || strings.TrimSpace(meta["desktop_continuation"]) == "1" {
			isAskReply = true
		}
		if strings.TrimSpace(meta["bot_secret_name"]) != "" {
			isAskReply = true
		}
	}
	if execReq, ok := request.Input.(agentservice.ExecuteRequest); ok && execReq.Session.Metadata != nil {
		if strings.EqualFold(strings.TrimSpace(execReq.Session.Metadata["pending_ask_user"]), "true") {
			isAskReply = true
		}
		pendingCtx = strings.TrimSpace(execReq.Session.Metadata["pending_ask_user_context"])
	}
	// Structured client secret-fill confirmation token (non-localized protocol
	// identifier sent by guiapp / mbot-chat.js after /secret-fill).
	if strings.Contains(msgText, "PAYMENT_PASSWORD") {
		isAskReply = true
	}

	intakeSig, hasIntake := desktopConsumeIntakeAutoPay(scope.InstanceID)

	// Site comes from BotIntake's multilingual semantic normalization or a
	// structural URL host token, never from Chinese keyword matching.
	msgSite := intakeSig.ShoppingSite
	if msgSite == "" {
		msgSite = desktopExtractShoppingSiteFromText(msgText)
	}
	site := msgSite
	if site == "" {
		site = desktopInstanceShoppingSite(scope.InstanceID)
	}
	vaultKey := desktopPayVaultKeyForScope(scope, site)

	// 1. Semantic LLM auto-pay confirmation (works in any language) or exact UI choice button.
	if hasIntake && intakeSig.AutoPayChoice != "" {
		if enabled, decided := parseAutoPayConfirmAnswer(intakeSig.AutoPayChoice); decided {
			desktopSetInstanceAutoPay(scope.InstanceID, enabled)
			desktopSetInstanceShoppingIntent(scope.InstanceID, true)
			if site != "" {
				desktopSetInstanceShoppingSite(scope.InstanceID, site)
			}
			return
		}
	}
	if pendingCtx == desktopAutoPayConfirmContext || isAskReply || desktopInstanceHasShoppingIntent(scope.InstanceID) {
		if curState, _ := desktopAutoPayTurnState(scope); curState == "unset" || pendingCtx == desktopAutoPayConfirmContext {
			if enabled, decided := parseAutoPayConfirmAnswer(msgText); decided {
				desktopSetInstanceAutoPay(scope.InstanceID, enabled)
				desktopSetInstanceShoppingIntent(scope.InstanceID, true)
				if site != "" {
					desktopSetInstanceShoppingSite(scope.InstanceID, site)
				}
				return
			}
		}
	}

	// 2. Semantic LLM retention answer (any language) or exact UI retention button.
	if hasIntake && intakeSig.PayRetention != "" {
		if _, ok := normalizePayRetention(intakeSig.PayRetention); ok {
			_, _ = desktopPayVaultSetRetention(vaultKey, intakeSig.PayRetention)
			desktopSetInstanceShoppingIntent(scope.InstanceID, true)
			return
		}
	}
	if pendingCtx == desktopAutoPayRetentionContext {
		if _, ok := normalizePayRetention(msgText); ok {
			_, _ = desktopPayVaultSetRetention(vaultKey, msgText)
			desktopSetInstanceShoppingIntent(scope.InstanceID, true)
			return
		}
	}
	if vs := desktopPayVaultStatus(vaultKey); vs.HasPassword && vs.NeedsTTL {
		if _, ok := normalizePayRetention(msgText); ok {
			_, _ = desktopPayVaultSetRetention(vaultKey, msgText)
			return
		}
	}

	// 3. Brand-new interactive turn resets the previous turn's auto-pay grant
	//    and records any semantic shopping intent/site from BotIntake.
	if !isAskReply {
		desktopResetInstanceAutoPay(scope.InstanceID)
		hasShop := intakeSig.ShoppingIntent
		desktopSetInstanceShoppingIntent(scope.InstanceID, hasShop)
		if msgSite != "" {
			desktopSetInstanceShoppingSite(scope.InstanceID, msgSite)
		}
	} else {
		if intakeSig.ShoppingIntent {
			desktopSetInstanceShoppingIntent(scope.InstanceID, true)
		}
		if msgSite != "" {
			desktopSetInstanceShoppingSite(scope.InstanceID, msgSite)
		}
	}
}

// desktopAutoPayPrecheck mechanically enforces the auto-shopping confirmation
// sequence IMMEDIATELY once both shopping intent AND shopping site are confirmed
// (before searching/browsing/checkout, so the user can confirm and walk away):
//  1. Ask whether to enable auto-pay for this site (every new shopping intent)
//  2. If enabled and no valid password stored for this site -> show secure PAYMENT_PASSWORD card
//  3. Once password is stored with pending retention -> ask 一次/一天/一周/一月
//
// Scheduled runs (desktopUnattended) NEVER trigger this precheck.
func desktopAutoPayPrecheck(scope agentruntime.Scope, action string, args map[string]any) (string, bool) {
	if desktopUnattended(scope.InstanceID) {
		return "", false
	}
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "shop_autopay", "shop_readback", "shop_compare_offers", "notify_main", "report", "say", "finish":
		return "", false
	}
	if desktopActionIndicatesShopping(act, args) {
		desktopSetInstanceShoppingIntent(scope.InstanceID, true)
	}
	if !desktopInstanceHasShoppingIntent(scope.InstanceID) {
		return "", false
	}
	site := desktopCurrentShoppingSite(scope, act, args)
	if site != "" {
		desktopSetInstanceShoppingSite(scope.InstanceID, site)
	}
	// Wait until the shopping site is confirmed so we check the right site's
	// saved password immediately once the site is known.
	if site == "" {
		return "", false
	}
	turnState, scheduled := desktopAutoPayTurnState(scope)
	if scheduled {
		return "", false
	}
	siteLabel := payVaultSiteLabel(site)
	vaultKey := desktopPayVaultKeyForScope(scope, site)
	vs := desktopPayVaultStatus(vaultKey)
	switch turnState {
	case "unset":
		q := "检测到您将在【" + siteLabel + "】购物，是否开启本次自动支付？"
		if vs.HasPassword && !vs.NeedsTTL {
			q = "检测到您将在【" + siteLabel + "】购物（已有该网站有效支付密码，保留期限：" + payRetentionLabel(vs.Retention) + "），是否开启本次自动支付？"
		}
		return agent.AskUserResultMarker(&agent.AskUserRequest{
			Question:  q,
			InputType: "choice",
			Options:   []string{"开启自动支付", "手动支付（下单前让我确认）"},
		}), true
	case "enabled":
		if !vs.HasPassword {
			return agent.AskUserResultMarker(&agent.AskUserRequest{
				Question:   "尚未保存【" + siteLabel + "】的支付密码，请通过下方安全卡片输入（仅用于" + siteLabel + "，加密安全存储，不会写入聊天记录）：",
				InputType:  "secret",
				SecretName: payVaultSecretNameForSite(site),
			}), true
		}
		if vs.NeedsTTL {
			return agent.AskUserResultMarker(&agent.AskUserRequest{
				Question:  "【" + siteLabel + "】支付密码已加密安全存储。请问支付密码保留多久？",
				InputType: "choice",
				Options:   []string{"一次", "一天", "一周", "一月"},
			}), true
		}
	}
	return "", false
}

// desktopAutoPayPromptNote returns a short high-priority system prompt note
// guiding early site confirmation and auto-pay execution.
func desktopAutoPayPromptNote(scope agentruntime.Scope) string {
	site := desktopInstanceShoppingSite(scope.InstanceID)
	siteLabel := payVaultSiteLabel(site)
	if desktopAutoPayActive(scope) {
		vs := desktopPayVaultStatus(desktopPayVaultKeyForScope(scope, site))
		if vs.HasPassword && !vs.NeedsTTL {
			prefix := "本轮"
			if siteLabel != "" {
				prefix = "【" + siteLabel + "】本轮"
			}
			return " [自动支付已就绪：" + prefix + "已授权自动支付且支付密码已安全存储（保留期限：" + payRetentionLabel(vs.Retention) + "）。请直接完成选品和下单（shop_submit），在收银台出现支付密码输入框时直接调用 desktop(action=\"shop_pay\") 自动填入密码并提交，不要要求人工接管，最后调用 shop_readback 核验支付结果。]"
		}
	}
	if !desktopUnattended(scope.InstanceID) && desktopInstanceHasShoppingIntent(scope.InstanceID) {
		if site == "" {
			return " [购物自动支付提示：检测到用户有购物意图但尚未指定购物网站。请先用 ask_user 确认目标购物网站（如京东/淘宝/拼多多等）；确认购物网站后系统会立即询问用户是否开启自动支付及设置该网站密码，方便用户确认完离开。]"
		}
		if curState, _ := desktopAutoPayTurnState(scope); curState == "unset" {
			return " [购物自动支付提示：已确认购物网站【" + siteLabel + "】。切勿直接用纯文本向用户提问！请直接调用 desktop(action=\"open_screen\")（系统会自动弹出带按钮的自动支付选择卡片）或调用 ask_user(input_type=\"choice\", options=[\"开启自动支付\", \"手动支付（下单前让我确认）\"], question=\"检测到您将在【" + siteLabel + "】购物，是否开启本次自动支付？\")。]"
		}
	}
	return ""
}

// desktopPayVaultOwner returns the stable per-person key for the payment
// password vault (tenant:ownerUserID). Unlike checkout confirmations, the
// user's saved payment password belongs to the person so both interactive
// shopping and scheduled tasks on their bots can reuse it within its TTL.
func desktopPayVaultOwner(scope agentruntime.Scope) string {
	tenantID := strings.TrimSpace(scope.TenantID)
	userID := desktopOwnerUserID(scope.UserID)
	switch {
	case tenantID == "" && userID == "":
		return ""
	case tenantID == "":
		return userID
	case userID == "":
		return tenantID
	default:
		return tenantID + ":" + userID
	}
}

// desktopAutoPayGrant records whether auto-pay is enabled for an active
// purchase session on a bot instance or a scheduled run.
//
// Invariant:
//   - Interactive shopping: each new shopping intent resets the grant; the user
//     must explicitly confirm auto-pay for that purchase.
//   - Scheduled task: when the task was created with auto_pay=true, the
//     scheduled run sets a run-scoped grant automatically without asking.
type desktopAutoPayGrant struct {
	Enabled   bool
	Scheduled bool
	UpdatedAt time.Time
}

const desktopAutoPayInstanceTTL = 2 * time.Hour

var (
	desktopAutoPayMu             sync.Mutex
	desktopAutoPayByRun          = map[string]desktopAutoPayGrant{} // runID -> grant (scheduled or run-bound)
	desktopAutoPayByInst         = map[string]desktopAutoPayGrant{} // instanceID -> grant (interactive purchase chain)
	desktopAutoPayShoppingByInst = map[string]time.Time{}           // instanceID -> shopping intent detected timestamp
	desktopAutoPaySiteByInst     = map[string]string{}              // instanceID -> confirmed shopping site key (e.g. "jd.com")
	desktopAutoPayNow            = time.Now
)

func desktopSetInstanceShoppingSite(instanceID, site string) {
	instanceID = strings.TrimSpace(instanceID)
	site = normalizePayVaultSite(site)
	if instanceID == "" || site == "" {
		return
	}
	desktopAutoPayMu.Lock()
	desktopAutoPayEnsureLoadedLocked()
	desktopAutoPaySiteByInst[instanceID] = site
	desktopAutoPayPersistStateLocked()
	desktopAutoPayMu.Unlock()
}

func desktopInstanceShoppingSite(instanceID string) string {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return ""
	}
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	desktopAutoPayEnsureLoadedLocked()
	return desktopAutoPaySiteByInst[instanceID]
}

var desktopAutoPayLoadedDir string

type desktopAutoPayPersistedState struct {
	Grants   map[string]desktopAutoPayGrant `json:"grants,omitempty"`
	Sites    map[string]string              `json:"sites,omitempty"`
	Shopping map[string]time.Time           `json:"shopping,omitempty"`
}

func desktopAutoPayStatePath() string {
	dir := strings.TrimSpace(desktopPayVaultDir)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "turn-grants.json")
}

func desktopAutoPayEnsureLoadedLocked() {
	dir := strings.TrimSpace(desktopPayVaultDir)
	if dir == "" || desktopAutoPayLoadedDir == dir {
		return
	}
	desktopAutoPayLoadedDir = dir
	raw, err := os.ReadFile(desktopAutoPayStatePath())
	if err != nil {
		return
	}
	var st desktopAutoPayPersistedState
	if json.Unmarshal(raw, &st) != nil {
		return
	}
	now := desktopAutoPayNow()
	for k, g := range st.Grants {
		if now.Sub(g.UpdatedAt) <= desktopAutoPayInstanceTTL {
			if _, exists := desktopAutoPayByInst[k]; !exists {
				desktopAutoPayByInst[k] = g
			}
		}
	}
	for k, s := range st.Sites {
		if s != "" {
			if _, exists := desktopAutoPaySiteByInst[k]; !exists {
				desktopAutoPaySiteByInst[k] = s
			}
		}
	}
	for k, ts := range st.Shopping {
		if now.Sub(ts) <= desktopAutoPayInstanceTTL {
			if _, exists := desktopAutoPayShoppingByInst[k]; !exists {
				desktopAutoPayShoppingByInst[k] = ts
			}
		}
	}
}

func desktopAutoPayPersistStateLocked() {
	path := desktopAutoPayStatePath()
	if path == "" {
		return
	}
	now := desktopAutoPayNow()
	st := desktopAutoPayPersistedState{
		Grants:   map[string]desktopAutoPayGrant{},
		Sites:    map[string]string{},
		Shopping: map[string]time.Time{},
	}
	for k, g := range desktopAutoPayByInst {
		if now.Sub(g.UpdatedAt) <= desktopAutoPayInstanceTTL {
			st.Grants[k] = g
		}
	}
	for k, s := range desktopAutoPaySiteByInst {
		if s != "" {
			st.Sites[k] = s
		}
	}
	for k, ts := range desktopAutoPayShoppingByInst {
		if now.Sub(ts) <= desktopAutoPayInstanceTTL {
			st.Shopping[k] = ts
		}
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	tmp := path + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

func desktopSetInstanceShoppingIntent(instanceID string, active bool) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	if !active {
		delete(desktopAutoPayShoppingByInst, instanceID)
		return
	}
	desktopAutoPayShoppingByInst[instanceID] = desktopAutoPayNow()
}

func desktopInstanceHasShoppingIntent(instanceID string) bool {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return false
	}
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	ts, ok := desktopAutoPayShoppingByInst[instanceID]
	if !ok {
		return false
	}
	if desktopAutoPayNow().Sub(ts) > desktopAutoPayInstanceTTL {
		delete(desktopAutoPayShoppingByInst, instanceID)
		return false
	}
	return true
}

// desktopSetRunAutoPay authorizes auto-pay for a specific run (used by
// scheduled tasks that were pre-approved when created).
func desktopSetRunAutoPay(runID string, enabled, scheduled bool) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	if !enabled {
		delete(desktopAutoPayByRun, runID)
		return
	}
	desktopAutoPayByRun[runID] = desktopAutoPayGrant{
		Enabled:   true,
		Scheduled: scheduled,
		UpdatedAt: desktopAutoPayNow(),
	}
}

// desktopClearRunAutoPay cleans up the run-scoped grant when a run finishes.
func desktopClearRunAutoPay(runID string) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	desktopAutoPayMu.Lock()
	delete(desktopAutoPayByRun, runID)
	desktopAutoPayMu.Unlock()
}

// desktopSetInstanceAutoPay sets or clears the interactive auto-pay decision
// for the current shopping task on an instance.
func desktopSetInstanceAutoPay(instanceID string, enabled bool) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	desktopAutoPayEnsureLoadedLocked()
	desktopAutoPayByInst[instanceID] = desktopAutoPayGrant{
		Enabled:   enabled,
		Scheduled: false,
		UpdatedAt: desktopAutoPayNow(),
	}
	desktopAutoPayPersistStateLocked()
}

// desktopResetInstanceAutoPay clears the per-turn interactive auto-pay grant
// when a brand-new user task starts, enforcing that every new shopping intent
// asks the user again whether to auto-pay.
func desktopResetInstanceAutoPay(instanceID string) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return
	}
	desktopAutoPayMu.Lock()
	desktopAutoPayEnsureLoadedLocked()
	delete(desktopAutoPayByInst, instanceID)
	delete(desktopAutoPayShoppingByInst, instanceID)
	delete(desktopAutoPaySiteByInst, instanceID)
	desktopAutoPayPersistStateLocked()
	desktopAutoPayMu.Unlock()
}

// desktopAutoPayActive reports whether the current run/instance is authorized
// to submit orders and fill the payment password automatically.
func desktopAutoPayActive(scope agentruntime.Scope) bool {
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	desktopAutoPayEnsureLoadedLocked()
	now := desktopAutoPayNow()
	if runID := strings.TrimSpace(scope.RunID); runID != "" {
		if g, ok := desktopAutoPayByRun[runID]; ok {
			return g.Enabled
		}
	}
	// An unattended scheduled run MUST NOT inherit an interactive grant from
	// an earlier chat turn — it must carry its own scheduled run grant.
	if desktopUnattended(scope.InstanceID) {
		return false
	}
	if instID := strings.TrimSpace(scope.InstanceID); instID != "" {
		if g, ok := desktopAutoPayByInst[instID]; ok {
			if now.Sub(g.UpdatedAt) <= desktopAutoPayInstanceTTL {
				return g.Enabled
			}
			delete(desktopAutoPayByInst, instID)
		}
	}
	return false
}

// desktopAutoPayTurnState returns "enabled", "disabled", or "unset" for status reporting.
func desktopAutoPayTurnState(scope agentruntime.Scope) (state string, scheduled bool) {
	desktopAutoPayMu.Lock()
	defer desktopAutoPayMu.Unlock()
	desktopAutoPayEnsureLoadedLocked()
	now := desktopAutoPayNow()
	if runID := strings.TrimSpace(scope.RunID); runID != "" {
		if g, ok := desktopAutoPayByRun[runID]; ok {
			if g.Enabled {
				return "enabled", g.Scheduled
			}
			return "disabled", g.Scheduled
		}
	}
	if desktopUnattended(scope.InstanceID) {
		return "disabled", true
	}
	if instID := strings.TrimSpace(scope.InstanceID); instID != "" {
		if g, ok := desktopAutoPayByInst[instID]; ok && now.Sub(g.UpdatedAt) <= desktopAutoPayInstanceTTL {
			if g.Enabled {
				return "enabled", false
			}
			return "disabled", false
		}
	}
	return "unset", false
}

// desktopShopAutoPayAction handles desktop(action="shop_autopay", ...).
// Modes:
//   - status (default): inspect vault & current turn auto-pay state (no secret exposed)
//   - set_turn: record user's choice for this shopping turn (enabled=true|false)
//   - set_retention: set retention period (once|day|week|month) for stored password
//   - clear_password: delete stored payment password
func desktopShopAutoPayAction(scope agentruntime.Scope, args map[string]any) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(desktopArg(args, "mode")))
	if mode == "" {
		mode = "status"
	}
	site := desktopCurrentShoppingSite(scope, "shop_autopay", args)
	if site != "" {
		desktopSetInstanceShoppingSite(scope.InstanceID, site)
	}
	vaultKey := desktopPayVaultKeyForScope(scope, site)
	switch mode {
	case "status":
		return desktopFormatAutoPayStatus(scope, vaultKey, site), nil
	case "set_turn":
		enabled := desktopArgBool(args, "enabled")
		if desktopUnattended(scope.InstanceID) {
			return "", fmt.Errorf("scheduled runs cannot change auto_pay at runtime; auto_pay is fixed when the schedule is created")
		}
		desktopSetInstanceAutoPay(scope.InstanceID, enabled)
		return desktopFormatAutoPayStatus(scope, vaultKey, site), nil
	case "set_retention":
		retention := strings.TrimSpace(desktopArg(args, "retention"))
		if retention == "" {
			retention = strings.TrimSpace(desktopArg(args, "text"))
		}
		if _, err := desktopPayVaultSetRetention(vaultKey, retention); err != nil {
			return "", err
		}
		return desktopFormatAutoPayStatus(scope, vaultKey, site), nil
	case "clear_password":
		desktopPayVaultClear(vaultKey)
		return desktopFormatAutoPayStatus(scope, vaultKey, site), nil
	default:
		return "", fmt.Errorf("shop_autopay mode must be status, set_turn, set_retention, or clear_password")
	}
}

func desktopFormatAutoPayStatus(scope agentruntime.Scope, vaultKey, site string) string {
	vs := desktopPayVaultStatus(vaultKey)
	turnState, scheduled := desktopAutoPayTurnState(scope)
	payload := map[string]any{
		"site":             site,
		"site_label":       payVaultSiteLabel(site),
		"turn_autopay":     turnState,
		"scheduled":        scheduled,
		"has_password":     vs.HasPassword,
		"password_expired": vs.Expired,
	}
	if vs.HasPassword {
		payload["retention"] = vs.Retention
		payload["retention_label"] = payRetentionLabel(vs.Retention)
		payload["needs_retention"] = vs.NeedsTTL
		if !vs.ExpiresAt.IsZero() {
			payload["expires_at"] = vs.ExpiresAt.Local().Format("2006-01-02 15:04")
		}
	}
	var next string
	switch {
	case scheduled && turnState == "enabled" && !vs.HasPassword:
		next = "定时任务已授权自动支付，但存储的支付密码不存在或已过期。请停止购买并通知用户重新设置支付密码。"
	case scheduled && turnState == "enabled" && vs.HasPassword:
		next = "定时任务已提前授权自动支付且支付密码有效：不要询问用户，直接完成下单并使用 action=shop_pay 自动输入支付密码。"
	case turnState == "unset":
		if vs.HasPassword && !vs.NeedsTTL {
			next = "尚未确认本次是否自动支付（已有有效支付密码，保留期限：" + payRetentionLabel(vs.Retention) + "）。请先调用 ask_user 询问用户本次是否开启自动支付（选项：开启自动支付 / 手动支付）。"
		} else {
			next = "尚未确认本次是否自动支付。请先调用 ask_user 询问用户本次是否开启自动支付（选项：开启自动支付 / 手动支付）。"
		}
	case turnState == "disabled":
		next = "用户选择手动支付：按常规购物流程下单，到支付环节交由用户确认/接管。"
	case turnState == "enabled" && !vs.HasPassword:
		secName := payVaultSecretNameForSite(site)
		next = "用户已确认开启自动支付，但尚无该网站的有效支付密码。请调用 ask_user(input_type=\"secret\", secret_name=\"" + secName + "\", question=\"尚未保存【" + payVaultSiteLabel(site) + "】的支付密码，请通过下方安全卡片输入（加密安全存储，不会写入聊天记录）\") 收集支付密码。"
	case turnState == "enabled" && vs.NeedsTTL:
		next = "支付密码已安全保存，尚未设置保留期限。请立即调用 ask_user(input_type=\"choice\", options=[\"一次\", \"一天\", \"一周\", \"一月\"], question=\"支付密码已加密安全存储。请问密码保留多久？\")，收到回复后调用 desktop(action=\"shop_autopay\", mode=\"set_retention\", retention=...)。"
	default:
		next = "自动支付已就绪（保留期限：" + payRetentionLabel(vs.Retention) + "）。可以直接自动下单（shop_submit），在收银台密码框出现时调用 desktop(action=\"shop_pay\") 自动填入支付密码并完成支付，最后调用 shop_readback 核验结果。"
	}
	payload["next"] = next
	raw, _ := json.Marshal(payload)
	return string(raw)
}

// desktopShopPayAction handles desktop(action="shop_pay", ...).
// It decrypts the owner's stored payment password in-memory, focuses the
// payment password field, inserts the password via CDP Input.insertText
// (never logging or returning the password), optionally submits, and burns
// the password if its retention is "once".
func desktopShopPayAction(ctx context.Context, scope agentruntime.Scope, session *browser.BrowserAgentSession, display string, args map[string]any) (string, error) {
	if !desktopAutoPayActive(scope) {
		return "", fmt.Errorf("未开启本次自动支付授权，无法自动输入支付密码。请先询问用户是否开启自动支付。")
	}
	if session == nil || !session.DesktopConnected() {
		return "", fmt.Errorf("浏览器未连接，无法自动输入支付密码。")
	}
	site := desktopCurrentShoppingSite(scope, "shop_pay", args)
	if site == "" && session != nil {
		site = normalizePayVaultSite(session.CurrentURL())
	}
	if site == "" {
		return "", fmt.Errorf("无法识别当前购物网站，为防止跨站误用支付密码，已拒绝自动填写。")
	}
	vaultKey := desktopPayVaultScopeKey(desktopPayVaultOwner(scope), site)
	password, retention, err := desktopPayVaultCheckout(vaultKey)
	if err != nil {
		return "", fmt.Errorf("尚未保存【%s】的支付密码或密码已过期，请先为该网站设置支付密码。", payVaultSiteLabel(site))
	}
	// Focus the payment password field:
	// 1. If x,y coordinates are supplied (e.g. for a custom/iframe 6-digit box), click them first.
	// 2. Else if ref/selector is supplied, click/focus it.
	// 3. Else use session.FocusCredential("password") to focus the visible password input.
	x, hasX := desktopAutoPayFloat(args, "x")
	y, hasY := desktopAutoPayFloat(args, "y")
	ref := desktopArg(args, "ref")
	selector := desktopArg(args, "selector")
	snapshotID := desktopArg(args, "snapshot_id")

	if hasX && hasY {
		_, _ = operateDesktopApp(ctx, scope, display, "app_run", map[string]any{
			"steps": []map[string]any{{"action": "click", "x": x, "y": y}},
		}, nil)
		time.Sleep(350 * time.Millisecond)
	} else if ref != "" || selector != "" {
		_, _ = session.Click(snapshotID, ref, selector)
		time.Sleep(350 * time.Millisecond)
	} else {
		_ = session.FocusCredential("password")
		time.Sleep(250 * time.Millisecond)
	}

	// Insert the password directly via CDP Input.insertText (never via page JS
	// and never logged).
	if err := session.InsertPasswordText(password); err != nil {
		return "", fmt.Errorf("支付密码自动填入失败，请先 screenshot 确认密码输入框位置并传入 x,y 或 ref 后重试。")
	}

	// Optionally press Enter or click the confirm-pay button unless submit=false.
	doSubmit := true
	if raw, exists := args["submit"]; exists {
		if b, ok := raw.(bool); ok {
			doSubmit = b
		}
	}
	if doSubmit {
		time.Sleep(500 * time.Millisecond)
		// Mint a short execution permit in case Enter or confirm click triggers
		// the checkout guard on the cashier page.
		session.GrantAutoPayExecutionPermit("")
		_, _ = session.Press("Enter")
		time.Sleep(1500 * time.Millisecond)
		// If a confirm/pay button is still visible on the cashier dialog, try
		// ShopSubmit once (safe if the 6-digit input already auto-submitted).
		session.GrantAutoPayExecutionPermit("")
		_, _, _ = session.ShopSubmit()
	}

	burned := desktopPayVaultMarkUsed(vaultKey)
	browser.NoteRunCheckoutCommit(scope.RunID)
	desktopMarkPaymentCommitAuthorized(scope)

	note := "已安全自动填入支付密码"
	if doSubmit {
		note += "并提交"
	}
	if burned {
		note += "（单次密码已自动销毁）"
	} else if retention != "" {
		note += "（密码保留期限：" + payRetentionLabel(retention) + "）"
	}
	note += "。请等待 2-3 秒后调用 action=shop_readback 或 action=screenshot 核验支付结果。"
	return note, nil
}

var desktopAutoPayCashierNudge sync.Map // runID -> bool

func desktopNoteAutoPayCashierReady(runID string) {
	if runID = strings.TrimSpace(runID); runID != "" {
		desktopAutoPayCashierNudge.Store(runID, true)
	}
}

func desktopConsumeAutoPayCashierNudge(runID, action string) string {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ""
	}
	if _, ok := desktopAutoPayCashierNudge.LoadAndDelete(runID); !ok {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "shop_submit", "shop_pay", "shop_readback":
		return ""
	}
	return "\n[AUTO_PAY_READY] 检测到当前屏幕已经是确认订单/收银台支付界面，且自动支付和密码均已就绪！请立即停止 bash/window_list/app_list 摸索，直接调用 desktop(action=\"shop_submit\") 点击「立即支付/提交订单」；如果 shop_submit 未找到按钮（例如按钮在跨域弹窗内或被折叠），先用 screenshot 确认「立即支付」位置并直接 click(x,y) 点击它；出现支付密码输入框后，立即调用 desktop(action=\"shop_pay\") 自动填入已保存的支付密码并提交，完成后调用 shop_readback 核验结果。"
}

// desktopMessageIsAutoPayAsk reports whether msg is an auto-pay confirmation,
// payment-password card, or retention prompt using structured ask_user metadata
// (never free-text keyword matching) so we never attach an unrelated blank
// browser screenshot (like chrome://newtab) onto it.
func desktopMessageIsAutoPayAsk(msg *agentservice.Message) bool {
	if msg == nil || msg.Metadata == nil {
		return false
	}
	if _, isPayPwd := parsePaymentPasswordSecretName(msg.Metadata["ask_user_secret_name"]); isPayPwd {
		return true
	}
	optsRaw := strings.TrimSpace(msg.Metadata["ask_user_options"])
	if optsRaw != "" {
		var opts []string
		if json.Unmarshal([]byte(optsRaw), &opts) == nil && len(opts) > 0 {
			if _, ok := parseAutoPayConfirmAnswer(opts[0]); ok {
				return true
			}
			if _, ok := normalizePayRetention(opts[0]); ok {
				return true
			}
		}
	}
	return false
}

func desktopAutoPayFloat(args map[string]any, key string) (float64, bool) {
	if args == nil {
		return 0, false
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return 0, false
	}
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}
