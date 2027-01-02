//go:build windows

package rdpd

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

// Pure-Go D3D11 VideoProcessor zero-copy pipeline (0 CGO):
//   DXGI ID3D11Texture2D (BGRA) -> ID3D11VideoContext::VideoProcessorBlt
//     -> 6-slot NV12 ID3D11Texture2D VRAM pool -> MFCreateDXGISurfaceBuffer
//       -> Hardware H.264/HEVC/AV1 MFT (zero CPU pixel readback).

var procMFCreateDXGISurfaceBuffer = modMFPlat.NewProc("MFCreateDXGISurfaceBuffer")

const (
	d3d11BindRenderTarget = 0x20
	d3d11BindVideoEncoder = 0x400
	dxgiFormatNV12        = 103
	nv12PoolSlots         = 6
)

var (
	iidID3D11VideoDevice  = winGUID{0x10EC4D5B, 0x975A, 0x4689, [8]byte{0xB9, 0xE4, 0xD0, 0xAA, 0xC3, 0x0F, 0xE3, 0x33}}
	iidID3D11VideoContext = winGUID{0x61F21C45, 0x3C0E, 0x4A74, [8]byte{0x9C, 0xEA, 0x67, 0x10, 0x0D, 0x9A, 0xD5, 0xE4}}
)

type d3d11Rational struct {
	Numerator   uint32
	Denominator uint32
}

type d3d11VideoProcessorContentDesc struct {
	InputFrameFormat uint32
	InputFrameRate   d3d11Rational
	InputWidth       uint32
	InputHeight      uint32
	OutputFrameRate  d3d11Rational
	OutputWidth      uint32
	OutputHeight     uint32
	Usage            uint32
}

type d3d11VPIVDesc struct {
	FourCC        uint32
	ViewDimension uint32 // 1 = D3D11_VPIV_DIMENSION_TEXTURE2D
	MipSlice      uint32
	ArraySlice    uint32
}

type d3d11VPOVDesc struct {
	ViewDimension  uint32 // 1 = D3D11_VPOV_DIMENSION_TEXTURE2D
	MipSlice       uint32
	FirstArraySlot uint32
	ArraySize      uint32
}

type d3d11VPStream struct {
	Enable                int32
	OutputIndex           uint32
	InputFrameOrField     uint32
	PastFrames            uint32
	FutureFrames          uint32
	PpPastSurfaces        uintptr
	PInputSurface         uintptr
	PpFutureSurfaces      uintptr
	PpPastSurfacesRight   uintptr
	PInputSurfaceRight    uintptr
	PpFutureSurfacesRight uintptr
}

// D3D11ZeroCopyVP converts/scales GPU BGRA textures into a 6-slot NV12 VRAM
// ring buffer so async hardware encoders never race on an in-flight surface.
type D3D11ZeroCopyVP struct {
	mu      sync.Mutex
	dev     uintptr
	ctx     uintptr
	vidDev  uintptr
	vidCtx  uintptr
	vpEnum  uintptr
	vp      uintptr
	nv12Tex [nv12PoolSlots]uintptr
	outView [nv12PoolSlots]uintptr
	slot    int
	inW     int
	inH     int
	outW    int
	outH    int
}

