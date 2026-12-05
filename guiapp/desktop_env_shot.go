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
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/remote"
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

// desktopEnvCaptureShot takes the picture of this computer. The tests
// swap it so they do not need a real screen.
var desktopEnvCaptureShot = func(s *desktopEnvService) (desktopEnvShot, error) {
	return s.captureHostShot()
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
var desktopEnvDisplays = remote.EnumDisplays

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
		return desktop.ShotRegion{X: d.X, Y: d.Y, Width: d.Width, Height: d.Height},
			screenW, screenH, float64(imageW) / float64(d.Width)
	}
	// The picture is the whole virtual desktop.
	scale := 1.0
	if screenW > 0 {
		scale = float64(imageW) / float64(screenW)
	}
	return desktop.ShotRegion{X: minX, Y: minY, Width: screenW, Height: screenH}, screenW, screenH, scale
}

// desktopEnvScreenSize is the size of this computer's screen in screen
// units, without taking a picture.
func desktopEnvScreenSize() (int, int) {
	displays, err := desktopEnvDisplays()
	if err != nil || len(displays) == 0 {
		return 0, 0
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
		return 0, 0
	}
	return maxX - minX, maxY - minY
}

// desktopEnvHostPNG photographs this computer's screen.
func desktopEnvHostPNG() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		if !desktopEnvScreenRecordingAllowed() {
			return "", errors.New("this computer has not granted screen recording permission; grant it in System Settings > Privacy & Security > Screen Recording")
		}
		return desktopEnvDarwinPNG()
	case "windows":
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
	out, err := exec.Command("screencapture", "-x", name).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("the screen capture failed: %s", strings.TrimSpace(string(out)))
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
// are. A blinking cursor does not read as a change, a page that loaded
// does.
const desktopEnvFingerprintStep = 16

// desktopEnvShotFingerprint is a coarse fingerprint of a picture.
func desktopEnvShotFingerprint(data []byte) (string, error) {
	img, err := decodeDesktopEnvImage(data)
	if err != nil {
		return "", err
	}
	bounds := img.Bounds()
	sum := sha256.New()
	sample := make([]byte, 0, 3)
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
		cropped, ok := cropDesktopEnvImage(img, region, shot.Scale, opts.Region)
		if !ok {
			return shot, errors.New("the requested region is outside this computer's screen")
		}
		img = cropped
		region = opts.Region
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

// cropDesktopEnvImage cuts the screen rectangle out of a picture.
func cropDesktopEnvImage(img image.Image, region desktop.ShotRegion, scale float64, crop desktop.ShotRegion) (image.Image, bool) {
	if scale <= 0 {
		scale = 1
	}
	bounds := img.Bounds()
	x := int(float64(crop.X-region.X)*scale + 0.5)
	y := int(float64(crop.Y-region.Y)*scale + 0.5)
	width := int(float64(crop.Width)*scale + 0.5)
	height := int(float64(crop.Height)*scale + 0.5)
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
		return nil, false
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(out, out.Bounds(), img, image.Point{X: x, Y: y}, draw.Src)
	return out, true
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
