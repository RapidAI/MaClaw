//go:build windows

package rdpd

// DefaultWorkerFactory returns a DisplayWorker factory backed by pure-Go
// Windows GDI capture (with OpenInputDesktop attachment) and SendInput/mouse_event.
func DefaultWorkerFactory() func(DisplayContext) (*DisplayWorker, error) {
	return func(dctx DisplayContext) (*DisplayWorker, error) {
		capB := NewWindowsCaptureBackend(30)
		inpB := NewWindowsInputBackend()
		w, h := winScreenSize()
		if dctx.InitialWidth <= 0 {
			dctx.InitialWidth = w
		}
		if dctx.InitialHeight <= 0 {
			dctx.InitialHeight = h
		}
		dctx.SupportsXRandR = false
		fb := NewFakeBackend(w, h)
		fb.ResizeOK = false
		return NewDisplayWorker(dctx, capB, inpB, fb), nil
	}
}
