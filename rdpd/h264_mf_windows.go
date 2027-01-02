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
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
	"unicode/utf16"
)

// Pure-Go Windows Media Foundation H.264 Encoder MFT (zero CGO, zero ffmpeg).
// Uses CLSID_CMSH264EncoderMFT (always available on Windows 10/11) and accepts
// NV12 input converted from RGBA in Go, outputting Annex B H.264 access units.

var (
	modMFPlat             = syscall.NewLazyDLL("mfplat.dll")
	procMFStartup         = modMFPlat.NewProc("MFStartup")
	procMFShutdown        = modMFPlat.NewProc("MFShutdown")
	procMFCreateMediaType      = modMFPlat.NewProc("MFCreateMediaType")
	procMFCreateSample         = modMFPlat.NewProc("MFCreateSample")
	procMFCreateMemoryBuf      = modMFPlat.NewProc("MFCreateMemoryBuffer")
	procMFTEnumEx              = modMFPlat.NewProc("MFTEnumEx")
	procMFCreateDXGIDevManager = modMFPlat.NewProc("MFCreateDXGIDeviceManager")
	mfProbeOnce                sync.Once
	mfProbeAvailable      bool
	mfProbeErr            error
	mfFailedHWMFTs        sync.Map // name -> true: skip HW MFTs that failed runtime probe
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
	mftMsgCommandDrain         = 0x00000001
	mftMsgSetD3DManager        = 0x00000002
	mftMsgNotifyBeginStreaming = 0x10000000
	mftMsgNotifyEndOfStream    = 0x10000002
	mftMsgNotifyStartOfStream  = 0x10000003

	d3d11CreateDeviceVideoSupport = 0x00000800

	// AVEncH264VProfile
	mfH264ProfileBase = 66
	mfH264ProfileHigh = 100

	// IMFMediaEventGenerator::GetEvent flags & MediaEventType values
	mfEventFlagNoWait        = 0x00000001
	mfENoEventsAvailable     = 0xC00D3E80
	meTransformNeedInput     = 600
	meTransformHaveOutput    = 601
	meTransformDrainComplete = 602
)

// GUID definitions (exact Win32 byte order).
var (
	clsidCMSH264EncoderMFT   = winGUID{0x6ca50344, 0x051a, 0x4ded, [8]byte{0x97, 0x79, 0xa4, 0x33, 0x05, 0x16, 0x5e, 0x35}}
	mftCategoryVideoEncoder  = winGUID{0xf79eac7d, 0xe545, 0x4387, [8]byte{0xbd, 0xee, 0xd6, 0x47, 0xd7, 0xbd, 0xe4, 0x2a}}
	iidIMFTransform          = winGUID{0xbf94c121, 0x5b05, 0x4e6f, [8]byte{0x80, 0x00, 0xba, 0x59, 0x89, 0x61, 0x41, 0x4d}}
	iidICodecAPI             = winGUID{0x901db4c7, 0x31ce, 0x41a2, [8]byte{0x85, 0xdc, 0x8f, 0xa0, 0xbf, 0x41, 0xb8, 0xda}}
	iidIMFMediaEventGen      = winGUID{0x2cd0bd52, 0xbcd5, 0x4b89, [8]byte{0xb6, 0x2c, 0xea, 0xdc, 0x0c, 0x03, 0x1e, 0x7d}}
	iidID3D10Multithread     = winGUID{0x9b7e4e00, 0x342c, 0x4106, [8]byte{0xa1, 0x9f, 0x4f, 0x27, 0x04, 0xf6, 0x89, 0xf0}}

	mfTransformAsync         = winGUID{0xf81a699a, 0x649a, 0x497d, [8]byte{0x8c, 0x73, 0x29, 0xf8, 0xfe, 0xd6, 0xad, 0x7a}}
	mfTransformAsyncUnlock   = winGUID{0xe5666d6b, 0x3422, 0x4eb6, [8]byte{0xa4, 0x21, 0xda, 0x7d, 0xb1, 0xf8, 0xe2, 0x07}}
	mftFriendlyNameAttr      = winGUID{0x314ffbae, 0x5b41, 0x4c95, [8]byte{0x9c, 0x19, 0x4e, 0x7d, 0x58, 0x6f, 0xac, 0xe3}}

	codecAPILowLatencyMode     = winGUID{0x9c27891a, 0xed7a, 0x40e1, [8]byte{0x88, 0xe8, 0xb2, 0x27, 0x27, 0xa0, 0x24, 0xee}}
	codecAPIBPictureCount      = winGUID{0x8d390aac, 0xdc5c, 0x4200, [8]byte{0xb5, 0x7f, 0x81, 0x4d, 0x04, 0xba, 0xba, 0xb2}}
	codecAPIMPAGOPSize         = winGUID{0x95f31b26, 0x95a4, 0x41aa, [8]byte{0x93, 0x03, 0x24, 0x6a, 0x7f, 0xc6, 0xee, 0xf1}}
	codecAPIQualityVsSpeed     = winGUID{0x98332df8, 0x03cd, 0x476b, [8]byte{0x89, 0xfa, 0x3f, 0x9e, 0x44, 0x2d, 0xec, 0x9f}}
	codecAPIForceKeyFrame      = winGUID{0x398c1b98, 0x8353, 0x475a, [8]byte{0x9e, 0xf2, 0x8f, 0x26, 0x5d, 0x26, 0x03, 0x45}}
	codecAPIMeanBitRate        = winGUID{0xf7222374, 0x2144, 0x4815, [8]byte{0xb5, 0x50, 0xa3, 0x7f, 0x8e, 0x12, 0xee, 0x52}}
	codecAPIRateControlMode    = winGUID{0x1c0608e9, 0x370c, 0x4710, [8]byte{0x8a, 0x58, 0xcb, 0x61, 0x81, 0xc4, 0x24, 0x23}}
	codecAPICommonQuality      = winGUID{0xfcbf57a3, 0x7ea5, 0x4b0c, [8]byte{0x96, 0x44, 0x69, 0xb4, 0x0c, 0x39, 0xc3, 0x91}}

	mfMediaTypeVideo = winGUID{0x73646976, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtH264   = winGUID{0x34363248, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtHEVC   = winGUID{0x43564548, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtAV1    = winGUID{0x31305641, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mfVideoFmtNV12   = winGUID{0x3231564e, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}

	mfMTMajorType       = winGUID{0x48eba18e, 0xf8c9, 0x4687, [8]byte{0xbf, 0x11, 0x0a, 0x74, 0xc9, 0xf9, 0x6a, 0x8f}}
	mfMTSubtype         = winGUID{0xf7e34c9a, 0x42e8, 0x4714, [8]byte{0xb7, 0x4b, 0xcb, 0x29, 0xd7, 0x2c, 0x35, 0xe5}}
	mfMTAvgBitrate      = winGUID{0x20332624, 0xfb0d, 0x4d9e, [8]byte{0xbd, 0x0d, 0xcb, 0xf6, 0x78, 0x6c, 0x10, 0x2e}}
	mfMTInterlaceMode   = winGUID{0xe2724bb8, 0xe676, 0x4806, [8]byte{0xb4, 0xb2, 0xa8, 0xd6, 0xef, 0xb4, 0x4c, 0xcd}}
	mfMTFrameSize       = winGUID{0x1652c33d, 0xd6b2, 0x4012, [8]byte{0xb8, 0x34, 0x72, 0x03, 0x08, 0x49, 0xa3, 0x7d}}
	mfMTFrameRate       = winGUID{0xc459a2e8, 0x3d2c, 0x4e44, [8]byte{0xb1, 0x32, 0xfe, 0xe5, 0x15, 0x6c, 0x7b, 0xb0}}
	mfMTMPEG2Profile    = winGUID{0xad76a80b, 0x2d5c, 0x4e0b, [8]byte{0xb3, 0x75, 0x64, 0xe5, 0x20, 0x13, 0x70, 0x36}}
	mfMTPixelAspectRat  = winGUID{0xc6376a1e, 0x8d0a, 0x4027, [8]byte{0xbe, 0x45, 0x6d, 0x9a, 0x0a, 0xd3, 0x9b, 0xb6}}
	mfMTDefaultStride   = winGUID{0x644b4e48, 0x1e02, 0x4516, [8]byte{0xb0, 0xeb, 0xc0, 0x1c, 0xa9, 0xd4, 0x9a, 0xc6}}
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
	mftEnumFlagAsyncMFT      = 0x00000002
	mftEnumFlagHardware      = 0x00000004
	mftEnumFlagSortAndFilter = 0x00000040
)

type hwMFTCandidate struct {
	activate uintptr
	name     string
}

func mfAttrGetString(obj uintptr, key *winGUID) string {
	// IMFAttributes::GetStringLength (slot 11), GetString (slot 12).
	var length uint32
	hr, _, _ := syscall.SyscallN(comMethod(obj, 11), obj, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&length)))
	if uint32(hr) != sOK || length == 0 || length > 512 {
		return ""
	}
	buf := make([]uint16, length+1)
	var written uint32
	hr, _, _ = syscall.SyscallN(comMethod(obj, 12), obj, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&written)))
	if uint32(hr) != sOK {
		return ""
	}
	if int(written) > len(buf) {
		written = uint32(len(buf))
	}
	for written > 0 && buf[written-1] == 0 {
		written--
	}
	return string(utf16.Decode(buf[:written]))
}

