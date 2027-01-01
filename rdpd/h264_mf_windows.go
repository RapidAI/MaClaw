//go:build windows

package rdpd

import (
	"errors"
	"fmt"
	"io"
	"log"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Pure-Go Windows Media Foundation H.264 Encoder MFT (zero CGO, zero ffmpeg).
// Uses CLSID_CMSH264EncoderMFT (always available on Windows 10/11) and accepts
// NV12 input converted from RGBA in Go, outputting Annex B H.264 access units.

var (
	modMFPlat             = syscall.NewLazyDLL("mfplat.dll")
	procMFStartup         = modMFPlat.NewProc("MFStartup")
	procMFShutdown        = modMFPlat.NewProc("MFShutdown")
	procMFCreateMediaType = modMFPlat.NewProc("MFCreateMediaType")
	procMFCreateSample    = modMFPlat.NewProc("MFCreateSample")
	procMFCreateMemoryBuf = modMFPlat.NewProc("MFCreateMemoryBuffer")
	procMFTEnumEx         = modMFPlat.NewProc("MFTEnumEx")
	mfProbeOnce           sync.Once
	mfProbeAvailable      bool
	mfProbeErr            error
)

const (
	mfVersion                 = 0x00020070 // MF_SDK_VERSION 0x0002 | MF_API_VERSION 0x0070
	mfStartupLite             = 1
	coInitMultithreaded       = 0x0
	clsCtxInprocServer        = 0x1
	mfVideoInterlaceProgress  = 2
	mfETransformNeedMoreInput = 0xC00D6D72
	mfETransformStreamChange  = 0xC00D6D61
	sOK                       = 0
	sFalse                    = 1
	rpcEChangedMode           = 0x80010106

	// MFT_MESSAGE_TYPE
	mftMsgNotifyBeginStreaming = 0x10000000
	mftMsgNotifyEndOfStream    = 0x10000002
	mftMsgNotifyStartOfStream  = 0x10000003
	mftMsgCommandDrain         = 0x00000001

	// AVEncH264VProfile
	mfH264ProfileBase = 66
)

// GUID definitions (exact Win32 byte order).
var (
	clsidCMSH264EncoderMFT   = winGUID{0x6ca50344, 0x051a, 0x4ded, [8]byte{0x97, 0x79, 0xa4, 0x33, 0x05, 0x16, 0x5e, 0x35}}
	mftCategoryVideoEncoder  = winGUID{0xf79eac7d, 0xe545, 0x4387, [8]byte{0xbd, 0xee, 0xd6, 0x47, 0xd7, 0xbd, 0xe4, 0x2a}}
	iidIMFTransform          = winGUID{0xbf94c121, 0x5b05, 0x4e6f, [8]byte{0x80, 0x00, 0xba, 0x59, 0x89, 0x61, 0x41, 0x4d}}
	iidICodecAPI           = winGUID{0x901db4c7, 0x31ce, 0x41a2, [8]byte{0x85, 0xdc, 0x8f, 0xa0, 0xbf, 0x41, 0xb8, 0xda}}

	codecAPILowLatencyMode     = winGUID{0x9c27891a, 0xed7a, 0x40e1, [8]byte{0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}}
	codecAPIBPictureCount      = winGUID{0x8d390aac, 0xdc5c, 0x4200, [8]byte{0xb5, 0x7f, 0x81, 0x4d, 0x04, 0xba, 0xba, 0xb2}}
	codecAPIMPAGOPSize         = winGUID{0x95f31b26, 0x95a4, 0x41aa, [8]byte{0x93, 0x03, 0x24, 0x6a, 0x7f, 0xc6, 0xee, 0xf1}}

	mfMediaTypeVideo = winGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtH264   = winGUID{0x34363248, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtNV12   = winGUID{0x3231564e, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}

	mfMTMajorType       = winGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	mfMTSubtype         = winGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	mfMTAvgBitrate      = winGUID{0x20332624, 0xfb0d, 0x4d9e, [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}}
	mfMTInterlaceMode   = winGUID{0xe2724bb8, 0xe676, 0x4806, [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd}}
	mfMTFrameSize       = winGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	mfMTFrameRate       = winGUID{0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	mfMTMPEG2Profile    = winGUID{0xad76a80b, 0x2d5c, 0x4e0b, [8]byte{0xb3, 0x75, 0x64, 0xe5, 0x20, 0x13, 0x70, 0x36}}
	mfMTPixelAspectRat  = winGUID{0xc6376a1e, 0x8d0a, 0x4027, [8]byte{0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}}
)

type mftOutputStreamInfo struct {
	DwFlags     uint32
	CbSize      uint32
	CbAlignment uint32
}

type mftOutputDataBuffer struct {
	DwStreamID uint32
	PSample    uintptr
	DwStatus   uint32
	PEvents    uintptr
}

const (
	mftOutputStreamProvidesSamples = 0x00000100
)

type mftRegisterTypeInfo struct {
	GuidMajorType winGUID
	GuidSubtype   winGUID
}

const (
	mftEnumFlagSyncMFT       = 0x00000001
	mftEnumFlagHardware      = 0x00000004
	mftEnumFlagSortAndFilter = 0x00000040
)

// createBestH264MFT prefers a synchronous GPU hardware H.264 encoder MFT
// (Intel QSV / NVIDIA NVENC / AMD AMF via MFTEnumEx) and falls back cleanly
// to Microsoft's built-in CMSH264EncoderMFT when no hardware MFT is available.
func createBestH264MFT() (uintptr, bool, error) {
	outTypeInfo := mftRegisterTypeInfo{
		GuidMajorType: mfMediaTypeVideo,
		GuidSubtype:   mfVideoFmtH264,
	}
	var ppActivate uintptr
	var count uint32
	hrEnum, _, _ := procMFTEnumEx.Call(
		uintptr(unsafe.Pointer(&mftCategoryVideoEncoder)),
		mftEnumFlagHardware|mftEnumFlagSyncMFT|mftEnumFlagSortAndFilter,
		0,
		uintptr(unsafe.Pointer(&outTypeInfo)),
		uintptr(unsafe.Pointer(&ppActivate)),
		uintptr(unsafe.Pointer(&count)),
	)
	if uint32(hrEnum) == sOK && ppActivate != 0 && count > 0 {
		activates := unsafe.Slice((*uintptr)(unsafe.Pointer(ppActivate)), count)
		var mft uintptr
		for _, act := range activates {
			if act == 0 {
				continue
			}
			if mft == 0 {
				// IMFActivate::ActivateObject is vtable slot 33 (IUnknown 0-2, IMFAttributes 3-32).
				hrAct, _, _ := syscall.SyscallN(comMethod(act, 33), act, uintptr(unsafe.Pointer(&iidIMFTransform)), uintptr(unsafe.Pointer(&mft)))
				if uint32(hrAct) != sOK {
					mft = 0
				}
			}
			comRelease(act)
		}
		_, _, _ = procCoTaskMemFree.Call(ppActivate)
		if mft != 0 {
			return mft, true, nil
		}
	}
	var mft uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidCMSH264EncoderMFT)),
		0,
		clsCtxInprocServer,
		uintptr(unsafe.Pointer(&iidIMFTransform)),
		uintptr(unsafe.Pointer(&mft)),
	)
	if uint32(hr) != sOK || mft == 0 {
		return 0, false, fmt.Errorf("CoCreateInstance(CMSH264EncoderMFT): 0x%x", uint32(hr))
	}
	return mft, false, nil
}

