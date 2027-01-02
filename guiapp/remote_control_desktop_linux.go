//go:build linux

package guiapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/rdpd"
	xdraw "golang.org/x/image/draw"
)

const linuxDesktopCmdTimeout = 5 * time.Second

var (
	rcLinuxTileDiffer = rdpd.NewTileDiffer(rdpd.DefaultTileSize)

	rcLinuxMonMu      sync.Mutex
	rcLinuxMonCache   []mrdp.Monitor
	rcLinuxMonCacheAt time.Time

	rcLinuxBinMu    sync.Mutex
	rcLinuxBinCache = map[string]string{}
)

func lookupLinuxBin(name string) (string, bool) {
	rcLinuxBinMu.Lock()
	defer rcLinuxBinMu.Unlock()
	if p, ok := rcLinuxBinCache[name]; ok {
		return p, p != ""
	}
	p, err := exec.LookPath(name)
	if err != nil {
		rcLinuxBinCache[name] = ""
		return "", false
	}
	rcLinuxBinCache[name] = p
	return p, true
}

func runLinuxCmdOutput(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), linuxDesktopCmdTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}

func runLinuxCmd(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), linuxDesktopCmdTimeout)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Run()
}

func enumLocalMonitors() []mrdp.Monitor {
	now := time.Now()
	rcLinuxMonMu.Lock()
	if !rcLinuxMonCacheAt.IsZero() && now.Sub(rcLinuxMonCacheAt) < 2*time.Second {
		cp := make([]mrdp.Monitor, len(rcLinuxMonCache))
		copy(cp, rcLinuxMonCache)
		rcLinuxMonMu.Unlock()
		return cp
	}
	rcLinuxMonMu.Unlock()

	xrandr, ok := lookupLinuxBin("xrandr")
	if !ok {
		return nil
	}
	out, err := runLinuxCmdOutput(xrandr, "--query")
	if err != nil {
		return nil
	}
	mons := parseXrandrMonitors(string(out))
	rcLinuxMonMu.Lock()
	rcLinuxMonCache = make([]mrdp.Monitor, len(mons))
	copy(rcLinuxMonCache, mons)
	rcLinuxMonCacheAt = now
	rcLinuxMonMu.Unlock()
	return mons
}

func captureLinuxFullPNG(targetOutput string) ([]byte, bool, error) {
	// Wayland: grim writes PNG directly to stdout. When targetOutput is known,
	// try single-output capture first to avoid decoding the whole virtual desktop.
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if grim, ok := lookupLinuxBin("grim"); ok {
			if targetOutput != "" {
				if out, gErr := runLinuxCmdOutput(grim, "-o", targetOutput, "-"); gErr == nil && len(out) > 0 {
					return out, true, nil
				}
			}
			if out, gErr := runLinuxCmdOutput(grim, "-"); gErr == nil && len(out) > 0 {
				return out, false, nil
			}
		}
	}
	// X11 / XWayland: ImageMagick import writes PNG directly to stdout.
	if imp, ok := lookupLinuxBin("import"); ok {
		if out, iErr := runLinuxCmdOutput(imp, "-window", "root", "png:-"); iErr == nil && len(out) > 0 {
			return out, false, nil
		}
	}
	// Fallback: scrot or gnome-screenshot to a temp PNG file.
	tmp, err := os.CreateTemp("", "maclaw-rc-*.png")
	if err != nil {
		return nil, false, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	if scrot, ok := lookupLinuxBin("scrot"); ok {
		if err := runLinuxCmd(scrot, "-o", tmpPath); err == nil {
			if raw, rErr := os.ReadFile(tmpPath); rErr == nil && len(raw) > 0 {
				return raw, false, nil
			}
		}
	}
	if gss, ok := lookupLinuxBin("gnome-screenshot"); ok {
		if err := runLinuxCmd(gss, "-f", tmpPath); err == nil {
			if raw, rErr := os.ReadFile(tmpPath); rErr == nil && len(raw) > 0 {
				return raw, false, nil
			}
		}
	}
	return nil, false, errors.New("Linux 远控截屏需要安装 grim (Wayland) 或 scrot / imagemagick / gnome-screenshot (X11)")
}

func captureLinuxDisplayRGBA(displayID string, maxWidth int) (*image.RGBA, int, int, string, error) {
	mons := enumLocalMonitors()
	mon, hasMon := rdpd.ResolveMonitor(mons, displayID)
	resolvedID := "0"
	targetOutput := ""
	if hasMon {
		resolvedID = mon.ID
		targetOutput = mon.Name
	}

	rawPNG, singleOutputCaptured, err := captureLinuxFullPNG(targetOutput)
	if err != nil {
		return nil, 0, 0, "", err
	}
	dec, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, 0, 0, "", err
	}
	b := dec.Bounds()
	var full *image.RGBA
	if r, ok := dec.(*image.RGBA); ok && b.Min == (image.Point{}) {
		full = r
	} else {
		full = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(full, full.Bounds(), dec, b.Min, draw.Src)
	}

	srcW, srcH := b.Dx(), b.Dy()
	if hasMon && !singleOutputCaptured && mon.Width > 0 && mon.Height > 0 && (srcW > mon.Width || srcH > mon.Height) {
		minX, minY := mons[0].X, mons[0].Y
		for _, m := range mons[1:] {
			if m.X < minX {
				minX = m.X
			}
			if m.Y < minY {
				minY = m.Y
			}
		}
		if r, okCrop := cropPrimaryMonitorRect(srcW, srcH, mon.Width, mon.Height, minX-mon.X, minY-mon.Y); okCrop {
			cropped := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
			draw.Draw(cropped, cropped.Bounds(), full, r.Min, draw.Src)
			full = cropped
			srcW, srcH = r.Dx(), r.Dy()
		}
	}

	if maxWidth <= 0 || srcW <= maxWidth {
		return full, srcW, srcH, resolvedID, nil
	}
	dstW := maxWidth
	dstH := int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), full, full.Bounds(), draw.Src, nil)
	return dst, srcW, srcH, resolvedID, nil
}

