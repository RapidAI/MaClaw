//go:build !windows

package rdpd

import "errors"

// D3D11ZeroCopyVP stub on non-Windows hosts.
type D3D11ZeroCopyVP struct{}

func NewD3D11ZeroCopyVP(uintptr, uintptr, int, int, int, int, uint32) (*D3D11ZeroCopyVP, error) {
	return nil, errors.New("rdpd-vp: unavailable on non-Windows host")
}

func (p *D3D11ZeroCopyVP) ConvertToNV12Sample(uintptr) (uintptr, uintptr, error) {
	return 0, 0, errors.New("rdpd-vp: unavailable on non-Windows host")
}

func (p *D3D11ZeroCopyVP) Close() {}
