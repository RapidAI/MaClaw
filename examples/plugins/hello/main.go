// Command hello is the reference go_module plugin.
// It is a separate module. The MaClaw module does not import it.
// Install compiles this directory into a sidecar. It is not linked into MaClaw.exe.
package main

import (
	"context"
	"errors"

	"github.com/RapidAI/maclaw-plugin-sdk/plugin"
)

func main() {
	plugin.Serve(plugin.Config{}, []plugin.Tool{{
		Name:        "echo",
		Description: "Echo a string",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"text": map[string]any{"type": "string", "description": "Text to echo"},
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
	}}, nil, plugin.Grants{})
}
