package guiapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/remote"
	wailsruntime "github.com/RapidAI/CodeClaw/guiapp/wruntime"
	xdraw "golang.org/x/image/draw"
)

// desktopEnvShot is one picture of this computer and how its pixels map
// onto the screen the input simulator drives.
type desktopEnvShot struct {
	Data         []byte
	MIME         string
	ScreenWidth  int
	ScreenHeight int
	ImageWidth   int
	ImageHeight  int
	// Region is the screen rectangle the picture covers.
	Region desktop.ShotRegion
	// Scale is picture pixels per screen unit. A retina screen is 2.
	Scale float64
}

// toDesktopShot is the geometry the hub reads from the response headers.
func (s desktopEnvShot) toDesktopShot() desktop.Shot {
	return desktop.Shot{
		Data:         s.Data,
		MIME:         s.MIME,
		ScreenWidth:  s.ScreenWidth,
		ScreenHeight: s.ScreenHeight,
		ImageWidth:   s.ImageWidth,
		ImageHeight:  s.ImageHeight,
		Region:       s.Region,
		Scale:        s.Scale,
	}
}

// desktopEnvCaptureShotTimeout bounds one host screen capture so a stalled
// OS capture call fails fast (HTTP 502) instead of hanging the caller until
// its 90s hard step timeout.
var desktopEnvCaptureShotTimeout = 10 * time.Second

// desktopEnvShotFlight coalesces concurrent host screen captures (e.g. the
// live viewer stream and a bot screenshot arriving together) onto one OS
// capture call. Normal concurrent callers share the fresh frame instead of
// getting spurious busy errors, while a hung display driver still keeps at
// most one OS capture goroutine in flight and times out every waiter at
// desktopEnvCaptureShotTimeout.
type desktopEnvShotCall struct {
	done chan struct{}
	shot desktopEnvShot
	err  error
}

var (
	desktopEnvShotMu     sync.Mutex
	desktopEnvShotActive *desktopEnvShotCall
)

// desktopEnvCaptureShot takes the picture of this computer. The tests
// swap it so they do not need a real screen.
var desktopEnvCaptureShot = func(s *desktopEnvService) (desktopEnvShot, error) {
	return s.captureHostShotWithTimeout(desktopEnvCaptureShotTimeout)
}

func (s *desktopEnvService) captureHostShotWithTimeout(timeout time.Duration) (desktopEnvShot, error) {
	if timeout <= 0 {
		return s.captureHostShot()
	}
	desktopEnvShotMu.Lock()
	call := desktopEnvShotActive
	if call == nil {
		call = &desktopEnvShotCall{done: make(chan struct{})}
		desktopEnvShotActive = call
		go func(c *desktopEnvShotCall) {
			defer func() {
				desktopEnvShotMu.Lock()
				if desktopEnvShotActive == c {
					desktopEnvShotActive = nil
				}
				desktopEnvShotMu.Unlock()
				close(c.done)
			}()
			c.shot, c.err = s.captureHostShot()
		}(call)
	}
	desktopEnvShotMu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-call.done:
		return call.shot, call.err
	case <-timer.C:
		log.Printf("[desktop-env] captureHostShot timed out after %s", timeout)
		return desktopEnvShot{}, fmt.Errorf("host screen capture timed out after %s", timeout)
	}
}

// captureHostShot photographs this computer's screen and works out how
// the picture's pixels map onto the screen the input simulator drives.
// The mapping is the one the computer use capture uses: the display's own
// size against the picture's pixels. A retina screen therefore reports a
// scale of 2, and every click the bot makes lands where it looked.
func (s *desktopEnvService) captureHostShot() (desktopEnvShot, error) {
	png, err := desktopEnvHostPNG()
	if err != nil {
		return desktopEnvShot{}, err
	}
	raw, err := base64.StdEncoding.DecodeString(png)
	if err != nil {
		return desktopEnvShot{}, errors.New("the screen capture is not base64")
	}
	width, height, ok := desktop.ImageSize(raw)
	if !ok {
		return desktopEnvShot{}, errors.New("the screen capture is not a readable image")
	}
	region, screenW, screenH, scale := desktopEnvShotGeometry(width, height)
	return desktopEnvShot{
		Data:         raw,
		MIME:         "image/png",
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		ImageWidth:   width,
		ImageHeight:  height,
		Region:       region,
		Scale:        scale,
	}, nil
}

