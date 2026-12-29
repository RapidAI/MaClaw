//go:build windows

package application

// WebView2 has no out-of-line shared-memory retention leak on eval payloads
// (see event_payload_store.go), so raising the inline threshold to 64 KiB
// eliminates extra ExecuteScript + HTTP fetch round-trips for medium events.
const maxInlineEventPayload = 65536
