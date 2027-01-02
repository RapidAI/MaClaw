//go:build windows

package rdpd

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var (
	winOle32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx      = winOle32.NewProc("CoInitializeEx")
	procCoUninitialize      = winOle32.NewProc("CoUninitialize")
	procCoCreateInstance    = winOle32.NewProc("CoCreateInstance")
	procCoTaskMemFree       = winOle32.NewProc("CoTaskMemFree")
)

const (
	coInitMultiThreaded       = 0x0
	clsCtxAll                 = 0x17
	eRender                   = 0
	eConsole                  = 0
	audClntShareModeShared    = 0
	audClntStreamFlagLoopback = 0x00020000
	audClntBufferFlagSilent   = 0x2
	waveFormatPCM             = 1
	waveFormatIEEEFloat       = 3
	waveFormatExtensible      = 0xFFFE
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidMMDeviceEnumerator = winGUID{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = winGUID{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioClient         = winGUID{0x1CB9AD4C, 0xDBFA, 0x4C32, [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidIAudioCaptureClient  = winGUID{0xC8ADBD64, 0xE71E, 0x48A0, [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
	ksSubtypeIEEEFloat      = winGUID{0x00000003, 0x0000, 0x0010, [8]byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}}
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}

type waveFormatExtensibleHeader struct {
	Format        waveFormatEx
	Samples       uint16
	ChannelMask   uint32
	SubFormat     winGUID
}

func comMethod(obj uintptr, idx uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	return *(*uintptr)(unsafe.Pointer(vtbl + idx*unsafe.Sizeof(uintptr(0))))
}

func comRelease(obj uintptr) {
	if obj == 0 {
		return
	}
	_, _, _ = syscall.SyscallN(comMethod(obj, 2), obj)
}

// WindowsAudioBackend captures system speaker output via pure-Go WASAPI loopback.
// If no audio endpoint exists or COM initialization fails, it stays silent and
// returns nil from LatestAudio without crashing the daemon.
type WindowsAudioBackend struct {
	latest atomic.Pointer[AudioChunk]
	seq    atomic.Uint64

	opusMu   sync.Mutex
	opusSubs map[chan []byte]struct{}
	opusSeq  atomic.Uint32

	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// SubscribeOpus implements OpusSubscriber for real-time 20ms MRDP/3 AudioOpus
// streaming. Encoding only runs while at least one subscriber is active.
func (b *WindowsAudioBackend) SubscribeOpus() (<-chan []byte, func()) {
	ch := make(chan []byte, 16)
	b.opusMu.Lock()
	if b.opusSubs == nil {
		b.opusSubs = map[chan []byte]struct{}{}
	}
	b.opusSubs[ch] = struct{}{}
	b.opusMu.Unlock()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.opusMu.Lock()
			if _, ok := b.opusSubs[ch]; ok {
				delete(b.opusSubs, ch)
				close(ch)
			}
			b.opusMu.Unlock()
		})
	}
	return ch, unsub
}

func (b *WindowsAudioBackend) hasOpusSubscribers() bool {
	b.opusMu.Lock()
	n := len(b.opusSubs)
	b.opusMu.Unlock()
	return n > 0
}

func (b *WindowsAudioBackend) publishOpus(pkt []byte) {
	b.opusMu.Lock()
	for ch := range b.opusSubs {
		select {
		case ch <- pkt:
		default:
			// Drop when subscriber lags to bound latency and never block WASAPI.
		}
	}
	b.opusMu.Unlock()
}

// NewWindowsAudioBackend starts a background WASAPI loopback capture loop.
func NewWindowsAudioBackend() *WindowsAudioBackend {
	ctx, cancel := context.WithCancel(context.Background())
	b := &WindowsAudioBackend{cancel: cancel}
	b.wg.Add(1)
	go b.loop(ctx)
	return b
}

func (b *WindowsAudioBackend) LatestAudio() *AudioChunk {
	return b.latest.Load()
}

func (b *WindowsAudioBackend) Close() error {
	if b.cancel != nil {
		b.cancel()
	}
	b.wg.Wait()
	b.opusMu.Lock()
	for ch := range b.opusSubs {
		delete(b.opusSubs, ch)
		close(ch)
	}
	b.opusMu.Unlock()
	return nil
}

func (b *WindowsAudioBackend) loop(ctx context.Context) {
	defer b.wg.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hr, _, _ := procCoInitializeEx.Call(0, coInitMultiThreaded)
	// S_OK (0) or S_FALSE (1) require CoUninitialize.
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	for {
		if ctx.Err() != nil {
			return
		}
		if err := b.runWASAPISession(ctx); err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func (b *WindowsAudioBackend) runWASAPISession(ctx context.Context) error {
	var enumerator uintptr
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsCtxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if hr != 0 || enumerator == 0 {
		return fmt.Errorf("CoCreateInstance(MMDeviceEnumerator): 0x%x", hr)
	}
	defer comRelease(enumerator)

	var device uintptr
	hr, _, _ = syscall.SyscallN(comMethod(enumerator, 4), enumerator, eRender, eConsole, uintptr(unsafe.Pointer(&device)))
	if hr != 0 || device == 0 {
		return fmt.Errorf("GetDefaultAudioEndpoint: 0x%x", hr)
	}
	defer comRelease(device)

	var client uintptr
	hr, _, _ = syscall.SyscallN(comMethod(device, 3), device, uintptr(unsafe.Pointer(&iidIAudioClient)), clsCtxAll, 0, uintptr(unsafe.Pointer(&client)))
	if hr != 0 || client == 0 {
		return fmt.Errorf("IMMDevice.Activate(IAudioClient): 0x%x", hr)
	}
	defer comRelease(client)

	var fmtPtr uintptr
	hr, _, _ = syscall.SyscallN(comMethod(client, 8), client, uintptr(unsafe.Pointer(&fmtPtr)))
	if hr != 0 || fmtPtr == 0 {
		return fmt.Errorf("IAudioClient.GetMixFormat: 0x%x", hr)
	}
	defer procCoTaskMemFree.Call(fmtPtr)

	wf := (*waveFormatEx)(unsafe.Pointer(fmtPtr))
	sampleRate := int(wf.SamplesPerSec)
	channels := int(wf.Channels)
	bits := int(wf.BitsPerSample)
	blockAlign := int(wf.BlockAlign)
	isFloat := wf.FormatTag == waveFormatIEEEFloat
	if wf.FormatTag == waveFormatExtensible && wf.CbSize >= 22 {
		ext := (*waveFormatExtensibleHeader)(unsafe.Pointer(fmtPtr))
		isFloat = ext.SubFormat == ksSubtypeIEEEFloat
	}
	if sampleRate <= 0 || channels <= 0 || blockAlign <= 0 {
		return fmt.Errorf("invalid WASAPI mix format: sr=%d ch=%d bits=%d", sampleRate, channels, bits)
	}

	// 200ms ring buffer duration in 100ns units.
	const hnsBufferDuration = int64(2000000)
	hr, _, _ = syscall.SyscallN(
		comMethod(client, 3),
		client,
		audClntShareModeShared,
		audClntStreamFlagLoopback,
		uintptr(hnsBufferDuration),
		0,
		fmtPtr,
		0,
	)
	if hr != 0 {
		return fmt.Errorf("IAudioClient.Initialize(loopback): 0x%x", hr)
	}

	var capture uintptr
	hr, _, _ = syscall.SyscallN(comMethod(client, 14), client, uintptr(unsafe.Pointer(&iidIAudioCaptureClient)), uintptr(unsafe.Pointer(&capture)))
	if hr != 0 || capture == 0 {
		return fmt.Errorf("IAudioClient.GetService(IAudioCaptureClient): 0x%x", hr)
	}
	defer comRelease(capture)

	hr, _, _ = syscall.SyscallN(comMethod(client, 10), client)
	if hr != 0 {
		return fmt.Errorf("IAudioClient.Start: 0x%x", hr)
	}
	defer func() {
		_, _, _ = syscall.SyscallN(comMethod(client, 11), client)
	}()

	// Target ~300ms per published WAV chunk.
	targetBytes := sampleRate * channels * 2 * 3 / 10
	accum := make([]byte, 0, targetBytes)

	// Optional 20ms low-delay Opus encoder (runs only when subscribers exist).
	var opusEnc *MRDP3OpusEncoder
	var opusPCM []int16
	var opusNeed int
	sessionStart := time.Now()
	if (channels == 1 || channels == 2) && (sampleRate == 48000 || sampleRate == 24000 || sampleRate == 16000 || sampleRate == 12000 || sampleRate == 8000) {
		if enc, err := NewMRDP3OpusEncoder(sampleRate, channels, 64_000); err == nil {
			opusEnc = enc
			opusNeed = enc.FrameSamples() * channels
			opusPCM = make([]int16, 0, opusNeed*2)
		}
	}

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			for {
				var packetLen uint32
				hr, _, _ = syscall.SyscallN(comMethod(capture, 5), capture, uintptr(unsafe.Pointer(&packetLen)))
				if hr != 0 {
					return fmt.Errorf("GetNextPacketSize: 0x%x", hr)
				}
				if packetLen == 0 {
					break
				}
				var dataPtr uintptr
				var numFrames uint32
				var flags uint32
				hr, _, _ = syscall.SyscallN(
					comMethod(capture, 3),
					capture,
					uintptr(unsafe.Pointer(&dataPtr)),
					uintptr(unsafe.Pointer(&numFrames)),
					uintptr(unsafe.Pointer(&flags)),
					0,
					0,
				)
				if hr != 0 {
					return fmt.Errorf("GetBuffer: 0x%x", hr)
				}
				nBytes := int(numFrames) * blockAlign
				startLen := len(accum)
				if flags&audClntBufferFlagSilent != 0 || dataPtr == 0 {
					accum = append(accum, make([]byte, int(numFrames)*channels*2)...)
				} else {
					raw := unsafe.Slice((*byte)(unsafe.Pointer(dataPtr)), nBytes)
					accum = appendConvertedPCM16(accum, raw, isFloat, bits)
				}
				_, _, _ = syscall.SyscallN(comMethod(capture, 4), capture, uintptr(numFrames))

				if opusEnc != nil && b.hasOpusSubscribers() {
					chunkBytes := accum[startLen:]
					nSamples := len(chunkBytes) / 2
					for i := 0; i < nSamples; i++ {
						opusPCM = append(opusPCM, int16(binary.LittleEndian.Uint16(chunkBytes[i*2:i*2+2])))
					}
					for len(opusPCM) >= opusNeed {
						tsMS := uint32(time.Since(sessionStart).Milliseconds())
						if pkt, _, err := opusEnc.EncodePCM16Frame(opusPCM[:opusNeed], b.opusSeq.Add(1), tsMS); err == nil {
							b.publishOpus(pkt)
						}
						rem := copy(opusPCM, opusPCM[opusNeed:])
						opusPCM = opusPCM[:rem]
					}
				} else if len(opusPCM) > 0 {
					opusPCM = opusPCM[:0]
				}

				if len(accum) >= targetBytes {
					wav := EncodeWAVPCM16(accum, sampleRate, channels)
					b.latest.Store(&AudioChunk{
						Seq:        b.seq.Add(1),
						SampleRate: sampleRate,
						Channels:   channels,
						WAV:        wav,
					})
					accum = accum[:0]
				}
			}
		}
	}
}

func appendConvertedPCM16(dst, src []byte, isFloat bool, bits int) []byte {
	if isFloat && bits == 32 {
		samples := len(src) / 4
		for i := 0; i < samples; i++ {
			f := math.Float32frombits(binary.LittleEndian.Uint32(src[i*4 : i*4+4]))
			if f > 1 {
				f = 1
			} else if f < -1 {
				f = -1
			}
			s := int16(math.Round(float64(f) * 32767))
			var b [2]byte
			binary.LittleEndian.PutUint16(b[:], uint16(s))
			dst = append(dst, b[0], b[1])
		}
		return dst
	}
	if !isFloat && bits == 16 {
		return append(dst, src...)
	}
	return dst
}
