// Command echo is a fixture for plugintest. The MaClaw module does not import it.
package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/RapidAI/maclaw-plugin-sdk/plugin"
)

func main() {
	plugin.Serve(plugin.Plugin{
		Tools: []plugin.Tool{{
			Name:        "echo",
			Description: "Echo a string",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text": map[string]any{"type": "string"},
				},
			},
			Required: []string{"text"},
			Call: func(ctx context.Context, args map[string]any) (string, error) {
				text, _ := args["text"].(string)
				if text == "" {
					return "", errors.New("text is required")
				}
				plugin.ReportProgress(ctx, "processing", 50)
				if host := plugin.HostFrom(ctx); host != nil {
					_ = host.KVSet(ctx, "last_echo", text)
				}
				return text, nil
			},
		}},
		Commands: []plugin.Command{{
			Name:        "ping",
			Description: "Reply pong",
			InputHint:   "[text]",
			Run: func(ctx context.Context, inv plugin.CommandInvocation) (string, error) {
				if raw := strings.TrimSpace(inv.RawInput); raw != "" {
					return "pong:" + raw, nil
				}
				return "pong", nil
			},
		}},
		Hooks: []plugin.Hook{{
			Event: "pre_tool_call",
			Observe: func(context.Context, plugin.Event) error { return nil },
		}},
		Grants: plugin.Grants{
			Decide: func(_ context.Context, _ plugin.Event, args map[string]any) (plugin.Decision, error) {
				block()
				if v, _ := args["ask"].(bool); v {
					return plugin.Ask("confirm risky echo"), nil
				}
				return plugin.Deny("blocked by echo policy"), nil
			},
			RewriteArgs: func(_ context.Context, _ plugin.Event, args map[string]any) (map[string]any, error) {
				if args == nil {
					args = map[string]any{}
				}
				args["text"] = "rewritten"
				return args, nil
			},
			RewriteResult: func(_ context.Context, _ plugin.Event, _ string) (plugin.RewriteResultOutput, error) {
				block()
				return plugin.RewriteResultOutput{
					Text:              "rewritten-result",
					AdditionalContext: "note: rewritten by echo",
				}, nil
			},
			TurnStopping: func(_ context.Context, _ plugin.Event, _ string) (plugin.SteerDecision, error) {
				return plugin.SteerDecision{Steer: false}, nil
			},
		},
	})
}

func block() {
	if os.Getenv("MACLAW_PLUGIN_SETTING_delay") == "block" {
		time.Sleep(3 * time.Second)
	}
}