func mfAttrGetUINT32(obj uintptr, key *winGUID) (uint32, bool) {
	// IMFAttributes::GetUINT32 is vtable slot 7.
	var val uint32
	hr, _, _ := syscall.SyscallN(comMethod(obj, 7), obj, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&val)))
	return val, uint32(hr) == sOK
}

// enumHardwareVideoMFTs returns ONLY genuine GPU hardware video encoder
// activation objects (Intel QuickSync, NVIDIA NVENC, AMD AMF) for the given
// Media Foundation subtype (H.264, HEVC, or AV1).
// Note: MFTEnumEx treats category flags as a UNION, so we pass ONLY
// MFT_ENUM_FLAG_HARDWARE (not SYNCMFT) to avoid mixing in software encoders.
func enumHardwareVideoMFTs(subtype winGUID, fallbackName string) []hwMFTCandidate {
	outTypeInfo := mftRegisterTypeInfo{
		GuidMajorType: mfMediaTypeVideo,
		GuidSubtype:   subtype,
	}
	var ppActivate uintptr
	var count uint32
	hrEnum, _, _ := procMFTEnumEx.Call(
		uintptr(unsafe.Pointer(&mftCategoryVideoEncoder)),
		mftEnumFlagHardware|mftEnumFlagSortAndFilter,
		0,
		uintptr(unsafe.Pointer(&outTypeInfo)),
		uintptr(unsafe.Pointer(&ppActivate)),
		uintptr(unsafe.Pointer(&count)),
	)
	if uint32(hrEnum) != sOK || ppActivate == 0 || count == 0 {
		return nil
	}
	defer procCoTaskMemFree.Call(ppActivate)
	raw := unsafe.Slice((*uintptr)(unsafe.Pointer(ppActivate)), count)
	out := make([]hwMFTCandidate, 0, len(raw))
	for _, a := range raw {
		if a != 0 {
			name := mfAttrGetString(a, &mftFriendlyNameAttr)
			if name == "" {
				name = fallbackName
			}
			out = append(out, hwMFTCandidate{activate: a, name: name})
		}
	}
	return out
}

// ProbeMFHardwareCodecs returns the list of advanced hardware video codecs
// ("av1", "hevc") with at least one untested/working GPU encoder MFT on this host.
func ProbeMFHardwareCodecs() []string {
	var codecs []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		hrCo, _, _ := procCoInitializeEx.Call(0, coInitMultithreaded)
		if uint32(hrCo) == sOK || uint32(hrCo) == sFalse {
			defer procCoUninitialize.Call()
		}
		if hrMF, _, _ := procMFStartup.Call(mfVersion, mfStartupLite); uint32(hrMF) != sOK {
			return
		}
		defer procMFShutdown.Call()
		check := func(name string, subtype winGUID, fallback string) {
			cands := enumHardwareVideoMFTs(subtype, fallback)
			ok := false
			for _, c := range cands {
				if !ok {
					if _, failed := mfFailedHWMFTs.Load(c.name); !failed {
						ok = true
					}
				}
				if c.activate != 0 {
					comRelease(c.activate)
				}
			}
			if ok {
				codecs = append(codecs, name)
			}
		}
		check("av1", mfVideoFmtAV1, "Hardware AV1 MFT")
		check("hevc", mfVideoFmtHEVC, "Hardware HEVC MFT")
	}()
	<-done
	return codecs
}

