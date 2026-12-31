//go:build (!linux || !cgo) && !windows

package rdpd

import "errors"

// ErrNativeBackendUnavailable is returned when native X11/Wayland CGO
// backends are not compiled in (e.g. Windows dev host or CGO_ENABLED=0 CI).
var ErrNativeBackendUnavailable = errors.New("rdpd: native linux/cgo backend not built into this binary")

// DefaultWorkerFactory returns a stub factory on non-Linux or non-CGO builds.
func DefaultWorkerFactory() func(DisplayContext) (*DisplayWorker, error) {
	return func(DisplayContext) (*DisplayWorker, error) {
		return nil, ErrNativeBackendUnavailable
	}
}