func captureDesktopFrameROICrop(req desktopFrameRequest, _ bool) (desktopFrameResult, error) {
	img, srcW, srcH, did, err := captureLinuxDisplayRGBA(req.DisplayID, 0)
	if err != nil {
		return desktopFrameResult{}, err
	}
	res, err := cropAndEncodeDesktopImage(img, srcW, srcH, req)
	if err == nil {
		res.DisplayID = did
	}
	return res, err
}

func captureDesktopFrameJPEG(maxWidth, quality int, _ bool, displayID string) (desktopFrameResult, error) {
	img, srcW, srcH, did, err := captureLinuxDisplayRGBA(displayID, maxWidth)
	if err != nil {
		return desktopFrameResult{}, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return desktopFrameResult{}, fmt.Errorf("jpeg encode: %w", err)
	}
	b := img.Bounds()
	return desktopFrameResult{
		JPEGBase64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width:      b.Dx(),
		Height:     b.Dy(),
		SrcWidth:   srcW,
		SrcHeight:  srcH,
		MIME:       "image/jpeg",
		DisplayID:  did,
	}, nil
}

func captureDesktopTileFrame(maxWidth, quality int, forceFull, _ bool) (any, error) {
	img, _, _, _, err := captureLinuxDisplayRGBA("", maxWidth)
	if err != nil {
		return nil, err
	}
	return rcLinuxTileDiffer.Diff(img, quality, forceFull), nil
}

func applyRemoteDesktopInput(ev desktopInputEvent) error {
	kind := strings.ToLower(strings.TrimSpace(ev.Kind))
	nx := clampNormCoord(ev.X)
	ny := clampNormCoord(ev.Y)
	px, py := int(math.Round(nx*1919)), int(math.Round(ny*1079))
	if mon, ok := rdpd.ResolveMonitor(enumLocalMonitors(), ev.DisplayID); ok && mon.Width > 0 && mon.Height > 0 {
		px = mon.X + int(math.Round(nx*float64(mon.Width-1)))
		py = mon.Y + int(math.Round(ny*float64(mon.Height-1)))
	}

	// Wayland native text fallback via wtype when xdotool is not installed.
	if kind == "text" && os.Getenv("WAYLAND_DISPLAY") != "" {
		if _, ok := lookupLinuxBin("xdotool"); !ok {
			if wtype, wOK := lookupLinuxBin("wtype"); wOK {
				text := rcTruncateInputRunes(ev.Text, 4096)
				if text == "" {
					return nil
				}
				return runLinuxCmd(wtype, "--", text)
			}
		}
	}

	xdotool, ok := lookupLinuxBin("xdotool")
	if !ok {
		return errors.New("Linux 远控键鼠输入需要安装 xdotool")
	}
	btn := "1"
	switch strings.ToLower(strings.TrimSpace(ev.Button)) {
	case "middle":
		btn = "2"
	case "right":
		btn = "3"
	}
	sx, sy := strconv.Itoa(px), strconv.Itoa(py)

	// Always pass `--` before coordinates so negative multi-monitor coordinates
	// (e.g. -1920) are not interpreted as xdotool option flags.
	switch kind {
	case "move":
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy)
	case "down":
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "mousedown", btn)
	case "up":
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "mouseup", btn)
	case "click":
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "click", btn)
	case "dblclick":
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "click", "--repeat", "2", "--delay", "40", btn)
	case "wheel":
		steps := scrollStepsFromDeltaY(ev.DeltaY)
		if steps == 0 {
			return nil
		}
		scrollBtn := "5" // down
		if ev.DeltaY < 0 {
			scrollBtn = "4" // up
		}
		if steps == 1 {
			return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "click", scrollBtn)
		}
		return runLinuxCmd(xdotool, "mousemove", "--", sx, sy, "click", "--repeat", strconv.Itoa(steps), "--delay", "15", scrollBtn)
	case "keydown", "keyup":
		ks := mapCodeToX11Keysym(ev.Code, ev.Key)
		if ks == "" {
			return nil
		}
		return runLinuxCmd(xdotool, kind, "--", ks)
	case "text":
		text := rcTruncateInputRunes(ev.Text, 4096)
		if text == "" {
			return nil
		}
		return runLinuxCmd(xdotool, "type", "--clearmodifiers", "--delay", "0", "--", text)
	default:
		return errors.New("unsupported desktop input kind")
	}
}

func captureDesktopAudioChunk() desktopAudioResult {
	return desktopAudioResult{MIME: "audio/wav"}
}
