package guiapp

// webviewRenderMode describes how this launch presents WebView2 content.
//
// The type lives in a file without a build tag because the mode is chosen
// before any window exists, and the non-Windows build still has to answer the
// question even though it never uses the Windows specific modes.

// webviewRenderMode describes how this launch presents WebView2 content.
type webviewRenderMode struct {
	// name identifies the mode in the boot log.
	name string
	// args are the browser switches the mode needs.
	args []string
	// gpuActive reports whether GPU compositing is in use. The paint
	// watchdog only blames the GPU for a blank window when it is, and the
	// recorded blank-window failure has to be able to turn the GPU off.
	gpuActive bool
}

var (
	// webviewRenderModeNoGPUCompositing is the default: the GPU
	// rasteriser stays on, but the compositor builds the frame on the CPU
	// instead of handing a swapchain to DirectComposition.
	//
	// With the GPU compositor on, DWM promotes the WebView surface to a
	// hardware overlay plane and paints the system pointer underneath
	// that plane. The pointer then disappears over the WebView while
	// every OS level check still reports a perfectly normal arrow cursor
	// (GetCursorInfo: CURSOR_SHOWING set, a bitmap with visible pixels).
	// Compositing on the CPU keeps the GPU rasterisation - so the
	// reader's PDF canvas is still drawn by the GPU - and never hands a
	// promotable swapchain to the compositor, so the pointer stays on
	// top. Verified on the device: pointer visible and PDF pages
	// rendered.
	webviewRenderModeNoGPUCompositing = webviewRenderMode{
		name:      "nocomp",
		args:      []string{"--disable-gpu-compositing"},
		gpuActive: true,
	}
	// webviewRenderModeDirectComposition is the full GPU pipeline
	// presented through DirectComposition, i.e. the behaviour the app had
	// before the pointer bug was traced to the overlay plane. It stays
	// reachable through MACLAW_WEBVIEW_GPU=dcomp for A/B checks.
	webviewRenderModeDirectComposition = webviewRenderMode{name: "dcomp", gpuActive: true}
	// webviewRenderModeNoDirectComposition drops the DirectComposition
	// presentation and keeps the GPU rasteriser.
	//
	// The pointer becomes visible, but the reader's PDF canvas goes
	// blank: without the DirectComposition surface the GPU canvas has no
	// way to reach the screen. Verified on the device, so this mode is a
	// diagnostic aid, not a candidate default.
	webviewRenderModeNoDirectComposition = webviewRenderMode{
		name:      "nodcomp",
		args:      []string{"--disable-direct-composition"},
		gpuActive: true,
	}
	// webviewRenderModeNoMemoryBufferResources stops the compositor from
	// using GPU memory buffers for its resources. That is the mechanism
	// behind the hardware overlay planes DWM promotes, so this mode aims
	// at the pointer being painted under such a plane while keeping the
	// DirectComposition presentation (and with it the PDF canvas).
	webviewRenderModeNoMemoryBufferResources = webviewRenderMode{
		name:      "nombcr",
		args:      []string{"--disable-gpu-memory-buffer-compositor-resources"},
		gpuActive: true,
	}
	// webviewRenderModeSoftware rasterises and composites everything on
	// the CPU. Nothing is promoted to a hardware overlay plane either, so
	// the system pointer stays on top of the content.
	webviewRenderModeSoftware = webviewRenderMode{name: "software", args: []string{"--disable-gpu"}}
)