// probeMFH264Encoder verifies that Windows Media Foundation and an H.264 encoder MFT
// (hardware preferred, CMSH264EncoderMFT fallback) can be instantiated on this host.
func probeMFH264Encoder() (string, error) {
	mfProbeOnce.Do(func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			hrCo, _, _ := procCoInitializeEx.Call(0, coInitMultithreaded)
			coOK := uint32(hrCo) == sOK || uint32(hrCo) == sFalse
			if coOK {
				defer procCoUninitialize.Call()
			}
			if uint32(hrCo) != sOK && uint32(hrCo) != sFalse && uint32(hrCo) != rpcEChangedMode {
				mfProbeErr = fmt.Errorf("CoInitializeEx: 0x%x", uint32(hrCo))
				return
			}
			hrMF, _, _ := procMFStartup.Call(mfVersion, mfStartupLite)
			if uint32(hrMF) != sOK {
				mfProbeErr = fmt.Errorf("MFStartup: 0x%x", uint32(hrMF))
				return
			}
			defer procMFShutdown.Call()
			var mft uintptr
			hr, _, _ := procCoCreateInstance.Call(
				uintptr(unsafe.Pointer(&clsidCMSH264EncoderMFT)),
				0,
				clsCtxInprocServer,
				uintptr(unsafe.Pointer(&iidIMFTransform)),
				uintptr(unsafe.Pointer(&mft)),
			)
			if uint32(hr) != sOK || mft == 0 {
				mfProbeErr = fmt.Errorf("CoCreateInstance(CMSH264EncoderMFT): 0x%x", uint32(hr))
				return
			}
			comRelease(mft)
			mfProbeAvailable = true
		}()
		<-done
	})
	if !mfProbeAvailable {
		return "", mfProbeErr
	}
	return "h264_mf", nil
}

