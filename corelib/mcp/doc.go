// Package mcp implements the shared MCP client core: HTTP/stdio transports,
// session and tool-call handling, admission policy (policy.go) shared by every
// host (agentservice, guiapp, TUI plugin install, botcapability), schema
// validation, and response normalization. Host packages should call this
// package rather than re-implement JSON-RPC framing or endpoint guards.
package mcp
