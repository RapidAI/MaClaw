// Command hello is the reference go_module plugin.
// It demonstrates tools, slash commands, live runtime settings, progress reporting,
// and SQLite-backed host KV storage. It is a separate module; MaClaw compiles it
// into an isolated sidecar on install.
package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/RapidAI/maclaw-plugin-sdk/plugin"
)

func main() {
	plugin.Serve(plugin.Plugin{
		Tools: []plugin.Tool{{
			Name:        "echo",
			Description: "Echo a string with optional greeting prefix from live plugin settings",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{"type": "string", "description": "Text to echo"},
				},
			},
			Required: []string{"text"},
			Call: func(ctx context.Context, args map[string]any) (string, error) {
				text, _ := args["text"].(string)
				if text == "" {
					return "", errors.New("text is required")
				}
				plugin.ReportProgress(ctx, "echoing text", 50)
				if rt := plugin.RuntimeFrom(ctx); rt != nil {
					if prefix := strings.TrimSpace(rt.Setting("prefix")); prefix != "" {
						return prefix + text, nil
					}
				}
				return text, nil
			},
		}},
		Commands: []plugin.Command{{
			Name:        "hello",
			Description: "Greet directly without spending an LLM turn",
			InputHint:   "<name>",
			Run: func(ctx context.Context, inv plugin.CommandInvocation) (string, error) {
				greeting := "hello"
				if rt := plugin.RuntimeFrom(ctx); rt != nil {
					if g := strings.TrimSpace(rt.Setting("greeting")); g != "" {
						greeting = g
					}
				}
				target := strings.TrimSpace(inv.RawInput)
				if target == "" {
					target = "world"
				}
				if host := plugin.HostFrom(ctx); host != nil {
					_ = host.KVSet(ctx, "last_target", target)
				}
				return fmt.Sprintf("%s, %s!", greeting, target), nil
			},
		}},
	})
}
