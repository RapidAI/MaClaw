//go:build !windows

package rdpd

import (
	"context"
	"errors"
)

// ParsecVDDDevice stub on non-Windows hosts.
type ParsecVDDDevice struct{}

// IsParsecVDDInstalled always returns false on non-Windows hosts.
func IsParsecVDDInstalled() bool { return false }

// OpenParsecVDD returns an error on non-Windows hosts.
func OpenParsecVDD() (*ParsecVDDDevice, error) {
	return nil, errors.New("vdd: unavailable on non-Windows host")
}

// StartHeadlessVDDIfNeeded is a no-op on non-Windows hosts.
func StartHeadlessVDDIfNeeded(context.Context, int, int) (func(), bool) { return func() {}, false }

// IsHeadlessVDDActive always returns false on non-Windows hosts.
func IsHeadlessVDDActive() bool { return false }

// SetPrimaryDisplayResolution is unsupported on non-Windows hosts.
func SetPrimaryDisplayResolution(int, int) (int, int, error) {
	return 0, 0, errors.New("vdd: unsupported")
}

func (d *ParsecVDDDevice) AddDisplay() (byte, error) { return 0, errors.New("vdd: unsupported") }
func (d *ParsecVDDDevice) RemoveDisplay(byte) error  { return errors.New("vdd: unsupported") }
func (d *ParsecVDDDevice) Update() error             { return errors.New("vdd: unsupported") }
func (d *ParsecVDDDevice) Close() error              { return nil }
