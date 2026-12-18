package guiapp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"time"
)

// Starting numbers from the live-desktop plan. They are not an API.
var (
	skydiveIdleChange   = 0.03
	skydiveIdleGap      = 600 * time.Millisecond
	skydiveActingChange = 0.012
	skydiveActingGap    = 120 * time.Millisecond
	skydiveDiffTick     = 120 * time.Millisecond
)

// skydiveFrame is one foreground crop. The diff uses pixels only. It does
// not call cuSession and it does not call a model. at is the completion time
// of the capture and feeds the fresh-frame wait.
type skydiveFrame struct {
	pixels []byte
	at     time.Time
}

// skydiveCaptureFrame reads the current foreground crop. Tests replace it.
// Production captures the same window crop computer_observe uses when no
// window is named, and it does not raise that window.
var skydiveCaptureFrame = func() (skydiveFrame, error) {
	cap, err := captureComputerUseScreen(0, "", true)
	if err != nil {
		return skydiveFrame{}, err
	}
	pixels, err := skydivePixelsFromPNG(cap.PNG)
	if err != nil {
		return skydiveFrame{}, err
	}
	return skydiveFrame{pixels: pixels}, nil
}

func skydivePixelsFromPNG(pngB64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(pngB64)
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return skydiveDownsample(img), nil
}

// skydiveDownsample is a 32×32 grayscale crop. The ratio is counted on this
// grid, not on the compressed PNG bytes.
func skydiveDownsample(img image.Image) []byte {
	const n = 32
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil
	}
	out := make([]byte, n*n)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			sx := b.Min.X + x*b.Dx()/n
			sy := b.Min.Y + y*b.Dy()/n
			r, g, bl, _ := img.At(sx, sy).RGBA()
			out[y*n+x] = byte((r + g + bl) / 3 >> 8)
		}
	}
	return out
}

// skydiveOnDiffWake runs when a foreground change clears the threshold.
// Empty means the loop opens one host wake. Tests that only count crossings
// set this and the loop does not call the model.
var skydiveOnDiffWake func()

var (
	skydiveHideCircle = func() {}
	skydiveShowCircle = func() {}
)

func skydiveActingNow() bool {
	until := skydiveActingUntil.Load()
	if until == 0 {
		return false
	}
	return skydiveNowFn().UnixNano() < until
}

func skydiveMarkActing() {
	skydiveActingUntil.Store(skydiveNowFn().Add(skydiveActingWindow).UnixNano())
}

func skydiveResetActingForTest() {
	skydiveActingUntil.Store(0)
}

// skydiveReadForeground hides the on-screen circle before the crop is taken.
// nativeScreenshot paints topmost windows, so a visible circle would both
// enter the picture and trip the next diff.
func skydiveReadForeground() (skydiveFrame, error) {
	if skydiveHideCircle != nil {
		skydiveHideCircle()
	}
	defer func() {
		if skydiveShowCircle != nil {
			skydiveShowCircle()
		}
	}()
	if skydiveCaptureFrame == nil {
		return skydiveFrame{}, errors.New("no capture")
	}
	frame, err := skydiveCaptureFrame()
	if err == nil {
		frame.at = skydiveNowFn()
	}
	return frame, err
}

// skydiveFrameKeep is how many recent crops stay in memory while Skydive is
// armed. The diff itself only needs the previous tick, which the loop holds.
// Keeping every tick until disarm retains a full afternoon of crops.
const skydiveFrameKeep = 32

func skydiveRememberFrame(frame skydiveFrame) {
	if frame.at.IsZero() {
		frame.at = skydiveNowFn()
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if len(frame.pixels) > 0 {
		skydiveRT.lastFrameAt = frame.at
	}
	skydiveRT.frames = append(skydiveRT.frames, frame)
	extra := len(skydiveRT.frames) - skydiveFrameKeep
	if extra <= 0 {
		return
	}
	copy(skydiveRT.frames, skydiveRT.frames[extra:])
	for i := skydiveFrameKeep; i < len(skydiveRT.frames); i++ {
		skydiveRT.frames[i] = skydiveFrame{}
	}
	skydiveRT.frames = skydiveRT.frames[:skydiveFrameKeep]
}

func skydiveCurrentApp() *App {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.app
}

// skydiveDiffWakes reports a change large enough, and old enough, to look
// at. A first frame, a size change, and a ratio under the threshold do not.
func skydiveDiffWakes(prev, next []byte, since time.Duration, acting bool) bool {
	if len(prev) == 0 || len(next) == 0 || len(prev) != len(next) {
		return false
	}
	changed := 0
	for i := range prev {
		if prev[i] != next[i] {
			changed++
		}
	}
	ratio := float64(changed) / float64(len(prev))
	if acting {
		return ratio >= skydiveActingChange && since >= skydiveActingGap
	}
	return ratio >= skydiveIdleChange && since >= skydiveIdleGap
}
