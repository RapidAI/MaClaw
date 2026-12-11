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
	// webviewRenderModeGPU is the default: GPU compositing, presented
	// through DirectComposition.
	webviewRenderModeGPU = webviewRenderMode{name: "gpu", gpuActive: true}
	// webviewRenderModeSoftware rasterises and composites everything on
	// the CPU. Nothing is promoted to a hardware overlay plane, so the
	// system pointer stays on top of the content.
	webviewRenderModeSoftware = webviewRenderMode{name: "software", args: []string{"--disable-gpu"}}
	// webviewRenderModeNoDirectComposition keeps the GPU rasteriser but
	// takes the DirectComposition presentation away, so the WebView
	// content never becomes a promoted overlay plane.
	webviewRenderModeNoDirectComposition = webviewRenderMode{
		name:      "nodcomp",
		args:      []string{"--disable-direct-composition"},
		gpuActive: true,
	}
	// webviewRenderModeNoGPUCompositing keeps the GPU rasteriser but
	// composites the frame on the CPU, so the frame never reaches the
	// screen as a promoted swapchain.
	webviewRenderModeNoGPUCompositing = webviewRenderMode{
		name:      "nocomp",
		args:      []string{"--disable-gpu-compositing"},
		gpuActive: true,
	}
)
