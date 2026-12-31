//go:build linux && cgo

package rdpd

// DefaultWorkerFactory creates a DisplayWorker backed by dedicated X11
// connections (xconn_input via XTEST + X11Probe for geometry/XRandR).
// If no X display is reachable (e.g. headless unit tests), it falls back
// to the in-memory FakeBackend.
func DefaultWorkerFactory() func(DisplayContext) (*DisplayWorker, error) {
	return func(dctx DisplayContext) (*DisplayWorker, error) {
		w, h, hasRR, err := X11Probe(dctx.DisplayID)
		if err != nil {
			fb := NewFakeBackend(dctx.InitialWidth, dctx.InitialHeight)
			return NewDisplayWorker(dctx, fb, fb, fb), nil
		}
		dctx.InitialWidth = w
		dctx.InitialHeight = h
		dctx.SupportsXRandR = hasRR
		fb := NewFakeBackend(w, h)
		fb.ResizeOK = hasRR
		inp, iErr := NewX11InputBackend(dctx.DisplayID, w, h, "")
		if iErr != nil {
			return NewDisplayWorker(dctx, fb, fb, fb), nil
		}
		return NewDisplayWorker(dctx, fb, inp, fb), nil
	}
}