func parseBitrateBPS(s string) uint32 {
	t := strings.TrimSpace(strings.ToUpper(s))
	if t == "" {
		return 4_000_000
	}
	mult := uint64(1)
	if strings.HasSuffix(t, "M") {
		mult = 1_000_000
		t = strings.TrimSuffix(t, "M")
	} else if strings.HasSuffix(t, "K") {
		mult = 1_000
		t = strings.TrimSuffix(t, "K")
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
	if err != nil || v <= 0 {
		return 4_000_000
	}
	bps := uint64(v * float64(mult))
	if bps < 300_000 {
		bps = 300_000
	}
	if bps > 40_000_000 {
		bps = 40_000_000
	}
	return uint32(bps)
}

type mfWriteReq struct {
	pix []byte
	err chan error
}

type mfH264Backend struct {
	cfg       H264EncoderConfig
	reqCh     chan mfWriteReq
	doneCh    chan struct{}
	outCh     chan H264AccessUnit
	assembler *H264StreamAssembler
	mu        sync.Mutex
	closed    bool
}

func startMFH264Encoder(cfg H264EncoderConfig) (*mfH264Backend, error) {
	b := &mfH264Backend{
		cfg:       cfg,
		reqCh:     make(chan mfWriteReq, 2),
		doneCh:    make(chan struct{}),
		outCh:     make(chan H264AccessUnit, 16),
		assembler: NewH264StreamAssembler(),
	}
	initErr := make(chan error, 1)
	go b.runThread(initErr)
	if err := <-initErr; err != nil {
		return nil, err
	}
	return b, nil
}

func mfAttrSetGUID(obj uintptr, key *winGUID, val *winGUID) uint32 {
	// IMFAttributes::SetGUID is vtable slot 24 (IUnknown 0-2, IMFAttributes 3-32).
	hr, _, _ := syscall.SyscallN(comMethod(obj, 24), obj, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(val)))
	return uint32(hr)
}

func mfAttrSetUINT32(obj uintptr, key *winGUID, val uint32) uint32 {
	// IMFAttributes::SetUINT32 is vtable slot 21.
	hr, _, _ := syscall.SyscallN(comMethod(obj, 21), obj, uintptr(unsafe.Pointer(key)), uintptr(val))
	return uint32(hr)
}

func mfAttrSetUINT64(obj uintptr, key *winGUID, val uint64) uint32 {
	// IMFAttributes::SetUINT64 is vtable slot 22.
	hr, _, _ := syscall.SyscallN(comMethod(obj, 22), obj, uintptr(unsafe.Pointer(key)), uintptr(val))
	return uint32(hr)
}

func mfPackU32Pair(hi, lo uint32) uint64 {
	return (uint64(hi) << 32) | uint64(lo)
}