// desktopEnvDisplays lists the displays of this computer. The tests
// swap it so they do not depend on the machine they run on.
var desktopEnvDisplays = desktopEnvListDisplays

// desktopEnvListDisplays lists the displays in the coordinate space the
// input simulator drives.
//
// macOS drives the mouse in points, so the points rectangle is the one
// the picture's scale is measured against: a retina screen is 2. The
// running desktop knows its screens through CoreGraphics, which works
// even when the shell-out the remote package uses cannot run — a stock
// macOS has no PyObjC, so that list is often empty. Windows and Linux
// keep the remote package, whose list is in the same pixels the capture
// uses.
func desktopEnvListDisplays() ([]remote.DisplayInfo, error) {
	if runtime.GOOS == "darwin" {
		if screens := desktopEnvDarwinScreens(); len(screens) > 0 {
			return screens, nil
		}
	}
	return remote.EnumDisplays()
}

// desktopEnvDarwinScreens maps the screens of the running desktop onto
// the display list.
func desktopEnvDarwinScreens() []remote.DisplayInfo {
	app := wailsruntime.Application()
	if app == nil || app.Screen == nil {
		return nil
	}
	screens := app.Screen.GetAll()
	out := make([]remote.DisplayInfo, 0, len(screens))
	for _, screen := range screens {
		if screen == nil || screen.Bounds.Width <= 0 || screen.Bounds.Height <= 0 {
			continue
		}
		out = append(out, remote.DisplayInfo{
			Index:   len(out),
			Name:    screen.Name,
			X:       screen.Bounds.X,
			Y:       screen.Bounds.Y,
			Width:   screen.Bounds.Width,
			Height:  screen.Bounds.Height,
			Scale:   float64(screen.ScaleFactor),
			Primary: screen.IsPrimary,
		})
	}
	return out
}

// desktopEnvPrimaryDisplay is the display this computer shows to the
// bot: the primary one, in the coordinate space of the capture.
func desktopEnvPrimaryDisplay() (remote.DisplayInfo, bool) {
	displays, err := desktopEnvDisplays()
	if err != nil {
		return remote.DisplayInfo{}, false
	}
	for _, d := range displays {
		if d.Primary && d.Width > 0 && d.Height > 0 {
			return d, true
		}
	}
	for _, d := range displays {
		if d.Width > 0 && d.Height > 0 {
			return d, true
		}
	}
	return remote.DisplayInfo{}, false
}

// desktopEnvShotGeometry works out the screen rectangle a picture covers
// and how many picture pixels one screen unit is. The display list is the
// authority: it is in the same coordinate space as the input simulator,
// so a retina screen reports 2 and a scaled desktop reports the scale it
// really has.
func desktopEnvShotGeometry(imageW, imageH int) (desktop.ShotRegion, int, int, float64) {
	displays, err := desktopEnvDisplays()
	if err != nil || len(displays) == 0 {
		return desktop.ShotRegion{Width: imageW, Height: imageH}, imageW, imageH, 1
	}
	minX, minY, maxX, maxY := 0, 0, 0, 0
	seen := false
	for _, d := range displays {
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if !seen {
			minX, minY, maxX, maxY = d.X, d.Y, d.X+d.Width, d.Y+d.Height
			seen = true
			continue
		}
		if d.X < minX {
			minX = d.X
		}
		if d.Y < minY {
			minY = d.Y
		}
		if d.X+d.Width > maxX {
			maxX = d.X + d.Width
		}
		if d.Y+d.Height > maxY {
			maxY = d.Y + d.Height
		}
	}
	if !seen {
		return desktop.ShotRegion{Width: imageW, Height: imageH}, imageW, imageH, 1
	}
	screenW, screenH := maxX-minX, maxY-minY
	// The primary display first: two displays of the same size would
	// otherwise be picked by the order they were enumerated in.
	ordered := make([]remote.DisplayInfo, 0, len(displays))
	for _, d := range displays {
		if d.Primary {
			ordered = append(ordered, d)
		}
	}
	for _, d := range displays {
		if !d.Primary {
			ordered = append(ordered, d)
		}
	}
	for _, d := range ordered {
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if !screenshotMatchesDisplay(imageW, imageH, d.Width, d.Height) {
			continue
		}
		// The picture is one display. The screen size is the extent that
		// display reaches in the coordinate space the simulator drives,
		// so the clamp in Shot.ToScreen cannot cut a valid click.
		return desktop.ShotRegion{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height},
			d.X + d.Width, d.Y + d.Height, float64(imageW) / float64(d.Width)
	}
	// The picture is the whole virtual desktop.
	scale := 1.0
	if screenW > 0 {
		scale = float64(imageW) / float64(screenW)
	}
	return desktop.ShotRegion{X: minX, Y: minY, Width: screenW, Height: screenH}, maxX, maxY, scale
}

