//go:build windows

package edge

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/internal/webview2/pkg/webview2"
)

// SetMemoryUsageTargetLevel hints WebView2 to release idle renderer/V8 memory
// when hidden (low=true) and restore normal working-set behavior when shown
// (low=false). Older WebView2 runtimes without ICoreWebView2_19 are ignored
// safely.
func (e *Chromium) SetMemoryUsageTargetLevel(low bool) error {
	if e == nil || e.webview == nil || e.shuttingDown {
		return nil
	}
	wv := (*webview2.ICoreWebView2)(unsafe.Pointer(e.webview))
	wv19 := wv.GetICoreWebView2_19()
	if wv19 == nil {
		return nil
	}
	defer wv19.Release()
	level := webview2.COREWEBVIEW2_MEMORY_USAGE_TARGET_LEVEL(webview2.COREWEBVIEW2_MEMORY_USAGE_TARGET_LEVEL_NORMAL)
	if low {
		level = webview2.COREWEBVIEW2_MEMORY_USAGE_TARGET_LEVEL_LOW
	}
	return wv19.PutMemoryUsageTargetLevel(level)
}
