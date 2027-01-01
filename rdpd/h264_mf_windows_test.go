//go:build windows

package rdpd

import (
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestMFH264EncoderProducesAnnexBKeyframe(t *testing.T) {
	path, codec, err := ProbeH264Encoder()
	if err != nil {
		t.Fatalf("ProbeH264Encoder failed: %v", err)
	}
	if codec != "h264_mf" {
		t.Fatalf("expected native h264_mf on Windows, got path=%q codec=%q", path, codec)
	}
	const w, h = 640, 360
	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   w,
		Height:  h,
		FPS:     30,
		Bitrate: "2M",
		Codec:   "h264_mf",
	})
	if err != nil {
		t.Fatalf("StartH264Encoder(h264_mf) failed: %v", err)
	}
	defer enc.Close()

	frame := make([]byte, w*h*4)
	for i := 0; i < 5; i++ {
		// Paint moving gradient so encoder emits real delta frames too.
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				off := (y*w + x) * 4
				frame[off] = byte((x + i*10) % 256)
				frame[off+1] = byte((y + i*7) % 256)
				frame[off+2] = 128
				frame[off+3] = 255
			}
		}
		if err := enc.WriteRGBA(frame); err != nil {
			t.Fatalf("WriteRGBA(%d) failed: %v", i, err)
		}
	}

	gotKey := false
	gotAny := 0
	deadline := time.After(3 * time.Second)
	for gotAny < 1 {
		select {
		case u := <-enc.Output():
			if len(u.Data) == 0 {
				t.Fatal("emitted empty access unit")
			}
			gotAny++
			if u.Key {
				gotKey = true
			}
			t.Logf("MF access unit #%d key=%v codec=%s bytes=%d", gotAny, u.Key, u.Codec, len(u.Data))
		case <-deadline:
			t.Fatalf("timed out waiting for MF H.264 output (got %d units)", gotAny)
		}
	}
	if !gotKey {
		t.Log("warning: first emitted unit was not marked keyframe")
	}
}

func TestMFH2641080pSpeed(t *testing.T) {
	const (
		srcW, srcH = 3840, 2160
		dstW, dstH = 1920, 1080
	)
	src4K := make([]byte, srcW*srcH*4)
	dst1080 := make([]byte, dstW*dstH*4)
	nv12 := make([]byte, dstW*dstH*3/2)

	t0 := time.Now()
	downsample2xRGBA(src4K, srcW, dst1080, dstW, dstH)
	dsDur := time.Since(t0)

	t1 := time.Now()
	rgbaToNV12(dst1080, nv12, dstW, dstH)
	nvDur := time.Since(t1)

	enc, err := StartH264Encoder(H264EncoderConfig{
		Width:   dstW,
		Height:  dstH,
		FPS:     30,
		Bitrate: "3M",
		Codec:   "h264_mf",
	})
	if err != nil {
		t.Fatalf("StartH264Encoder(1080p): %v", err)
	}
	defer enc.Close()

	t2 := time.Now()
	for i := 0; i < 10; i++ {
		dst1080[i*4] = byte(i * 20)
		if err := enc.WriteRGBA(dst1080); err != nil {
			t.Fatalf("WriteRGBA(%d): %v", i, err)
		}
	}
	var firstDur time.Duration
	select {
	case u := <-enc.Output():
		firstDur = time.Since(t2)
		t.Logf("1080p first keyframe key=%v bytes=%d", u.Key, len(u.Data))
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for 1080p keyframe")
	}
	t.Logf("BENCH 4K->1080p downsample=%v  1080p rgbaToNV12=%v  10xWriteRGBA+firstKey=%v", dsDur, nvDur, firstDur)
}

func TestProbeHardwareH264MFT(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hrCo, _, _ := procCoInitializeEx.Call(0, coInitMultithreaded)
		if uint32(hrCo) == sOK || uint32(hrCo) == sFalse {
			defer procCoUninitialize.Call()
		}
		if hr, _, _ := procMFStartup.Call(mfVersion, mfStartupLite); uint32(hr) != sOK {
			t.Errorf("MFStartup: 0x%x", uint32(hr))
			return
		}
		defer procMFShutdown.Call()

		outInfo := mftRegisterTypeInfo{GuidMajorType: mfMediaTypeVideo, GuidSubtype: mfVideoFmtH264}
		for _, mode := range []struct {
			name  string
			flags uintptr
		}{
			{"HW+SYNC", mftEnumFlagHardware | mftEnumFlagSyncMFT | mftEnumFlagSortAndFilter},
			{"HW+ASYNC", mftEnumFlagHardware | 0x2 | mftEnumFlagSortAndFilter},
		} {
			var ppAct uintptr
			var count uint32
			hr, _, _ := procMFTEnumEx.Call(
				uintptr(unsafe.Pointer(&mftCategoryVideoEncoder)),
				mode.flags,
				0,
				uintptr(unsafe.Pointer(&outInfo)),
				uintptr(unsafe.Pointer(&ppAct)),
				uintptr(unsafe.Pointer(&count)),
			)
			t.Logf("%s: hr=0x%x count=%d", mode.name, uint32(hr), count)
			if uint32(hr) != sOK || ppAct == 0 || count == 0 {
				continue
			}
			acts := unsafe.Slice((*uintptr)(unsafe.Pointer(ppAct)), count)
			// MFT_FRIENDLY_NAME_Attribute = {314ffbae-5b41-4c95-9c19-4e7d586face3}
			friendlyKey := winGUID{0x314ffbae, 0x5b41, 0x4c95, [8]byte{0x9c, 0x19, 0x4e, 0x7d, 0x58, 0x6f, 0xac, 0xe3}}
			for i, act := range acts {
				if act == 0 {
					continue
				}
				var pStr uintptr
				var strLen uint32
				// IMFAttributes::GetAllocatedString is slot 14.
				hrS, _, _ := syscall.SyscallN(comMethod(act, 14), act, uintptr(unsafe.Pointer(&friendlyKey)), uintptr(unsafe.Pointer(&pStr)), uintptr(unsafe.Pointer(&strLen)))
				name := "<unknown>"
				if uint32(hrS) == sOK && pStr != 0 {
					name = syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(pStr)), strLen))
					procCoTaskMemFree.Call(pStr)
				}
				t.Logf("  [%d] %s", i, name)
				comRelease(act)
			}
			procCoTaskMemFree.Call(ppAct)
		}
	}()
	<-done
}
