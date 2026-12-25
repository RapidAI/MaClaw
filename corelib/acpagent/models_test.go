package acpagent

import (
	"context"
	"encoding/json"
	"io"
	"testing"
)

func TestSessionNewResultAvailableModels(t *testing.T) {
	res := &SessionNewResult{
		SessionID: "s1",
		Models: &SessionModelsState{
			CurrentModelID: "gemini-2.5-pro",
			AvailableModels: []SessionModelInfo{
				{ModelID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro"},
				{ModelID: "gemini-2.5-flash"},
			},
		},
		ConfigOptions: []SessionConfigOption{
			{
				ID:       "model",
				Category: "model",
				Options: []SessionConfigOptionValue{
					{Value: "gemini-2.5-pro", Name: "Duplicate"},
					{Value: "claude-sonnet-4", Name: "Claude Sonnet 4"},
				},
			},
			{
				ID:       "mode",
				Category: "mode",
				Options:  []SessionConfigOptionValue{{Value: "auto", Name: "Auto"}},
			},
		},
	}
	got := res.AvailableModels()
	if len(got) != 3 {
		t.Fatalf("expected 3 deduplicated models, got %#v", got)
	}
	if got[0].ModelID != "gemini-2.5-pro" || got[0].Name != "Gemini 2.5 Pro" {
		t.Fatalf("unexpected first model: %#v", got[0])
	}
	if got[1].ModelID != "gemini-2.5-flash" || got[1].Name != "gemini-2.5-flash" {
		t.Fatalf("unexpected second model: %#v", got[1])
	}
	if got[2].ModelID != "claude-sonnet-4" || got[2].Name != "Claude Sonnet 4" {
		t.Fatalf("unexpected third model: %#v", got[2])
	}
}

func TestClientSessionSetModelFallback(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	client := NewClient(s2cR, c2sW)
	defer client.Close()

	var methods []string
	go func() {
		dec := json.NewDecoder(c2sR)
		enc := json.NewEncoder(s2cW)
		for {
			var req struct {
				ID     any            `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := dec.Decode(&req); err != nil {
				return
			}
			methods = append(methods, req.Method)
			if req.Method == "session/set_model" {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32601, "message": "Method not found"},
				})
				continue
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
		}
	}()

	if err := client.SessionSetModel(context.Background(), "s1", "gemini-2.5-pro"); err != nil {
		t.Fatalf("SessionSetModel failed: %v", err)
	}
	if len(methods) != 2 || methods[0] != "session/set_model" || methods[1] != "session/set_config_option" {
		t.Fatalf("methods = %#v, want [session/set_model session/set_config_option]", methods)
	}
}