func (b *mfH264Backend) runThread(initErr chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(b.outCh)
	defer close(b.doneCh)

	hrCo, _, _ := procCoInitializeEx.Call(0, coInitMultithreaded)
	coOK := uint32(hrCo) == sOK || uint32(hrCo) == sFalse
	if coOK {
		defer procCoUninitialize.Call()
	}
	if uint32(hrCo) != sOK && uint32(hrCo) != sFalse && uint32(hrCo) != rpcEChangedMode {
		initErr <- fmt.Errorf("CoInitializeEx: 0x%x", uint32(hrCo))
		return
	}
	hrMF, _, _ := procMFStartup.Call(mfVersion, mfStartupLite)
	if uint32(hrMF) != sOK {
		initErr <- fmt.Errorf("MFStartup: 0x%x", uint32(hrMF))
		return
	}
	defer procMFShutdown.Call()

	mft, isHW, mftErr := createBestH264MFT()
	if mftErr != nil {
		initErr <- mftErr
		return
	}
	defer func() {
		if mft != 0 {
			comRelease(mft)
		}
	}()

	w, h := uint32(b.cfg.Width), uint32(b.cfg.Height)
	fps := uint32(b.cfg.FPS)
	bps := parseBitrateBPS(b.cfg.Bitrate)

	configure := func(cand uintptr) (outType, inType uintptr, err error) {
		// Configure ultra-low-latency encoding BEFORE SetOutputType/SetInputType
		// so the MFT initializes with 0-frame lookahead and 0 B-frames.
		var codecAPI uintptr
		hrCA, _, _ := syscall.SyscallN(comMethod(cand, 0), cand, uintptr(unsafe.Pointer(&iidICodecAPI)), uintptr(unsafe.Pointer(&codecAPI)))
		if uint32(hrCA) == sOK && codecAPI != 0 {
			setCodecBool := func(name string, api *winGUID, v bool) {
				var va [24]byte
				*(*uint16)(unsafe.Pointer(&va[0])) = 11 // VT_BOOL
				if v {
					*(*int16)(unsafe.Pointer(&va[8])) = -1 // VARIANT_TRUE
				}
				hrSet, _, _ := syscall.SyscallN(comMethod(codecAPI, 9), codecAPI, uintptr(unsafe.Pointer(api)), uintptr(unsafe.Pointer(&va[0])))
				if uint32(hrSet) != sOK {
					log.Printf("[rdpd-mf] ICodecAPI.SetValue(%s) hr=0x%x", name, uint32(hrSet))
				}
			}
			setCodecU32 := func(name string, api *winGUID, v uint32) {
				var va [24]byte
				*(*uint16)(unsafe.Pointer(&va[0])) = 19 // VT_UI4
				*(*uint32)(unsafe.Pointer(&va[8])) = v
				hrSet, _, _ := syscall.SyscallN(comMethod(codecAPI, 9), codecAPI, uintptr(unsafe.Pointer(api)), uintptr(unsafe.Pointer(&va[0])))
				if uint32(hrSet) != sOK {
					log.Printf("[rdpd-mf] ICodecAPI.SetValue(%s) hr=0x%x", name, uint32(hrSet))
				}
			}
			setCodecBool("LowLatencyMode", &codecAPILowLatencyMode, true)
			setCodecU32("BPictureCount", &codecAPIBPictureCount, 0)
			setCodecU32("GOPSize", &codecAPIMPAGOPSize, fps)
			comRelease(codecAPI)
		}
		hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&outType)))
		if uint32(hr) != sOK || outType == 0 {
			return 0, 0, fmt.Errorf("MFCreateMediaType(out): 0x%x", uint32(hr))
		}
		mfAttrSetGUID(outType, &mfMTMajorType, &mfMediaTypeVideo)
		mfAttrSetGUID(outType, &mfMTSubtype, &mfVideoFmtH264)
		mfAttrSetUINT32(outType, &mfMTAvgBitrate, bps)
		mfAttrSetUINT32(outType, &mfMTInterlaceMode, mfVideoInterlaceProgress)
		mfAttrSetUINT64(outType, &mfMTFrameSize, mfPackU32Pair(w, h))
		mfAttrSetUINT64(outType, &mfMTFrameRate, mfPackU32Pair(fps, 1))
		mfAttrSetUINT32(outType, &mfMTMPEG2Profile, mfH264ProfileBase)
		mfAttrSetUINT64(outType, &mfMTPixelAspectRat, mfPackU32Pair(1, 1))
		hr, _, _ = syscall.SyscallN(comMethod(cand, 16), cand, 0, outType, 0)
		if uint32(hr) != sOK {
			comRelease(outType)
			return 0, 0, fmt.Errorf("IMFTransform.SetOutputType(H264): 0x%x", uint32(hr))
		}
		hr, _, _ = procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&inType)))
		if uint32(hr) != sOK || inType == 0 {
			comRelease(outType)
			return 0, 0, fmt.Errorf("MFCreateMediaType(in): 0x%x", uint32(hr))
		}
		mfAttrSetGUID(inType, &mfMTMajorType, &mfMediaTypeVideo)
		mfAttrSetGUID(inType, &mfMTSubtype, &mfVideoFmtNV12)
		mfAttrSetUINT32(inType, &mfMTInterlaceMode, mfVideoInterlaceProgress)
		mfAttrSetUINT64(inType, &mfMTFrameSize, mfPackU32Pair(w, h))
		mfAttrSetUINT64(inType, &mfMTFrameRate, mfPackU32Pair(fps, 1))
		mfAttrSetUINT64(inType, &mfMTPixelAspectRat, mfPackU32Pair(1, 1))
		hr, _, _ = syscall.SyscallN(comMethod(cand, 15), cand, 0, inType, 0)
		if uint32(hr) != sOK {
			comRelease(inType)
			comRelease(outType)
			return 0, 0, fmt.Errorf("IMFTransform.SetInputType(NV12): 0x%x", uint32(hr))
		}
		return outType, inType, nil
	}

	outType, inType, cfgErr := configure(mft)
	if cfgErr != nil && isHW {
		log.Printf("[rdpd-mf] hardware MFT configure failed (%v), falling back to CMSH264EncoderMFT", cfgErr)
		comRelease(mft)
		var swMFT uintptr
		hrSW, _, _ := procCoCreateInstance.Call(
			uintptr(unsafe.Pointer(&clsidCMSH264EncoderMFT)),
			0,
			clsCtxInprocServer,
			uintptr(unsafe.Pointer(&iidIMFTransform)),
			uintptr(unsafe.Pointer(&swMFT)),
		)
		if uint32(hrSW) != sOK || swMFT == 0 {
			initErr <- fmt.Errorf("CoCreateInstance(CMSH264EncoderMFT): 0x%x", uint32(hrSW))
			return
		}
		mft = swMFT
		isHW = false
		outType, inType, cfgErr = configure(mft)
	}
	if cfgErr != nil {
		initErr <- cfgErr
		return
	}
	defer comRelease(outType)
	defer comRelease(inType)

	// Query output buffer requirements (vtable slot 7: GetOutputStreamInfo).
	var outInfo mftOutputStreamInfo
	hr, _, _ := syscall.SyscallN(comMethod(mft, 7), mft, 0, uintptr(unsafe.Pointer(&outInfo)))
	if uint32(hr) != sOK {
		initErr <- fmt.Errorf("IMFTransform.GetOutputStreamInfo: 0x%x", uint32(hr))
		return
	}
	providesSamples := (outInfo.DwFlags & mftOutputStreamProvidesSamples) != 0
	outBufSize := outInfo.CbSize
	if outBufSize < 256*1024 {
		outBufSize = 256 * 1024
	}

	// IMFTransform::ProcessMessage is vtable slot 23.
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgNotifyBeginStreaming, 0)
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgNotifyStartOfStream, 0)

	log.Printf("[rdpd-mf] started H.264 MFT %dx%d @%dfps bitrate=%d hw=%v provides_samples=%v out_buf=%d",
		w, h, fps, bps, isHW, providesSamples, outBufSize)
	initErr <- nil

	nv12Size := int(w * h * 3 / 2)
	nv12 := make([]byte, nv12Size)
	frameDur := int64(10_000_000) / int64(fps) // 100ns units
	var frameIdx int64

	drainOutput := func() {
		for {
			var odb mftOutputDataBuffer
			var ownedSample uintptr
			var ownedBuf uintptr
			if !providesSamples {
				hrS, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&ownedSample)))
				if uint32(hrS) != sOK || ownedSample == 0 {
					return
				}
				hrB, _, _ := procMFCreateMemoryBuf.Call(uintptr(outBufSize), uintptr(unsafe.Pointer(&ownedBuf)))
				if uint32(hrB) != sOK || ownedBuf == 0 {
					comRelease(ownedSample)
					return
				}
				// IMFSample::AddBuffer is vtable slot 42.
				syscall.SyscallN(comMethod(ownedSample, 42), ownedSample, ownedBuf)
				odb.PSample = ownedSample
			}
			var status uint32
			// IMFTransform::ProcessOutput is vtable slot 25.
			hrOut, _, _ := syscall.SyscallN(comMethod(mft, 25), mft, 0, 1, uintptr(unsafe.Pointer(&odb)), uintptr(unsafe.Pointer(&status)))
			if uint32(hrOut) == mfETransformNeedMoreInput {
				if ownedBuf != 0 {
					comRelease(ownedBuf)
				}
				if ownedSample != 0 {
					comRelease(ownedSample)
				}
				return
			}
			if uint32(hrOut) == mfETransformStreamChange {
				if ownedBuf != 0 {
					comRelease(ownedBuf)
				}
				if ownedSample != 0 {
					comRelease(ownedSample)
				}
				continue
			}
			if uint32(hrOut) != sOK {
				log.Printf("[rdpd-mf] ProcessOutput unexpected hr=0x%x", uint32(hrOut))
				if ownedBuf != 0 {
					comRelease(ownedBuf)
				}
				if ownedSample != 0 {
					comRelease(ownedSample)
				}
				if odb.PSample != 0 && odb.PSample != ownedSample {
					comRelease(odb.PSample)
				}
				return
			}
			sample := odb.PSample
			if sample != 0 {
				var contBuf uintptr
				// IMFSample::ConvertToContiguousBuffer is vtable slot 41.
				hrC, _, _ := syscall.SyscallN(comMethod(sample, 41), sample, uintptr(unsafe.Pointer(&contBuf)))
				if uint32(hrC) == sOK && contBuf != 0 {
					var pData uintptr
					var maxLen, curLen uint32
					// IMFMediaBuffer::Lock is vtable slot 3.
					hrL, _, _ := syscall.SyscallN(comMethod(contBuf, 3), contBuf, uintptr(unsafe.Pointer(&pData)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))
					if uint32(hrL) == sOK && pData != 0 && curLen > 0 {
						chunk := make([]byte, curLen)
						copy(chunk, unsafe.Slice((*byte)(unsafe.Pointer(pData)), curLen))
						// IMFMediaBuffer::Unlock is vtable slot 4.
						syscall.SyscallN(comMethod(contBuf, 4), contBuf)
						b.emitAnnexB(chunk)
					} else {
						log.Printf("[rdpd-mf] Lock/len hr=0x%x curLen=%d", uint32(hrL), curLen)
					}
					comRelease(contBuf)
				} else {
					log.Printf("[rdpd-mf] ConvertToContiguousBuffer hr=0x%x", uint32(hrC))
				}
			}
			if ownedBuf != 0 {
				comRelease(ownedBuf)
			}
			if odb.PSample != 0 {
				comRelease(odb.PSample)
			}
			if odb.PEvents != 0 {
				comRelease(odb.PEvents)
			}
		}
	}

	for req := range b.reqCh {
		rgbaToNV12(req.pix, nv12, int(w), int(h))

		var inBuf uintptr
		hrB, _, _ := procMFCreateMemoryBuf.Call(uintptr(nv12Size), uintptr(unsafe.Pointer(&inBuf)))
		if uint32(hrB) != sOK || inBuf == 0 {
			req.err <- fmt.Errorf("MFCreateMemoryBuffer(in): 0x%x", uint32(hrB))
			continue
		}
		var pDst uintptr
		var maxLen, curLen uint32
		hrL, _, _ := syscall.SyscallN(comMethod(inBuf, 3), inBuf, uintptr(unsafe.Pointer(&pDst)), uintptr(unsafe.Pointer(&maxLen)), uintptr(unsafe.Pointer(&curLen)))
		if uint32(hrL) != sOK || pDst == 0 || int(maxLen) < nv12Size {
			comRelease(inBuf)
			req.err <- fmt.Errorf("IMFMediaBuffer.Lock(in): 0x%x", uint32(hrL))
			continue
		}
		copy(unsafe.Slice((*byte)(unsafe.Pointer(pDst)), nv12Size), nv12)
		syscall.SyscallN(comMethod(inBuf, 4), inBuf)
		// IMFMediaBuffer::SetCurrentLength is vtable slot 6.
		syscall.SyscallN(comMethod(inBuf, 6), inBuf, uintptr(nv12Size))

		var inSample uintptr
		hrS, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&inSample)))
		if uint32(hrS) != sOK || inSample == 0 {
			comRelease(inBuf)
			req.err <- fmt.Errorf("MFCreateSample(in): 0x%x", uint32(hrS))
			continue
		}
		// IMFSample::AddBuffer (slot 42), SetSampleTime (slot 36), SetSampleDuration (slot 38).
		syscall.SyscallN(comMethod(inSample, 42), inSample, inBuf)
		syscall.SyscallN(comMethod(inSample, 36), inSample, uintptr(frameIdx*frameDur))
		syscall.SyscallN(comMethod(inSample, 38), inSample, uintptr(frameDur))
		frameIdx++

		// IMFTransform::ProcessInput is vtable slot 24.
		hrIn, _, _ := syscall.SyscallN(comMethod(mft, 24), mft, 0, inSample, 0)
		comRelease(inBuf)
		comRelease(inSample)
		if uint32(hrIn) != sOK {
			drainOutput()
			req.err <- fmt.Errorf("IMFTransform.ProcessInput: 0x%x", uint32(hrIn))
			continue
		}
		drainOutput()
		req.err <- nil
	}

	// Flush remaining frames on close.
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgNotifyEndOfStream, 0)
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgCommandDrain, 0)
	drainOutput()
}

