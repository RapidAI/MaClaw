//go:build !windows

package application

// 8192 is the largest size measured at 0% out-of-line shared-memory retention
// on macOS WebKit-Cocoa (see event_payload_store.go).
const maxInlineEventPayload = 8192