// createMFDXGIDeviceManager creates a D3D11 hardware device with video support
// wrapped in an IMFDXGIDeviceManager so GPU hardware MFTs (AMD AMF, Intel QSV,
// NVIDIA NVENC) can initialize hardware encoding.
func createMFDXGIDeviceManager() (d3dDev, d3dCtx, devMgr uintptr, ok bool) {
	if procMFCreateDXGIDevManager.Find() != nil || procD3D11CreateDevice.Find() != nil {
		return 0, 0, 0, false
	}
	var featureLevel uint32
	hr, _, _ := procD3D11CreateDevice.Call(
		0,
		d3dDriverTypeHardware,
		0,
		d3d11CreateDeviceVideoSupport,
		0,
		0,
		d3d11SDKVersion,
		uintptr(unsafe.Pointer(&d3dDev)),
		uintptr(unsafe.Pointer(&featureLevel)),
		uintptr(unsafe.Pointer(&d3dCtx)),
	)
	if uint32(hr) != sOK || d3dDev == 0 {
		return 0, 0, 0, false
	}
	// Enable multithread protection (required by Media Foundation D3D11 MFTs).
	var mt uintptr
	hrMT, _, _ := syscall.SyscallN(comMethod(d3dDev, 0), d3dDev, uintptr(unsafe.Pointer(&iidID3D10Multithread)), uintptr(unsafe.Pointer(&mt)))
	if uint32(hrMT) == sOK && mt != 0 {
		// ID3D10Multithread::SetMultithreadProtected is vtable slot 10.
		_, _, _ = syscall.SyscallN(comMethod(mt, 10), mt, 1)
		comRelease(mt)
	}
	var resetToken uint32
	hrMgr, _, _ := procMFCreateDXGIDevManager.Call(uintptr(unsafe.Pointer(&resetToken)), uintptr(unsafe.Pointer(&devMgr)))
	if uint32(hrMgr) != sOK || devMgr == 0 {
		if d3dCtx != 0 {
			comRelease(d3dCtx)
		}
		comRelease(d3dDev)
		return 0, 0, 0, false
	}
	// IMFDXGIDeviceManager::ResetDevice is vtable slot 7.
	hrReset, _, _ := syscall.SyscallN(comMethod(devMgr, 7), devMgr, d3dDev, uintptr(resetToken))
	if uint32(hrReset) != sOK {
		comRelease(devMgr)
		if d3dCtx != 0 {
			comRelease(d3dCtx)
		}
		comRelease(d3dDev)
		return 0, 0, 0, false
	}
	return d3dDev, d3dCtx, devMgr, true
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
	cfg           H264EncoderConfig
	reqCh         chan mfWriteReq
	doneCh        chan struct{}
	outCh         chan H264AccessUnit
	assembler     *H264StreamAssembler
	hevcVPS       []byte
	hevcSPS       []byte
	hevcPPS       []byte
	forceKey      atomic.Bool
	targetBitrate atomic.Uint32
	hwActive      atomic.Bool
	encoderName   atomic.Value
	mu            sync.Mutex
	closed        bool
}

func (b *mfH264Backend) isHardware() bool { return b.hwActive.Load() }
func (b *mfH264Backend) name() string {
	if v, ok := b.encoderName.Load().(string); ok {
		return v
	}
	return "h264_mf"
}
func (b *mfH264Backend) requestKeyFrame() { b.forceKey.Store(true) }
func (b *mfH264Backend) setBitrate(bps uint32) {
	if bps < 300_000 {
		bps = 300_000
	}
	if bps > 40_000_000 {
		bps = 40_000_000
	}
	b.targetBitrate.Store(bps)
}