// NewD3D11ZeroCopyVP initializes a D3D11 VideoProcessor on the shared D3D11 device.
func NewD3D11ZeroCopyVP(d3dDev, d3dCtx uintptr, inW, inH, outW, outH int, fps uint32) (*D3D11ZeroCopyVP, error) {
	if d3dDev == 0 || d3dCtx == 0 {
		return nil, errors.New("rdpd-vp: nil d3d11 device/context")
	}
	if inW <= 0 || inH <= 0 || outW <= 0 || outH <= 0 {
		return nil, errors.New("rdpd-vp: invalid dimensions")
	}
	if outW%2 != 0 || outH%2 != 0 {
		return nil, errors.New("rdpd-vp: NV12 output dimensions must be even")
	}
	if fps == 0 {
		fps = 30
	}
	p := &D3D11ZeroCopyVP{
		dev:  d3dDev,
		ctx:  d3dCtx,
		inW:  inW,
		inH:  inH,
		outW: outW,
		outH: outH,
	}

	hr, _, _ := syscall.SyscallN(comMethod(d3dDev, 0), d3dDev, uintptr(unsafe.Pointer(&iidID3D11VideoDevice)), uintptr(unsafe.Pointer(&p.vidDev)))
	if uint32(hr) != 0 || p.vidDev == 0 {
		return nil, fmt.Errorf("rdpd-vp: QueryInterface(ID3D11VideoDevice): 0x%x", uint32(hr))
	}
	hr, _, _ = syscall.SyscallN(comMethod(d3dCtx, 0), d3dCtx, uintptr(unsafe.Pointer(&iidID3D11VideoContext)), uintptr(unsafe.Pointer(&p.vidCtx)))
	if uint32(hr) != 0 || p.vidCtx == 0 {
		p.Close()
		return nil, fmt.Errorf("rdpd-vp: QueryInterface(ID3D11VideoContext): 0x%x", uint32(hr))
	}

	cd := d3d11VideoProcessorContentDesc{
		InputFrameFormat: 0, // D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE
		InputFrameRate:   d3d11Rational{Numerator: fps, Denominator: 1},
		InputWidth:       uint32(inW),
		InputHeight:      uint32(inH),
		OutputFrameRate:  d3d11Rational{Numerator: fps, Denominator: 1},
		OutputWidth:      uint32(outW),
		OutputHeight:     uint32(outH),
		Usage:            0, // D3D11_VIDEO_USAGE_PLAYBACK_NORMAL
	}
	// ID3D11VideoDevice::CreateVideoProcessorEnumerator is vtable slot 10.
	hr, _, _ = syscall.SyscallN(comMethod(p.vidDev, 10), p.vidDev, uintptr(unsafe.Pointer(&cd)), uintptr(unsafe.Pointer(&p.vpEnum)))
	if uint32(hr) != 0 || p.vpEnum == 0 {
		p.Close()
		return nil, fmt.Errorf("rdpd-vp: CreateVideoProcessorEnumerator: 0x%x", uint32(hr))
	}
	// ID3D11VideoDevice::CreateVideoProcessor is vtable slot 4.
	hr, _, _ = syscall.SyscallN(comMethod(p.vidDev, 4), p.vidDev, p.vpEnum, 0, uintptr(unsafe.Pointer(&p.vp)))
	if uint32(hr) != 0 || p.vp == 0 {
		p.Close()
		return nil, fmt.Errorf("rdpd-vp: CreateVideoProcessor: 0x%x", uint32(hr))
	}

	// Allocate 6-slot NV12 texture pool in VRAM for race-free async encoding.
	for i := 0; i < nv12PoolSlots; i++ {
		desc := dxgiTexture2DDesc{
			Width:         uint32(outW),
			Height:        uint32(outH),
			MipLevels:     1,
			ArraySize:     1,
			Format:        dxgiFormatNV12,
			SampleCount:   1,
			Usage:         0, // D3D11_USAGE_DEFAULT (VRAM)
			BindFlags:     d3d11BindRenderTarget | d3d11BindVideoEncoder,
			CPUAccessFlags: 0,
		}
		var tex uintptr
		// ID3D11Device::CreateTexture2D is vtable slot 5.
		hr, _, _ = syscall.SyscallN(comMethod(d3dDev, 5), d3dDev, uintptr(unsafe.Pointer(&desc)), 0, uintptr(unsafe.Pointer(&tex)))
		if uint32(hr) != 0 || tex == 0 {
			p.Close()
			return nil, fmt.Errorf("rdpd-vp: CreateTexture2D(NV12 slot %d): 0x%x", i, uint32(hr))
		}
		p.nv12Tex[i] = tex

		ovDesc := d3d11VPOVDesc{ViewDimension: 1}
		var ov uintptr
		// ID3D11VideoDevice::CreateVideoProcessorOutputView is vtable slot 9.
		hr, _, _ = syscall.SyscallN(comMethod(p.vidDev, 9), p.vidDev, tex, p.vpEnum, uintptr(unsafe.Pointer(&ovDesc)), uintptr(unsafe.Pointer(&ov)))
		if uint32(hr) != 0 || ov == 0 {
			p.Close()
			return nil, fmt.Errorf("rdpd-vp: CreateVideoProcessorOutputView(slot %d): 0x%x", i, uint32(hr))
		}
		p.outView[i] = ov
	}
	return p, nil
}

