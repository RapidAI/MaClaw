package guiapp

// skydiveOutcomeForReason classifies a terminal disarm reason into the
// M5 outcome vocabulary. The table is derived from the local
// skydiveReason* constants, not upstream's outcome names: local has no
// max-steps session semantics beyond steps_exhausted, and "paused" is a
// soft latch, not a session end. Every constant must appear here; the
// exhaustive test fails when a new reason is added without a mapping.
// "other" is only a defensive fallback for unknown strings.
func skydiveOutcomeForReason(reason string) string {
	switch reason {
	case skydiveReasonDone:
		return "completed"
	case skydiveReasonEscalated:
		return "handed_back"
	case skydiveReasonStepsExhausted:
		return "max_steps"
	case skydiveReasonStaleObserve, skydiveReasonPartialBudget, skydiveReasonNoVoice:
		return "superseded"
	case skydiveReasonDisarmed, skydiveReasonStopped:
		return "cancelled"
	case skydiveReasonLeaseLost, skydiveReasonSecurityWindow, skydiveReasonWhitelist,
		skydiveReasonDestructive, skydiveReasonTakeover, skydiveReasonWindowChanged,
		skydiveReasonWindowGeometryChanged, skydiveReasonPointerMoved, skydiveReasonUIPIBlocked,
		skydiveReasonScrollBlocked, skydiveReasonProtectedFrame:
		return "blocked"
	case skydiveReasonMicFailed, skydiveReasonWindowHung, skydiveReasonBackoff,
		skydiveReasonChatBusy, skydiveReasonInputDenied, skydiveReasonRepeatFailed,
		skydiveReasonConfirmPending, skydiveReasonNoEffect,
		skydiveReasonObserveTimeout, skydiveReasonObserveBusy:
		return "error"
	case skydiveReasonPaused:
		return "paused"
	}
	return "other"
}
