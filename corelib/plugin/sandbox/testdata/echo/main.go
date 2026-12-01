// Command echo is a fixture for plugintest. The MaClaw module does not import it.
package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/RapidAI/maclaw-plugin-sdk/plugin"
)

func main() {
	plugin.Serve(plugin.Config{}, []plugin.Tool{{
		Name:        "echo",
		Description: "Echo a string",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string"},
			},
		},
		Required: []string{"text"},
		Call: func(_ context.Context, args map[string]any) (string, error) {
			text, _ := args["text"].(string)
			if text == "" {
				return "", errors.New("text is required")
			}
			return text, nil
		},
	}}, []plugin.Hook{{
		Event: "pre_tool_call",
		Observe: func(context.Context, plugin.Event) error { return nil },
	}}, plugin.Grants{
		Deny: func(context.Context, plugin.Event) (bool, error) {
			block()
			return true, nil
		},
		RewriteArgs: func(_ context.Context, _ plugin.Event, args map[string]any) (map[string]any, error) {
			if args == nil {
				args = map[string]any{}
			}
			args["text"] = "rewritten"
			return args, nil
		},
		RewriteResult: func(_ context.Context, _ plugin.Event, _ string) (string, error) {
			block()
			return "rewritten-result", nil
		},
	})
}

func block() {
	if os.Getenv("MACLAW_PLUGIN_SETTING_delay") == "block" {
		time.Sleep(3 * time.Second)
	}
}
