package corelib

// SupplementSummaryMarker delimits the rotating system message an agent loop
// uses to carry mid-run user supplements (corelib/agentservice appends it, and
// the OpenAI-compatible request builder must keep the marked block when it
// compacts oversized system prompts).
const SupplementSummaryMarker = "\x1fMACLAW_SUPPLEMENT_SUMMARY\x1f"