// desktopEnvScreenSize is the size of this computer's screen in screen
// units, without taking a picture. It is the extent the primary display
// reaches in the coordinate space the simulator drives — the same number
// the screenshot headers report, so the two never contradict each other.
func desktopEnvScreenSize() (int, int) {
	display, ok := desktopEnvPrimaryDisplay()
	if !ok {
		return 0, 0
	}
	return display.X + display.Width, display.Y + display.Height
}

// desktopEnvHostPNG photographs this computer's screen. Tests may swap it.
var desktopEnvHostPNG = func() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		png, err := desktopEnvDarwinPNG()
		if err == nil && png != "" {
			return png, nil
		}
		if !desktopEnvScreenRecordingAllowed() {
			return "", errors.New("this computer has not granted screen recording permission; grant it in System Settings > Privacy & Security > Screen Recording")
		}
		if err != nil {
			return "", err
		}
		return "", errors.New("the screen capture produced no image")
	case "windows":
		// The native capture takes the top left corner of the virtual
		// desktop, which is the primary display only when nothing sits
		// to the left of it. Capturing the display's own rectangle keeps
		// the picture and the geometry header about the same pixels.
		if display, ok := desktopEnvPrimaryDisplay(); ok {
			png, err := remote.NativeScreenshotRect(display.X, display.Y, display.Width, display.Height)
			if err == nil && png != "" {
				return png, nil
			}
		}
		png, err := remote.NativeScreenshot()
		if err == nil && png != "" {
			return png, nil
		}
	}
	return desktopEnvCommandPNG()
}

// desktopEnvScreenPermissionTTL is how long the screen recording
// permission answer is reused. The check takes a picture of its own, so a
// wait that polls the screen every second must not pay for it every
// time.
const desktopEnvScreenPermissionTTL = time.Minute

var (
	desktopEnvPermissionMu sync.Mutex
	desktopEnvPermissionAt time.Time
	desktopEnvPermissionOK bool
)

// desktopEnvScreenRecordingAllowed reports whether this computer may take
// a picture of its screen.
func desktopEnvScreenRecordingAllowed() bool {
	desktopEnvPermissionMu.Lock()
	defer desktopEnvPermissionMu.Unlock()
	now := time.Now()
	if !desktopEnvPermissionAt.IsZero() && now.Sub(desktopEnvPermissionAt) < desktopEnvScreenPermissionTTL {
		return desktopEnvPermissionOK
	}
	allowed := remote.CheckScreenRecordingPermission()
	desktopEnvPermissionAt = now
	desktopEnvPermissionOK = allowed
	return allowed
}

// desktopEnvDarwinPNG takes the picture with the system tool. It is the
// only capture on macOS that needs no helper process, and it needs the
// screen recording permission the person grants in System Settings.
func desktopEnvDarwinPNG() (string, error) {
	file, err := os.CreateTemp("", "maclaw-screen-*.png")
	if err != nil {
		return "", fmt.Errorf("the screen capture could not be prepared: %v", err)
	}
	name := file.Name()
	_ = file.Close()
	defer os.Remove(name)
	// Display 1 is the main display. The picture is that display alone,
	// so the points the simulator drives and the pixels of the picture
	// describe the same rectangle. A macOS that refuses the display
	// argument falls back to the whole screen.
	scBin := "/usr/sbin/screencapture"
	if _, statErr := os.Stat(scBin); statErr != nil {
		scBin = "screencapture"
	}
	out, err := exec.Command(scBin, "-x", "-D", "1", name).CombinedOutput()
	if err != nil {
		out, err = exec.Command(scBin, "-x", name).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("the screen capture failed: %s", strings.TrimSpace(string(out)))
		}
	}
	data, err := os.ReadFile(name)
	if err != nil || len(data) == 0 {
		return "", errors.New("the screen capture produced no image")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// desktopEnvCommandPNG falls back to the platform's own screenshot
// command: the path for a linux desktop, and for a windows capture the
// native one could not take.
func desktopEnvCommandPNG() (string, error) {
	command := remote.BuildScreenshotCommand()
	if command == "" {
		return "", errors.New("this platform cannot take a screenshot")
	}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		cmd = exec.Command("sh", "-c", command)
	}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("the screen capture failed: %v", err)
	}
	png, err := remote.ParseScreenshotOutput(string(out))
	if err != nil {
		return "", err
	}
	return png, nil
}

