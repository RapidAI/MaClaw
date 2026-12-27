package guiapp

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/configdb"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// visionRecognizeImage sends one screenshot to the CURRENT main LLM when it
// supports image input (SupportsVision), and returns the model's text reply.
// It is the sendImage callback behind browser.LLMVisionProvider. When the
// active model has no vision capability it returns an error immediately so the
// caller falls back to the local PP-OCRv6 engine — the "multimodal first, OCR
// only otherwise" policy. Capability is read per call, so switching providers
// or toggling supports_vision takes effect without a restart.
func (a *App) visionRecognizeImage(pngB64, prompt string) (string, error) {
	if a == nil {
		return "", fmt.Errorf("app not available")
	}
	// Honor the active call-chain vision override (e.g. Skydive pinned to a
	// text-only model, or a non-vision computer-use turn) instead of leaking
	// the global main model's SupportsVision into an OCR fallback call.
	// Skydive's goroutine-local override takes precedence over the main chat's
	// turnVision, matching computerUseLLMSupportsVision.
	if v, ok := boundSkydiveVisionOverride(); ok {
		if !v {
			return "", browser.ErrVisionUnsupported
		}
	} else if known, turn := currentComputerUseTurnVision(); known && !turn {
		return "", browser.ErrVisionUnsupported
	}
	cfg := a.GetMaclawLLMConfig()
	if !cfg.SupportsVision {
		return "", browser.ErrVisionUnsupported
	}
	baseCtx := currentObserveContext()
	if baseCtx.Err() != nil {
		return "", context.Canceled
	}

	var imageBlock interface{}
	if cfg.Protocol == "anthropic" {
		imageBlock = map[string]interface{}{
			"type": "image",
			"source": map[string]interface{}{
				"type":       "base64",
				"media_type": "image/png",
				"data":       pngB64,
			},
		}
	} else {
		imageBlock = map[string]interface{}{
			"type": "image_url",
			"image_url": map[string]interface{}{
				"url": "data:image/png;base64," + pngB64,
			},
		}
	}
	messages := []interface{}{
		map[string]interface{}{
			"role": "user",
			"content": []interface{}{
				map[string]interface{}{"type": "text", "text": prompt},
				imageBlock,
			},
		},
	}

	client := &http.Client{Timeout: 75 * time.Second}
	ctx := llm.WithRequestTrace(baseCtx, llm.RequestTrace{Caller: "vision-ocr", OwnerID: "vision-ocr"})
	resp, err := doSimpleLLMRequest(ctx, cfg, messages, client, 60*time.Second)
	if err != nil {
		if baseCtx.Err() != nil {
			return "", context.Canceled
		}
		return "", err
	}
	if resp == nil || resp.Content == "" {
		return "", fmt.Errorf("vision model returned empty content")
	}
	return stripFunctionCalls(stripThinkTags(resp.Content)), nil
}

// newVisionFirstOCRProvider composes the vision-LLM channel (current main
// model, when it supports images) with the local OCR engine as fallback.
// app may be nil (tests, tools without an App): the result is the plain
// fallback then. Built-in local OCR is a foundational capability and remains
// available whenever its model files are ready.
func newVisionFirstOCRProvider(app *App, fallback browser.OCRProvider) browser.OCRProvider {
	if app == nil {
		return fallback
	}
	if fallback != nil {
		fallback = &configGatedOCRProvider{inner: fallback}
	}
	vision := browser.NewLLMVisionProvider(app.visionRecognizeImage)
	return browser.NewVisionFirstOCRProvider(vision, fallback, func(format string, args ...interface{}) {
		log.Printf("[ocr] "+format, args...)
	})
}

// configGatedOCRProvider wraps the shared local OCR engine. Built-in local
// OCR is a foundational capability and cannot be disabled by ocr_enabled=false;
// availability depends solely on whether the underlying model is ready.
type configGatedOCRProvider struct {
	inner browser.OCRProvider
}

func (g *configGatedOCRProvider) Recognize(pngBase64 string) ([]browser.OCRResult, error) {
	if g.inner == nil {
		return nil, fmt.Errorf("OCR provider unavailable")
	}
	return g.inner.Recognize(pngBase64)
}

func (g *configGatedOCRProvider) IsAvailable() bool {
	return g.inner != nil && g.inner.IsAvailable()
}

// Close is a no-op: the inner engine is the process-wide shared provider whose
// lifetime the app owns.
func (g *configGatedOCRProvider) Close() {}

// imageTextFromAttachment recognizes the text of a chat image attachment with
// the local OCR engine. It backs BuildUserContent's ImageTextRecognizer hook,
// which only runs when the current model does NOT support vision — so this
// always falls back to the local engine whenever the model files are ready.
func imageTextFromAttachment(_, base64Data string) (string, error) {
	results, err := sharedNativeOCRProvider().Recognize(base64Data)
	if err != nil {
		return "", err
	}
	if len(results) == 0 {
		return "", fmt.Errorf("no text recognized")
	}
	return browser.FormatOCRForLLM(results), nil
}

// ocrConfiguredEnabled peeks ocr_enabled from the on-disk config without an
// App instance (same pattern as ocrConfiguredModelTier). Defaults to true —
// both for fresh installs (DefaultAppConfig) and old configs written before
// the flag existed.
func ocrConfiguredEnabled() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	var enabled *bool
	if !configdb.ReadValue(filepath.Join(home, ".maclaw"), "ocr_enabled", &enabled) || enabled == nil {
		return true
	}
	return *enabled
}