func startMFH264Encoder(cfg H264EncoderConfig) (*mfH264Backend, error) {
	b := &mfH264Backend{
		cfg:       cfg,
		reqCh:     make(chan mfWriteReq, 2),
		doneCh:    make(chan struct{}),
		outCh:     make(chan H264AccessUnit, 4),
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
	defer boostThreadMMCSS("Games")()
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

	var mft uintptr
	var eventGen uintptr
	var d3dDev, d3dCtx, dxgiDevMgr uintptr
	var isHW bool
	var isAsync bool
	var encName string
	defer func() {
		if eventGen != 0 {
			comRelease(eventGen)
		}
		if mft != 0 {
			comRelease(mft)
		}
		if dxgiDevMgr != 0 {
			comRelease(dxgiDevMgr)
		}
		if d3dCtx != 0 {
			comRelease(d3dCtx)
		}
		if d3dDev != 0 {
			comRelease(d3dDev)
		}
	}()

	w, h := uint32(b.cfg.Width), uint32(b.cfg.Height)
	fps := uint32(b.cfg.FPS)
	bps := parseBitrateBPS(b.cfg.Bitrate)

	targetSubtype := mfVideoFmtH264
	codecLabel := "H.264"
	switch strings.ToLower(strings.TrimSpace(b.cfg.Codec)) {
	case "hevc_mf":
		targetSubtype = mfVideoFmtHEVC
		codecLabel = "HEVC"
	case "av1_mf":
		targetSubtype = mfVideoFmtAV1
		codecLabel = "AV1"
	}

	configure := func(cand uintptr, devMgr uintptr) (outType, inType, evGen uintptr, async bool, err error) {
		// Detect & unlock Async Hardware MFTs (Intel QuickSync / NVIDIA NVENC / AMD AMF)
		// BEFORE touching ICodecAPI or SetOutputType/SetInputType.
		var attrs uintptr
		// IMFTransform::GetAttributes is vtable slot 8.
		hrAttr, _, _ := syscall.SyscallN(comMethod(cand, 8), cand, uintptr(unsafe.Pointer(&attrs)))
		if uint32(hrAttr) == sOK && attrs != 0 {
			if asyncVal, ok := mfAttrGetUINT32(attrs, &mfTransformAsync); ok && asyncVal != 0 {
				async = true
				hrUnlock := mfAttrSetUINT32(attrs, &mfTransformAsyncUnlock, 1)
				if hrUnlock != sOK {
					comRelease(attrs)
					return 0, 0, 0, false, fmt.Errorf("MF_TRANSFORM_ASYNC_UNLOCK: 0x%x", hrUnlock)
				}
			}
			comRelease(attrs)
		}
		if devMgr != 0 {
			// Attach D3D11 DXGI Device Manager so GPU hardware MFTs can run on GPU.
			_, _, _ = syscall.SyscallN(comMethod(cand, 23), cand, mftMsgSetD3DManager, devMgr)
		}
		if async {
			hrEG, _, _ := syscall.SyscallN(comMethod(cand, 0), cand, uintptr(unsafe.Pointer(&iidIMFMediaEventGen)), uintptr(unsafe.Pointer(&evGen)))
			if uint32(hrEG) != sOK || evGen == 0 {
				return 0, 0, 0, false, fmt.Errorf("QueryInterface(IMFMediaEventGenerator): 0x%x", uint32(hrEG))
			}
		}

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
			// Long GOP (default 10s on LAN TCP WS, 15s on Hub relay/WAN) eliminates
			// periodic 2-4s IDR bandwidth spikes; keyframes are emitted on demand via
			// CODECAPI_AVEncVideoForceKeyFrame whenever a client requests recovery.
			gopSec := b.cfg.GOPSeconds
			if gopSec <= 0 {
				gopSec = 10
			}
			setCodecU32("GOPSize", &codecAPIMPAGOPSize, fps*uint32(gopSec))
			// Bias encoder toward lowest latency (fast mode) for interactive desktop.
			// Measured on DESKTOP-IOJ9BTN: QVS=15 encodes 1080p in ~18ms vs ~80ms at QVS=40.
			// Keep QVS=15 for low latency; pair with UnconstrainedVBR + high target
			// quality (85) so CMSH264EncoderMFT lowers QP on crisp 4K text strokes
			// while respecting MeanBitRate ceiling and staying tiny on static frames.
			setCodecU32("QualityVsSpeed", &codecAPIQualityVsSpeed, 15)
			setCodecU32("RateControlMode", &codecAPIRateControlMode, 0) // eAVEncCommonRateControlMode_UnconstrainedVBR
			setCodecU32("CommonQuality", &codecAPICommonQuality, 85)
			comRelease(codecAPI)
		}
		setOutProfile := func(profile uint32) (uintptr, uint32) {
			var ot uintptr
			hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&ot)))
			if uint32(hr) != sOK || ot == 0 {
				return 0, uint32(hr)
			}
			mfAttrSetGUID(ot, &mfMTMajorType, &mfMediaTypeVideo)
			mfAttrSetGUID(ot, &mfMTSubtype, &targetSubtype)
			mfAttrSetUINT32(ot, &mfMTAvgBitrate, bps)
			mfAttrSetUINT32(ot, &mfMTInterlaceMode, mfVideoInterlaceProgress)
			mfAttrSetUINT64(ot, &mfMTFrameSize, mfPackU32Pair(w, h))
			mfAttrSetUINT64(ot, &mfMTFrameRate, mfPackU32Pair(fps, 1))
			if profile != 0 {
				mfAttrSetUINT32(ot, &mfMTMPEG2Profile, profile)
			}
			mfAttrSetUINT64(ot, &mfMTPixelAspectRat, mfPackU32Pair(1, 1))
			hr, _, _ = syscall.SyscallN(comMethod(cand, 16), cand, 0, ot, 0)
			if uint32(hr) != sOK {
				comRelease(ot)
				return 0, uint32(hr)
			}
			return ot, sOK
		}
		var hrOut uint32
		if targetSubtype == mfVideoFmtH264 {
			// Prefer High Profile (CABAC + 8x8 DCT = ~35% lower bitrate at equal text sharpness);
			// fall back to Baseline if an older MFT rejects High.
			outType, hrOut = setOutProfile(mfH264ProfileHigh)
			if hrOut != sOK {
				outType, hrOut = setOutProfile(mfH264ProfileBase)
			}
		} else {
			outType, hrOut = setOutProfile(0)
		}
		if hrOut != sOK || outType == 0 {
			if evGen != 0 {
				comRelease(evGen)
			}
			return 0, 0, 0, false, fmt.Errorf("IMFTransform.SetOutputType(%s): 0x%x", codecLabel, hrOut)
		}
		hr, _, _ := procMFCreateMediaType.Call(uintptr(unsafe.Pointer(&inType)))
		if uint32(hr) != sOK || inType == 0 {
			comRelease(outType)
			if evGen != 0 {
				comRelease(evGen)
			}
			return 0, 0, 0, false, fmt.Errorf("MFCreateMediaType(in): 0x%x", uint32(hr))
		}
		mfAttrSetGUID(inType, &mfMTMajorType, &mfMediaTypeVideo)
		mfAttrSetGUID(inType, &mfMTSubtype, &mfVideoFmtNV12)
		mfAttrSetUINT32(inType, &mfMTInterlaceMode, mfVideoInterlaceProgress)
		mfAttrSetUINT64(inType, &mfMTFrameSize, mfPackU32Pair(w, h))
		mfAttrSetUINT64(inType, &mfMTFrameRate, mfPackU32Pair(fps, 1))
		mfAttrSetUINT64(inType, &mfMTPixelAspectRat, mfPackU32Pair(1, 1))
		mfAttrSetUINT32(inType, &mfMTDefaultStride, w)
		hr, _, _ = syscall.SyscallN(comMethod(cand, 15), cand, 0, inType, 0)
		if uint32(hr) != sOK {
			comRelease(inType)
			comRelease(outType)
			if evGen != 0 {
				comRelease(evGen)
			}
			return 0, 0, 0, false, fmt.Errorf("IMFTransform.SetInputType(NV12): 0x%x", uint32(hr))
		}
		return outType, inType, evGen, async, nil
	}

	// Helper: probe a candidate hardware MFT with 1 dummy frame to guarantee
	// ProcessInput + ProcessOutput actually work on this GPU/session (e.g. AMD
	// AMF fails ProcessOutput under RDP or without GPU surfaces). If the probe
	// succeeds, the candidate is already streaming and ready; if it fails, we
	// reject it cleanly and try the next hardware MFT or software fallback.
	probeReadyMFT := func(cand, eg uintptr, async bool) (provides bool, bufSize uint32, initialNeed int, probedFrame bool, ok bool) {
		var oi mftOutputStreamInfo
		hrOI, _, _ := syscall.SyscallN(comMethod(cand, 7), cand, 0, uintptr(unsafe.Pointer(&oi)))
		if uint32(hrOI) != sOK {
			return false, 0, 0, false, false
		}
		provides = (oi.DwFlags & mftOutputStreamProvidesSamples) != 0
		bufSize = oi.CbSize
		if bufSize < 256*1024 {
			bufSize = 256 * 1024
		}
		_, _, _ = syscall.SyscallN(comMethod(cand, 23), cand, mftMsgNotifyBeginStreaming, 0)
		_, _, _ = syscall.SyscallN(comMethod(cand, 23), cand, mftMsgNotifyStartOfStream, 0)
		if !async {
			return provides, bufSize, 0, false, true
		}
		// For async hardware MFTs, wait briefly for METransformNeedInput, push 1
		// dummy frame, and verify ProcessOutput does not return a fatal error.
		// When a D3D11 device is attached, feed a genuine NV12 VRAM surface via
		// MFCreateDXGISurfaceBuffer so hardware MFTs (AMD AMF / NVENC / QSV)
		// do not reject CPU-only memory buffers during probe.
		var inBuf uintptr
		if d3dDev != 0 && procMFCreateDXGISurfaceBuffer.Find() == nil {
			nd := dxgiTexture2DDesc{
				Width:       w,
				Height:      h,
				MipLevels:   1,
				ArraySize:   1,
				Format:      dxgiFormatNV12,
				SampleCount: 1,
				Usage:       0, // D3D11_USAGE_DEFAULT (VRAM)
				BindFlags:   d3d11BindRenderTarget | d3d11BindVideoEncoder,
			}
			var probeTex uintptr
			hrT, _, _ := syscall.SyscallN(comMethod(d3dDev, 5), d3dDev, uintptr(unsafe.Pointer(&nd)), 0, uintptr(unsafe.Pointer(&probeTex)))
			if uint32(hrT) == sOK && probeTex != 0 {
				defer comRelease(probeTex)
				hrDX, _, _ := procMFCreateDXGISurfaceBuffer.Call(
					uintptr(unsafe.Pointer(&iidID3D11Texture2D)),
					probeTex,
					0,
					0,
					uintptr(unsafe.Pointer(&inBuf)),
				)
				if uint32(hrDX) != sOK {
					inBuf = 0
				}
			}
		}
		if inBuf == 0 {
			nvSize := int(w * h * 3 / 2)
			if hrB, _, _ := procMFCreateMemoryBuf.Call(uintptr(nvSize), uintptr(unsafe.Pointer(&inBuf))); uint32(hrB) != sOK || inBuf == 0 {
				return false, 0, 0, false, false
			}
			syscall.SyscallN(comMethod(inBuf, 6), inBuf, uintptr(nvSize))
		}
		defer comRelease(inBuf)
		var inSample uintptr
		if hrS, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&inSample))); uint32(hrS) != sOK || inSample == 0 {
			return false, 0, 0, false, false
		}
		defer comRelease(inSample)
		syscall.SyscallN(comMethod(inSample, 42), inSample, inBuf)
		syscall.SyscallN(comMethod(inSample, 36), inSample, 0)
		syscall.SyscallN(comMethod(inSample, 38), inSample, uintptr(int64(10_000_000)/int64(fps)))

		gotNeed := false
		dl := time.Now().Add(400 * time.Millisecond)
		for time.Now().Before(dl) {
			var ev uintptr
			hrEv, _, _ := syscall.SyscallN(comMethod(eg, 3), eg, mfEventFlagNoWait, uintptr(unsafe.Pointer(&ev)))
			if uint32(hrEv) == mfENoEventsAvailable {
				time.Sleep(1 * time.Millisecond)
				continue
			}
			if uint32(hrEv) != sOK || ev == 0 {
				return false, 0, 0, false, false
			}
			var et uint32
			_, _, _ = syscall.SyscallN(comMethod(ev, 33), ev, uintptr(unsafe.Pointer(&et)))
			comRelease(ev)
			if et == meTransformHaveOutput {
				var odb mftOutputDataBuffer
				var ownedS, ownedB uintptr
				if !provides {
					procMFCreateSample.Call(uintptr(unsafe.Pointer(&ownedS)))
					procMFCreateMemoryBuf.Call(uintptr(bufSize), uintptr(unsafe.Pointer(&ownedB)))
					if ownedS != 0 && ownedB != 0 {
						syscall.SyscallN(comMethod(ownedS, 42), ownedS, ownedB)
						odb.PSample = ownedS
					}
				}
				var st uint32
				hrOut, _, _ := syscall.SyscallN(comMethod(cand, 25), cand, 0, 1, uintptr(unsafe.Pointer(&odb)), uintptr(unsafe.Pointer(&st)))
				if ownedB != 0 {
					comRelease(ownedB)
				}
				if ownedS != 0 && odb.PSample != ownedS {
					comRelease(ownedS)
				}
				if odb.PSample != 0 {
					comRelease(odb.PSample)
				}
				if odb.PEvents != 0 {
					comRelease(odb.PEvents)
				}
				if uint32(hrOut) != sOK {
					log.Printf("[rdpd-mf] probe early haveOutput hr=0x%x (fail fast)", uint32(hrOut))
					return false, 0, 0, false, false
				}
				continue
			}
			if et == meTransformNeedInput {
				gotNeed = true
				break
			}
		}
		if !gotNeed {
			log.Printf("[rdpd-mf] probe timeout waiting for METransformNeedInput")
			return false, 0, 0, false, false
		}
		hrIn, _, _ := syscall.SyscallN(comMethod(cand, 24), cand, 0, inSample, 0)
		if uint32(hrIn) != sOK {
			log.Printf("[rdpd-mf] probe ProcessInput hr=0x%x", uint32(hrIn))
			return false, 0, 0, false, false
		}
		// Wait briefly for first output or next need-input.
		dl2 := time.Now().Add(400 * time.Millisecond)
		for time.Now().Before(dl2) {
			var ev uintptr
			hrEv, _, _ := syscall.SyscallN(comMethod(eg, 3), eg, mfEventFlagNoWait, uintptr(unsafe.Pointer(&ev)))
			if uint32(hrEv) == mfENoEventsAvailable {
				time.Sleep(1 * time.Millisecond)
				continue
			}
			if uint32(hrEv) != sOK || ev == 0 {
				return false, 0, 0, false, false
			}
			var et uint32
			_, _, _ = syscall.SyscallN(comMethod(ev, 33), ev, uintptr(unsafe.Pointer(&et)))
			comRelease(ev)
			if et == meTransformHaveOutput {
				var odb mftOutputDataBuffer
				var ownedS, ownedB uintptr
				if !provides {
					procMFCreateSample.Call(uintptr(unsafe.Pointer(&ownedS)))
					procMFCreateMemoryBuf.Call(uintptr(bufSize), uintptr(unsafe.Pointer(&ownedB)))
					if ownedS != 0 && ownedB != 0 {
						syscall.SyscallN(comMethod(ownedS, 42), ownedS, ownedB)
						odb.PSample = ownedS
					}
				}
				var st uint32
				hrOut, _, _ := syscall.SyscallN(comMethod(cand, 25), cand, 0, 1, uintptr(unsafe.Pointer(&odb)), uintptr(unsafe.Pointer(&st)))
				if ownedB != 0 {
					comRelease(ownedB)
				}
				if ownedS != 0 && odb.PSample != ownedS {
					comRelease(ownedS)
				}
				if odb.PSample != 0 {
					comRelease(odb.PSample)
				}
				if odb.PEvents != 0 {
					comRelease(odb.PEvents)
				}
				if uint32(hrOut) != sOK {
					log.Printf("[rdpd-mf] probe ProcessOutput hr=0x%x", uint32(hrOut))
				}
				return provides, bufSize, 0, true, uint32(hrOut) == sOK
			}
			if et == meTransformNeedInput {
				return provides, bufSize, 1, true, true
			}
		}
		log.Printf("[rdpd-mf] probe timeout waiting for METransformHaveOutput/NeedInput")
		return false, 0, 0, false, false
	}

	var outType, inType uintptr
	var providesSamples bool
	var outBufSize uint32
	var initialNeedInput int
	var consumedProbeFrame bool
	// Try every genuine GPU hardware MFT (Intel QuickSync / NVIDIA NVENC / AMD AMF)
	// for the requested codec (H.264, HEVC, or AV1) with a D3D11 DXGI Device Manager
	// attached and 1-frame runtime verification before falling back to software H.264.
	cands := enumHardwareVideoMFTs(targetSubtype, "Hardware "+codecLabel+" MFT")
	hasUntestedHW := false
	for _, c := range cands {
		if _, failed := mfFailedHWMFTs.Load(c.name); !failed {
			hasUntestedHW = true
			break
		}
	}
	if hasUntestedHW {
		d3dDev, d3dCtx, dxgiDevMgr, _ = createMFDXGIDeviceManager()
	}
	for i, c := range cands {
		if mft == 0 && c.activate != 0 {
			if _, failed := mfFailedHWMFTs.Load(c.name); failed {
				comRelease(c.activate)
				continue
			}
			var cand uintptr
			hrAct, _, _ := syscall.SyscallN(comMethod(c.activate, 33), c.activate, uintptr(unsafe.Pointer(&iidIMFTransform)), uintptr(unsafe.Pointer(&cand)))
			if uint32(hrAct) == sOK && cand != 0 {
				ot, it, eg, async, err := configure(cand, dxgiDevMgr)
				if err == nil {
					if prov, bsz, initNeed, probed, ok := probeReadyMFT(cand, eg, async); ok {
						mft, outType, inType, eventGen, isHW, isAsync, encName = cand, ot, it, eg, true, async, c.name
						providesSamples, outBufSize, initialNeedInput, consumedProbeFrame = prov, bsz, initNeed, probed
						log.Printf("[rdpd-mf] activated hardware H.264 MFT #%d name=%q async=%v d3d=%v", i, c.name, async, dxgiDevMgr != 0)
					} else {
						mfFailedHWMFTs.Store(c.name, true)
						log.Printf("[rdpd-mf] hardware MFT #%d name=%q failed runtime probe (cached fallback)", i, c.name)
						if eg != 0 {
							comRelease(eg)
						}
						comRelease(it)
						comRelease(ot)
						comRelease(cand)
					}
				} else {
					log.Printf("[rdpd-mf] hardware MFT #%d name=%q rejected (%v)", i, c.name, err)
					comRelease(cand)
				}
			}
		}
		if c.activate != 0 {
			comRelease(c.activate)
		}
	}
	if mft == 0 {
		if targetSubtype != mfVideoFmtH264 {
			initErr <- fmt.Errorf("no working hardware %s MFT available", codecLabel)
			return
		}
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
		var cfgErr error
		mft = swMFT
		isHW = false
		encName = "CMSH264EncoderMFT (software)"
		outType, inType, eventGen, isAsync, cfgErr = configure(mft, 0)
		if cfgErr != nil {
			initErr <- cfgErr
			return
		}
		var ok bool
		providesSamples, outBufSize, initialNeedInput, consumedProbeFrame, ok = probeReadyMFT(mft, eventGen, isAsync)
		if !ok {
			initErr <- errors.New("CMSH264EncoderMFT: GetOutputStreamInfo failed")
			return
		}
	}
	defer comRelease(outType)
	defer comRelease(inType)
	b.hwActive.Store(isHW)
	b.encoderName.Store(encName)

	log.Printf("[rdpd-mf] started %s MFT %dx%d @%dfps bitrate=%d hw=%v async=%v name=%q provides_samples=%v out_buf=%d",
		codecLabel, w, h, fps, bps, isHW, isAsync, encName, providesSamples, outBufSize)
	initErr <- nil

	var forceKeyAPI uintptr
	hrFK, _, _ := syscall.SyscallN(comMethod(mft, 0), mft, uintptr(unsafe.Pointer(&iidICodecAPI)), uintptr(unsafe.Pointer(&forceKeyAPI)))
	if uint32(hrFK) == sOK && forceKeyAPI != 0 {
		defer comRelease(forceKeyAPI)
	} else {
		forceKeyAPI = 0
	}

	nv12Size := int(w * h * 3 / 2)
	frameDur := int64(10_000_000) / int64(fps) // 100ns units
	var frameIdx int64
	if consumedProbeFrame {
		frameIdx = 1
		// Probe frame consumed the initial IDR; force the first real desktop frame to be IDR.
		b.forceKey.Store(true)
	}

	drainOutputOnce := func() (gotMore bool) {
		var odb mftOutputDataBuffer
		var ownedSample uintptr
		var ownedBuf uintptr
		if !providesSamples {
			hrS, _, _ := procMFCreateSample.Call(uintptr(unsafe.Pointer(&ownedSample)))
			if uint32(hrS) != sOK || ownedSample == 0 {
				return false
			}
			hrB, _, _ := procMFCreateMemoryBuf.Call(uintptr(outBufSize), uintptr(unsafe.Pointer(&ownedBuf)))
			if uint32(hrB) != sOK || ownedBuf == 0 {
				comRelease(ownedSample)
				return false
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
			return false
		}
		if uint32(hrOut) == mfETransformStreamChange {
			if ownedBuf != 0 {
				comRelease(ownedBuf)
			}
			if ownedSample != 0 {
				comRelease(ownedSample)
			}
			return true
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
			return false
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
		return true
	}

	drainOutput := func() {
		for drainOutputOnce() {
		}
	}

	needInputCount := initialNeedInput
	pollAsyncEvents := func(waitForNeedInput bool) {
		if !isAsync || eventGen == 0 {
			return
		}
		deadline := time.Now().Add(500 * time.Millisecond)
		for {
			var ev uintptr
			// IMFMediaEventGenerator::GetEvent is vtable slot 3 (always non-blocking
			// with short sleep when waiting for METransformNeedInput so a stalled
			// driver can never deadlock the encoder thread).
			hrEv, _, _ := syscall.SyscallN(comMethod(eventGen, 3), eventGen, mfEventFlagNoWait, uintptr(unsafe.Pointer(&ev)))
			if uint32(hrEv) == mfENoEventsAvailable {
				if waitForNeedInput && needInputCount == 0 && time.Now().Before(deadline) {
					time.Sleep(1 * time.Millisecond)
					continue
				}
				return
			}
			if uint32(hrEv) != sOK || ev == 0 {
				return
			}
			var evType uint32
			var evStatus uint32
			// IMFMediaEvent::GetType (slot 33), GetStatus (slot 35).
			_, _, _ = syscall.SyscallN(comMethod(ev, 33), ev, uintptr(unsafe.Pointer(&evType)))
			_, _, _ = syscall.SyscallN(comMethod(ev, 35), ev, uintptr(unsafe.Pointer(&evStatus)))
			comRelease(ev)
			switch evType {
			case meTransformNeedInput:
				needInputCount++
				if waitForNeedInput {
					return
				}
			case meTransformHaveOutput:
				if !drainOutputOnce() {
					log.Printf("[rdpd-mf] async haveOutput evStatus=0x%x provides=%v", evStatus, providesSamples)
				}
			case meTransformDrainComplete:
				return
			}
		}
	}

	for req := range b.reqCh {
		if isAsync {
			pollAsyncEvents(true)
			if needInputCount > 0 {
				needInputCount--
			}
		}
		if b.forceKey.Swap(false) && forceKeyAPI != 0 {
			var va [24]byte
			*(*uint16)(unsafe.Pointer(&va[0])) = 19 // VT_UI4
			*(*uint32)(unsafe.Pointer(&va[8])) = 1
			_, _, _ = syscall.SyscallN(comMethod(forceKeyAPI, 9), forceKeyAPI, uintptr(unsafe.Pointer(&codecAPIForceKeyFrame)), uintptr(unsafe.Pointer(&va[0])))
		}
		if newBPS := b.targetBitrate.Swap(0); newBPS > 0 && forceKeyAPI != 0 {
			var va [24]byte
			*(*uint16)(unsafe.Pointer(&va[0])) = 19 // VT_UI4
			*(*uint32)(unsafe.Pointer(&va[8])) = newBPS
			_, _, _ = syscall.SyscallN(comMethod(forceKeyAPI, 9), forceKeyAPI, uintptr(unsafe.Pointer(&codecAPIMeanBitRate)), uintptr(unsafe.Pointer(&va[0])))
		}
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
		// Convert RGBA directly into the locked MF buffer (zero intermediate 3MB copy).
		rgbaToNV12(req.pix, unsafe.Slice((*byte)(unsafe.Pointer(pDst)), nv12Size), int(w), int(h))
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
			if isAsync {
				pollAsyncEvents(false)
			} else {
				drainOutput()
			}
			req.err <- fmt.Errorf("IMFTransform.ProcessInput: 0x%x", uint32(hrIn))
			continue
		}
		if isAsync {
			pollAsyncEvents(false)
		} else {
			drainOutput()
		}
		req.err <- nil
	}

	// Flush remaining frames on close.
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgNotifyEndOfStream, 0)
	_, _, _ = syscall.SyscallN(comMethod(mft, 23), mft, mftMsgCommandDrain, 0)
	if isAsync {
		pollAsyncEvents(false)
	} else {
		drainOutput()
	}
}

