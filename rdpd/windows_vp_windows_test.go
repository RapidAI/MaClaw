//go:build windows

package rdpd

import (
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestD3D11ZeroCopyVPPipeline1080p(t *testing.T) {
	dev, ctx, devMgr, ok := createMFDXGIDeviceManager()
	if !ok || dev == 0 || ctx == 0 {
		t.Skip("D3D11 video device unavailable on this host")
	}
	defer comRelease(devMgr)
	defer comRelease(ctx)
	defer comRelease(dev)

	const w, h = 1920, 1080
	vp, err := NewD3D11ZeroCopyVP(dev, ctx, w, h, w, h, 30)
	if err != nil {
		t.Skipf("D3D11ZeroCopyVP unavailable: %v", err)
	}
	defer vp.Close()

	// Create a dummy GPU-resident BGRA texture simulating a DXGI desktop frame.
	desc := dxgiTexture2DDesc{
		Width:       w,
		Height:      h,
		MipLevels:   1,
		ArraySize:   1,
		Format:      dxgiFormatB8G8R8A8UNorm,
		SampleCount: 1,
		Usage:       0, // D3D11_USAGE_DEFAULT
		BindFlags:   d3d11BindRenderTarget,
	}
	var srcTex uintptr
	hr, _, _ := syscall.SyscallN(comMethod(dev, 5), dev, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&srcTex)))
	if uint32(hr) != 0 || srcTex == 0 {
		t.Fatalf("CreateTexture2D(BGRA): 0x%x", uint32(hr))
	}
	defer comRelease(srcTex)

	start := time.Now()
	const frames = 30
	for i := 0; i < frames; i++ {
		buf, _, err := vp.ConvertToNV12Sample(srcTex)
		if err != nil {
			t.Fatalf("ConvertToNV12Sample(%d): %v", i, err)
		}
		comRelease(buf)
	}
	elapsed := time.Since(start)
	t.Logf("BENCH D3D11ZeroCopyVP 1080p BGRA->NV12+MFCreateDXGISurfaceBuffer: %d frames in %v (%.2f ms/frame)",
		frames, elapsed, float64(elapsed.Microseconds())/1000.0/frames)

	// Also benchmark 4K -> 1080p GPU scaling + BGRA -> NV12.
	vp4k, err := NewD3D11ZeroCopyVP(dev, ctx, 3840, 2160, 1920, 1080, 30)
	if err != nil {
		t.Skipf("4K->1080p VideoProcessor unavailable: %v", err)
	}
	defer vp4k.Close()
	desc4k := desc
	desc4k.Width = 3840
	desc4k.Height = 2160
	var tex4k uintptr
	hr4k, _, _ := syscall.SyscallN(comMethod(dev, 5), dev, uintptr(unsafe.Pointer(&desc4k)), 0, uintptr(unsafe.Pointer(&tex4k)))
	if uint32(hr4k) == 0 && tex4k != 0 {
		defer comRelease(tex4k)
		s4k := time.Now()
		for i := 0; i < frames; i++ {
			buf, _, err := vp4k.ConvertToNV12Sample(tex4k)
			if err != nil {
				t.Fatalf("4K ConvertToNV12Sample(%d): %v", i, err)
			}
			comRelease(buf)
		}
		e4k := time.Since(s4k)
		t.Logf("BENCH D3D11ZeroCopyVP 4K->1080p scale+BGRA->NV12+MFCreateDXGISurfaceBuffer: %d frames in %v (%.2f ms/frame)",
			frames, e4k, float64(e4k.Microseconds())/1000.0/frames)
	}
}

func TestMFH264HardwareZeroCopyProbe(t *testing.T) {
	enc, err := startMFH264Encoder(H264EncoderConfig{
		Width:   1920,
		Height:  1080,
		FPS:     30,
		Bitrate: "4M",
	})
	if err != nil {
		t.Skipf("MF H.264 encoder unavailable: %v", err)
	}
	defer enc.close()
	t.Logf("ACTIVE ENCODER: hw=%v name=%q", enc.isHardware(), enc.encoderName.Load())
}
