package guiapp

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/computeruse"
)

// computerUseConsentFn supplies the per-app consent list and whether it is
// required. ok=false means the config could not be read: callers keep the
// previous list rather than silently dropping it (fail-closed).
var computerUseConsentFn func() (apps []string, required bool, ok bool)

// computerUsePolicyConfigFn supplies both policy lists in one config read:
// the target-app allowlist and the per-app consent list.
//
// The two lists are read together on purpose. The session is looked up on
// every Computer Use tool call, and reading the config file twice per call
// doubled the disk read on the hot path for nothing.
//
// A failed read keeps the lists the session already had. A session that
// never read the config has no allowlist and no consent requirement, the
// same way it has no restriction at all.
var computerUsePolicyConfigFn func() (targetApps, approvedApps []string, requireApproval bool, ok bool)

// cuApplyPolicyLists pushes the configured policy into the session.
func cuApplyPolicyLists(sess *computeruse.Session) {
	if sess == nil {
		return
	}
	if computerUsePolicyConfigFn != nil {
		target, approved, required, ok := computerUsePolicyConfigFn()
		if !ok {
			// The config could not be read: keep the previous lists.
			return
		}
		sess.SetTargetApps(target)
		sess.SetApprovedApps(approved, required)
		return
	}
	// Test seams: each list comes from its own hook.
	if computerUseTargetAppsFn != nil {
		if apps, ok := computerUseTargetAppsFn(); ok {
			sess.SetTargetApps(apps)
		}
	}
	syncComputerUseConsent(sess)
}

// syncComputerUseConsent pushes the configured consent into the session.
//
// The gate is per app, not per tool call: the person approves an app once
// and the agent may work inside it, the way DeepSeek Harness asks for
// per-application consent instead of per-action approval.
func syncComputerUseConsent(sess *computeruse.Session) {
	if sess == nil || computerUseConsentFn == nil {
		return
	}
	apps, required, ok := computerUseConsentFn()
	if !ok {
		return
	}
	sess.SetApprovedApps(apps, required)
}

// computerUseAppApproved reports whether an app key is approved for the
// current session. The target-apps allowlist counts as an approval.
func computerUseAppApproved(sess *computeruse.Session, key string) bool {
	if sess == nil || sess.Policy() == nil {
		return false
	}
	return sess.Policy().AppApproved(strings.ToLower(strings.TrimSpace(key)))
}
