//go:build !windows

package rdpd

import "errors"

func probeMFH264Encoder() (string, error) {
	return "", errors.New("media foundation unavailable on non-Windows host")
}

// ProbeMFHardwareCodecs returns nil on non-Windows hosts.
func ProbeMFHardwareCodecs() []string { return nil }

func startMFH264Encoder(_ H264EncoderConfig) (*mfH264Backend, error) {
	return nil, errors.New("media foundation unavailable on non-Windows host")
}

type mfH264Backend struct{}

func (b *mfH264Backend) writeRGBA([]byte) error       { return errors.New("unsupported") }
func (b *mfH264Backend) output() <-chan H264AccessUnit { return nil }
func (b *mfH264Backend) close() error                 { return nil }
func (b *mfH264Backend) isHardware() bool             { return false }
func (b *mfH264Backend) name() string                 { return "" }
func (b *mfH264Backend) requestKeyFrame()             {}
func (b *mfH264Backend) setBitrate(uint32)            {}