// desktopEnvShotToken is the fingerprint of a picture. The same screen
// has the same token, a screen that changed has another one.
func desktopEnvShotToken(shot desktopEnvShot) (string, error) {
	return desktopEnvShotFingerprint(shot.Data)
}

// desktopEnvFingerprintStep is how far apart two samples of a picture
// are. The capture never draws the mouse pointer, so a dense sample does
// not turn a blinking cursor into a change; it only stops a small widget
// (a typed character, a toast) from falling between two samples and
// making the screen look still.
const desktopEnvFingerprintStep = 4

// desktopEnvShotFingerprint is a coarse fingerprint of a picture.
func desktopEnvShotFingerprint(data []byte) (string, error) {
	img, err := decodeDesktopEnvImage(data)
	if err != nil {
		return "", err
	}
	bounds := img.Bounds()
	sum := sha256.New()
	sample := make([]byte, 0, 3)
	if rgba, ok := img.(*image.RGBA); ok {
		// The capture is an RGBA picture, so its bytes can be read
		// directly instead of going through the image interface for
		// every sample.
		for y := bounds.Min.Y; y < bounds.Max.Y; y += desktopEnvFingerprintStep {
			for x := bounds.Min.X; x < bounds.Max.X; x += desktopEnvFingerprintStep {
				off := rgba.PixOffset(x, y)
				if rgba.Pix[off+3] != 0xFF {
					// A transparent pixel is read through the image
					// interface, which premultiplies it.
					r, g, blue, _ := img.At(x, y).RGBA()
					sample = append(sample[:0], byte(r>>8), byte(g>>8), byte(blue>>8))
					sum.Write(sample)
					continue
				}
				sample = append(sample[:0], rgba.Pix[off], rgba.Pix[off+1], rgba.Pix[off+2])
				sum.Write(sample)
			}
		}
		return hex.EncodeToString(sum.Sum(nil)), nil
	}
	for y := bounds.Min.Y; y < bounds.Max.Y; y += desktopEnvFingerprintStep {
		for x := bounds.Min.X; x < bounds.Max.X; x += desktopEnvFingerprintStep {
			r, g, blue, _ := img.At(x, y).RGBA()
			sample = append(sample[:0], byte(r>>8), byte(g>>8), byte(blue>>8))
			sum.Write(sample)
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// decodeDesktopEnvImage reads a picture this computer took.
func decodeDesktopEnvImage(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("the screen capture is not a readable image")
	}
	return img, nil
}

// desktopEnvShotOptions applies the screenshot options a caller asked
// for. The crop is in screen units, the picture is in picture pixels,
// and the scale between them is the one the capture reported.
func desktopEnvShotOptions(shot desktopEnvShot, opts desktop.ShotOptions) (desktopEnvShot, error) {
	if opts.Window != "" {
		return shot, errors.New("capturing one window is not available on this computer")
	}
	if opts.Format == "webp" {
		return shot, errors.New("this computer cannot produce a webp screenshot; ask for png or jpeg")
	}
	if opts.Cursor {
		return shot, errors.New("this computer cannot draw the mouse pointer into a screenshot; ask for a plain screenshot")
	}
	if opts.Marks {
		return shot, errors.New("this computer cannot draw accessibility marks into a screenshot; ask for a plain screenshot")
	}
	if opts.Region.Empty() && opts.MaxWidth == 0 && opts.MaxHeight == 0 && (opts.Format == "" || opts.Format == "png") {
		// The picture is already what the caller asked for. The cursor
		// and the marks are layers this computer cannot draw, and
		// re-encoding the picture would only cost time.
		return shot, nil
	}
	img, err := decodeDesktopEnvImage(shot.Data)
	if err != nil {
		return shot, err
	}
	region := shot.Region
	if !opts.Region.Empty() {
		cropped, cut, ok := cropDesktopEnvImage(img, region, shot.Scale, opts.Region)
		if !ok {
			return shot, errors.New("the requested region is outside this computer's screen")
		}
		img = cropped
		region = cut
	}
	if opts.MaxWidth > 0 || opts.MaxHeight > 0 {
		img = resizeDesktopEnvImage(img, opts.MaxWidth, opts.MaxHeight)
	}
	data, mime, err := encodeDesktopEnvImage(img, opts.Format, opts.Quality)
	if err != nil {
		return shot, err
	}
	shot.Data = data
	shot.MIME = mime
	shot.Region = region
	shot.ImageWidth = img.Bounds().Dx()
	shot.ImageHeight = img.Bounds().Dy()
	if region.Width > 0 {
		shot.Scale = float64(shot.ImageWidth) / float64(region.Width)
	}
	return shot, nil
}

// cropDesktopEnvImage cuts the screen rectangle out of a picture. It
// returns the rectangle it really cut, in screen units: a crop that
// runs past the edge of the screen is cut short, and the answer has to
// name the shorter rectangle, or the geometry header would claim a
// rectangle the picture does not show and every click in it would land
// twice as far from where the bot looked.
func cropDesktopEnvImage(img image.Image, region desktop.ShotRegion, scale float64, crop desktop.ShotRegion) (image.Image, desktop.ShotRegion, bool) {
	if scale <= 0 {
		scale = 1
	}
	// The overlap of the asked rectangle and the captured one, in screen
	// units. A crop that does not overlap at all is another display, and
	// this computer cannot serve it.
	left := crop.X
	if region.X > left {
		left = region.X
	}
	top := crop.Y
	if region.Y > top {
		top = region.Y
	}
	right := crop.X + crop.Width
	if region.X+region.Width < right {
		right = region.X + region.Width
	}
	bottom := crop.Y + crop.Height
	if region.Y+region.Height < bottom {
		bottom = region.Y + region.Height
	}
	if right <= left || bottom <= top {
		return nil, desktop.ShotRegion{}, false
	}
	cut := desktop.ShotRegion{X: left, Y: top, Width: right - left, Height: bottom - top}
	bounds := img.Bounds()
	x := int(float64(cut.X-region.X)*scale + 0.5)
	y := int(float64(cut.Y-region.Y)*scale + 0.5)
	width := int(float64(cut.Width)*scale + 0.5)
	height := int(float64(cut.Height)*scale + 0.5)
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if x+width > bounds.Dx() {
		width = bounds.Dx() - x
	}
	if y+height > bounds.Dy() {
		height = bounds.Dy() - y
	}
	if width <= 0 || height <= 0 {
		return nil, desktop.ShotRegion{}, false
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(out, out.Bounds(), img, image.Point{X: x, Y: y}, draw.Src)
	return out, cut, true
}

// resizeDesktopEnvImage shrinks a picture into the box a caller asked
// for. It never enlarges.
func resizeDesktopEnvImage(img image.Image, maxWidth, maxHeight int) image.Image {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if maxWidth <= 0 && maxHeight <= 0 {
		return img
	}
	if maxWidth > 0 && width > maxWidth {
		height = int(float64(height)*float64(maxWidth)/float64(width) + 0.5)
		width = maxWidth
	}
	if maxHeight > 0 && height > maxHeight {
		width = int(float64(width)*float64(maxHeight)/float64(height) + 0.5)
		height = maxHeight
	}
	if width <= 0 || height <= 0 || (width == bounds.Dx() && height == bounds.Dy()) {
		return img
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	xdraw.CatmullRom.Scale(out, out.Bounds(), img, bounds, xdraw.Over, nil)
	return out
}

// encodeDesktopEnvImage writes a picture in the format a caller asked
// for.
func encodeDesktopEnvImage(img image.Image, format string, quality int) ([]byte, string, error) {
	var buf bytes.Buffer
	if format == "jpeg" {
		if quality <= 0 {
			quality = desktop.ShotDefaultQuality
		}
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
	if err := png.Encode(&buf, img); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), "image/png", nil
}