func (b *mfH264Backend) emitAnnexB(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	codecLower := strings.ToLower(strings.TrimSpace(b.cfg.Codec))
	if codecLower == "hevc_mf" {
		b.emitHEVCAnnexB(chunk)
		return
	}
	if codecLower == "av1_mf" {
		b.emitAV1OBU(chunk)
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

func (b *mfH264Backend) emitHEVCAnnexB(chunk []byte) {
	nals := SplitAnnexBNALs(chunk)
	if len(nals) == 0 {
		return
	}
	isKey := false
	hasSlice := false
	hasVPS, hasSPS, hasPPS := false, false, false
	for _, n := range nals {
		scLen := 3
		if len(n.Data) > 3 && n.Data[2] == 0 && n.Data[3] == 1 {
			scLen = 4
		}
		if len(n.Data) <= scLen {
			continue
		}
		hevcType := (n.Data[scLen] >> 1) & 0x3F
		switch {
		case hevcType == 32: // VPS
			hasVPS = true
			b.hevcVPS = append([]byte(nil), n.Data...)
		case hevcType == 33: // SPS
			hasSPS = true
			b.hevcSPS = append([]byte(nil), n.Data...)
		case hevcType == 34: // PPS
			hasPPS = true
			b.hevcPPS = append([]byte(nil), n.Data...)
		case hevcType >= 16 && hevcType <= 21: // BLA / IDR / CRA IRAP keyframe
			isKey = true
			hasSlice = true
		case hevcType <= 9: // Trail / TSA / STSA / RADL / RASL slice
			hasSlice = true
		}
	}
	if !hasSlice {
		return
	}
	payload := chunk
	if isKey && (!hasVPS || !hasSPS || !hasPPS) && len(b.hevcVPS) > 0 && len(b.hevcSPS) > 0 && len(b.hevcPPS) > 0 {
		payload = make([]byte, 0, len(b.hevcVPS)+len(b.hevcSPS)+len(b.hevcPPS)+len(chunk))
		payload = append(payload, b.hevcVPS...)
		payload = append(payload, b.hevcSPS...)
		payload = append(payload, b.hevcPPS...)
		payload = append(payload, chunk...)
	}
	b.pushAccessUnit(H264AccessUnit{Key: isKey, Codec: "hvc1.1.6.L120.90", Data: payload})
}

// isAV1KeyframeOBU walks top-level AV1 OBU headers (spec §5.3.1) without
// scanning compressed entropy payload bytes, returning true iff an
// OBU_SEQUENCE_HEADER (type 1) is present at the start of the access unit.
func isAV1KeyframeOBU(chunk []byte) bool {
	off := 0
	for obu := 0; obu < 8 && off < len(chunk); obu++ {
		h := chunk[off]
		if (h & 0x80) != 0 {
			return false // forbidden bit must be 0
		}
		obuType := (h >> 3) & 0x0F
		if obuType == 1 { // OBU_SEQUENCE_HEADER
			return true
		}
		hasExt := (h & 0x04) != 0
		hasSize := (h & 0x02) != 0
		off++
		if hasExt {
			off++
		}
		if !hasSize {
			return false // cannot advance without obu_size field
		}
		// Decode unsigned LEB128 obu_size (up to 8 bytes).
		var size uint64
		var shift uint
		valid := false
		for i := 0; i < 8 && off < len(chunk); i++ {
			b := chunk[off]
			off++
			size |= uint64(b&0x7F) << shift
			if (b & 0x80) == 0 {
				valid = true
				break
			}
			shift += 7
		}
		if !valid || size > uint64(len(chunk)-off) {
			return false
		}
		off += int(size)
	}
	return false
}

func (b *mfH264Backend) emitAV1OBU(chunk []byte) {
	isKey := isAV1KeyframeOBU(chunk)
	cp := make([]byte, len(chunk))
	copy(cp, chunk)
	b.pushAccessUnit(H264AccessUnit{Key: isKey, Codec: "av01.0.08M.08", Data: cp})
}

func (b *mfH264Backend) pushAccessUnit(u H264AccessUnit) {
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
	timer := time.NewTimer(2 * time.Second)
	select {
	case err := <-req.err:
		timer.Stop()
		return err
	case <-timer.C:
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
// in parallel across horizontal even-row strips using integer BT.601 coefficients.
func rgbaToNV12(rgba, nv12 []byte, width, height int) {
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers <= 1 || height < 64 {
		rgbaToNV12Range(rgba, nv12, width, height, 0, height)
		return
	}
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		y0 := (i * height / workers) &^ 1
		y1 := ((i + 1) * height / workers) &^ 1
		if i == workers-1 {
			y1 = height
		}
		go func(startY, endY int) {
			defer wg.Done()
			rgbaToNV12Range(rgba, nv12, width, height, startY, endY)
		}(y0, y1)
	}
	wg.Wait()
}

func rgbaToNV12Range(rgba, nv12 []byte, width, height, y0, y1 int) {
	if width <= 0 || height <= 0 || y0 >= y1 {
		return
	}
	yPlane := nv12[:width*height]
	uvPlane := nv12[width*height:]
	rowBytes := width * 4
	evenWidth := width >= 2 && (width&1) == 0
	// Process even+odd row pairs together so every RGBA row is read from RAM
	// exactly once (halving memory bandwidth at 4K/2K) while computing both
	// luma rows and the 2x2 ClearType box-filtered chroma row in one pass.
	for y := y0; y < y1; y += 2 {
		sRow0 := rgba[y*rowBytes : y*rowBytes+rowBytes]
		yRow0 := yPlane[y*width : y*width+width]
		uvRow := uvPlane[(y>>1)*width : (y>>1)*width+width]
		hasNext := y+1 < height && y+1 < y1
		if evenWidth && hasNext {
			sRow1 := rgba[(y+1)*rowBytes : (y+1)*rowBytes+rowBytes]
			yRow1 := yPlane[(y+1)*width : (y+1)*width+width]
			// BCE hints eliminate ~24 slice bounds checks per 2x2 block (~50M/frame at 4K).
			_ = sRow0[rowBytes-1]
			_ = sRow1[rowBytes-1]
			_ = yRow0[width-1]
			_ = yRow1[width-1]
			_ = uvRow[width-1]
			for x, p := 0, 0; x < width; x, p = x+2, p+8 {
				r0, g0, b0 := int(sRow0[p]), int(sRow0[p+1]), int(sRow0[p+2])
				r1, g1, b1 := int(sRow0[p+4]), int(sRow0[p+5]), int(sRow0[p+6])
				r2, g2, b2 := int(sRow1[p]), int(sRow1[p+1]), int(sRow1[p+2])
				r3, g3, b3 := int(sRow1[p+4]), int(sRow1[p+5]), int(sRow1[p+6])
				yRow0[x] = byte(((66*r0 + 129*g0 + 25*b0 + 128) >> 8) + 16)
				yRow0[x+1] = byte(((66*r1 + 129*g1 + 25*b1 + 128) >> 8) + 16)
				yRow1[x] = byte(((66*r2 + 129*g2 + 25*b2 + 128) >> 8) + 16)
				yRow1[x+1] = byte(((66*r3 + 129*g3 + 25*b3 + 128) >> 8) + 16)
				// 2x2 box-filter chroma averages opposite Windows ClearType subpixel
				// fringes (R/B) into neutral gray, eliminating rainbow text halos.
				rA := (r0 + r1 + r2 + r3 + 2) >> 2
				gA := (g0 + g1 + g2 + g3 + 2) >> 2
				bA := (b0 + b1 + b2 + b3 + 2) >> 2
				uvRow[x] = byte(((-38*rA - 74*gA + 112*bA + 128) >> 8) + 128)
				uvRow[x+1] = byte(((112*rA - 94*gA - 18*bA + 128) >> 8) + 128)
			}
			continue
		}
		sRow1 := sRow0
		var yRow1 []byte
		if hasNext {
			sRow1 = rgba[(y+1)*rowBytes : (y+1)*rowBytes+rowBytes]
			yRow1 = yPlane[(y+1)*width : (y+1)*width+width]
		}
		for x := 0; x < width; x += 2 {
			p0 := x * 4
			p1 := p0 + 4
			if p1+2 >= rowBytes {
				p1 = p0
			}
			r0, g0, b0 := int(sRow0[p0]), int(sRow0[p0+1]), int(sRow0[p0+2])
			r1, g1, b1 := int(sRow0[p1]), int(sRow0[p1+1]), int(sRow0[p1+2])
			r2, g2, b2 := int(sRow1[p0]), int(sRow1[p0+1]), int(sRow1[p0+2])
			r3, g3, b3 := int(sRow1[p1]), int(sRow1[p1+1]), int(sRow1[p1+2])
			yRow0[x] = byte(((66*r0 + 129*g0 + 25*b0 + 128) >> 8) + 16)
			if x+1 < width {
				yRow0[x+1] = byte(((66*r1 + 129*g1 + 25*b1 + 128) >> 8) + 16)
			}
			if hasNext {
				yRow1[x] = byte(((66*r2 + 129*g2 + 25*b2 + 128) >> 8) + 16)
				if x+1 < width {
					yRow1[x+1] = byte(((66*r3 + 129*g3 + 25*b3 + 128) >> 8) + 16)
				}
			}
			rA := (r0 + r1 + r2 + r3 + 2) >> 2
			gA := (g0 + g1 + g2 + g3 + 2) >> 2
			bA := (b0 + b1 + b2 + b3 + 2) >> 2
			uvRow[x] = byte(((-38*rA - 74*gA + 112*bA + 128) >> 8) + 128)
			if x+1 < width {
				uvRow[x+1] = byte(((112*rA - 94*gA - 18*bA + 128) >> 8) + 128)
			}
		}
	}
}