func (b *mfH264Backend) emitAnnexB(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	nals := SplitAnnexBNALs(chunk)
	if len(nals) == 0 {
		return
	}
	isKey := false
	hasSlice := false
	hasSPS := false
	hasPPS := false
	for _, n := range nals {
		switch n.Type {
		case 7: // SPS
			hasSPS = true
			b.assembler.sps = append([]byte(nil), n.Data...)
			if c := codecFromSPS(n.Data); c != "" {
				b.assembler.codec = c
			}
		case 8: // PPS
			hasPPS = true
			b.assembler.pps = append([]byte(nil), n.Data...)
		case 5: // IDR slice
			isKey = true
			hasSlice = true
		case 1: // Non-IDR slice
			hasSlice = true
		}
	}
	if !hasSlice {
		return
	}
	payload := chunk
	if isKey && (!hasSPS || !hasPPS) && len(b.assembler.sps) > 0 && len(b.assembler.pps) > 0 {
		payload = make([]byte, 0, len(b.assembler.sps)+len(b.assembler.pps)+len(chunk))
		payload = append(payload, b.assembler.sps...)
		payload = append(payload, b.assembler.pps...)
		payload = append(payload, chunk...)
	}
	u := H264AccessUnit{
		Key:   isKey,
		Codec: b.assembler.codec,
		Data:  payload,
	}
	select {
	case b.outCh <- u:
	default:
		if u.Key {
			select {
			case <-b.outCh:
			default:
			}
			select {
			case b.outCh <- u:
			default:
			}
		}
	}
}

