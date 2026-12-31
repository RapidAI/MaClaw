//go:build linux && cgo

package rdpd

import "fmt"

// DefaultWorkerFactory creates a DisplayWorker backed by dedicated X11
// connections (X11ShmX264Capture for screen capture/XRandR, X11InputBackend
// via XTEST for input, and CDPPerceptionBackend when CDPPort is configured).
// Individual subsystems fall back to FakeBackend when unreachable so headless
// environments and unit tests continue to operate.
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

		var capBackend CaptureBackend = fb
		if capX11, cErr := OpenX11ShmX264Capture(dctx.DisplayID, 30); cErr == nil {
			capBackend = capX11
		}

		var inpBackend InputBackend = fb
		if inpX11, iErr := NewX11InputBackend(dctx.DisplayID, w, h, ""); iErr == nil {
			inpBackend = inpX11
		}

		var percBackend PerceptionBackend = fb
		if dctx.CDPPort > 0 {
			percBackend = &CDPPerceptionBackend{
				BaseURL: fmt.Sprintf("http://127.0.0.1:%d", dctx.CDPPort),
				Width:   w,
				Height:  h,
			}
		}

		return NewDisplayWorker(dctx, capBackend, inpBackend, percBackend), nil
	}
}