// ConvertToNV12Sample converts and scales a GPU BGRA texture into the next
// pooled NV12 VRAM texture, flushes the GPU context, and wraps the texture
// directly into a zero-copy IMFMediaBuffer via MFCreateDXGISurfaceBuffer.
func (p *D3D11ZeroCopyVP) ConvertToNV12Sample(bgraTex uintptr) (mediaBuf uintptr, outTex uintptr, err error) {
	if p == nil || bgraTex == 0 {
		return 0, 0, errors.New("rdpd-vp: not initialized")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.vp == 0 {
		return 0, 0, errors.New("rdpd-vp: not initialized")
	}
	if procMFCreateDXGISurfaceBuffer.Find() != nil {
		return 0, 0, errors.New("rdpd-vp: MFCreateDXGISurfaceBuffer unavailable")
	}
	ivDesc := d3d11VPIVDesc{ViewDimension: 1}
	var inView uintptr
	// ID3D11VideoDevice::CreateVideoProcessorInputView is vtable slot 8.
	hr, _, _ := syscall.SyscallN(comMethod(p.vidDev, 8), p.vidDev, bgraTex, p.vpEnum, uintptr(unsafe.Pointer(&ivDesc)), uintptr(unsafe.Pointer(&inView)))
	if uint32(hr) != 0 || inView == 0 {
		return 0, 0, fmt.Errorf("rdpd-vp: CreateVideoProcessorInputView: 0x%x", uint32(hr))
	}
	defer comRelease(inView)

	idx := p.slot
	p.slot = (p.slot + 1) % nv12PoolSlots
	stream := d3d11VPStream{Enable: 1, PInputSurface: inView}

	// ID3D11VideoContext::VideoProcessorBlt is vtable slot 49.
	hr, _, _ = syscall.SyscallN(comMethod(p.vidCtx, 49), p.vidCtx, p.vp, p.outView[idx], 0, 1, uintptr(unsafe.Pointer(&stream)))
	if uint32(hr) != 0 {
		return 0, 0, fmt.Errorf("rdpd-vp: VideoProcessorBlt: 0x%x", uint32(hr))
	}
	// ID3D11DeviceContext::Flush is vtable slot 111.
	_, _, _ = syscall.SyscallN(comMethod(p.ctx, 111), p.ctx)

	var buf uintptr
	hr, _, _ = procMFCreateDXGISurfaceBuffer.Call(
		uintptr(unsafe.Pointer(&iidID3D11Texture2D)),
		p.nv12Tex[idx],
		0,
		0, // fBottomUp = FALSE
		uintptr(unsafe.Pointer(&buf)),
	)
	if uint32(hr) != 0 || buf == 0 {
		return 0, 0, fmt.Errorf("rdpd-vp: MFCreateDXGISurfaceBuffer: 0x%x", uint32(hr))
	}
	return buf, p.nv12Tex[idx], nil
}

// Close releases all VideoProcessor views, pooled NV12 textures, and COM refs.
func (p *D3D11ZeroCopyVP) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.outView {
		if p.outView[i] != 0 {
			comRelease(p.outView[i])
			p.outView[i] = 0
		}
		if p.nv12Tex[i] != 0 {
			comRelease(p.nv12Tex[i])
			p.nv12Tex[i] = 0
		}
	}
	if p.vp != 0 {
		comRelease(p.vp)
		p.vp = 0
	}
	if p.vpEnum != 0 {
		comRelease(p.vpEnum)
		p.vpEnum = 0
	}
	if p.vidCtx != 0 {
		comRelease(p.vidCtx)
		p.vidCtx = 0
	}
	if p.vidDev != 0 {
		comRelease(p.vidDev)
		p.vidDev = 0
	}
}