func (b *mfH264Backend) writeRGBA(pix []byte) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return io.ErrClosedPipe
	}
	req := mfWriteReq{pix: pix, err: make(chan error, 1)}
	select {
	case b.reqCh <- req:
		b.mu.Unlock()
	default:
		b.mu.Unlock()
		return nil // drop frame under backpressure instead of stalling capture loop
	}
	select {
	case err := <-req.err:
		return err
	case <-time.After(2 * time.Second):
		return errors.New("media foundation encode timeout")
	}
}

func (b *mfH264Backend) output() <-chan H264AccessUnit { return b.outCh }

func (b *mfH264Backend) close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	close(b.reqCh)
	b.mu.Unlock()
	<-b.doneCh
	return nil
}

// rgbaToNV12 converts packed RGBA pixels (width x height, both even) to NV12
// using integer BT.601 studio-swing coefficients.
func rgbaToNV12(rgba, nv12 []byte, width, height int) {
	yPlane := nv12[:width*height]
	uvPlane := nv12[width*height:]
	for y := 0; y < height; y++ {
		rowOff := y * width * 4
		yOff := y * width
		for x := 0; x < width; x++ {
			p := rowOff + x*4
			r := int(rgba[p])
			g := int(rgba[p+1])
			bl := int(rgba[p+2])
			yy := ((66*r + 129*g + 25*bl + 128) >> 8) + 16
			if yy < 16 {
				yy = 16
			} else if yy > 235 {
				yy = 235
			}
			yPlane[yOff+x] = byte(yy)
			if (y&1) == 0 && (x&1) == 0 {
				u := ((-38*r - 74*g + 112*bl + 128) >> 8) + 128
				v := ((112*r - 94*g - 18*bl + 128) >> 8) + 128
				if u < 16 {
					u = 16
				} else if u > 240 {
					u = 240
				}
				if v < 16 {
					v = 16
				} else if v > 240 {
					v = 240
				}
				uvIdx := (y>>1)*width + x
				uvPlane[uvIdx] = byte(u)
				uvPlane[uvIdx+1] = byte(v)
			}
		}
	}
}
