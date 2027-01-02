//go:build darwin && !cgo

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
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
	"github.com/RapidAI/CodeClaw/rdpd"
	xdraw "golang.org/x/image/draw"
)

var rcDarwinNoCGOTileDiffer = rdpd.NewTileDiffer(rdpd.DefaultTileSize)

func enumLocalMonitors() []mrdp.Monitor { return nil }

func captureDarwinNoCGO(displayID string, maxWidth int) (*image.RGBA, int, int, error) {
	tmp, err := os.CreateTemp("", "maclaw-rc-*.png")
	if err != nil {
		return nil, 0, 0, err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	defer os.Remove(tmpPath)

	screenIdx := 1
	if n, err := strconv.Atoi(strings.TrimSpace(displayID)); err == nil && n >= 0 {
		screenIdx = n + 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/screencapture", "-x", "-D", strconv.Itoa(screenIdx), "-t", "png", tmpPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, 0, 0, fmt.Errorf("macOS screencapture 失败: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	rawPNG, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, 0, 0, err
	}
	dec, err := png.Decode(bytes.NewReader(rawPNG))
	if err != nil {
		return nil, 0, 0, err
	}
	b := dec.Bounds()
	full := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(full, full.Bounds(), dec, b.Min, draw.Src)
	srcW, srcH := b.Dx(), b.Dy()
	if maxWidth <= 0 || srcW <= maxWidth {
		return full, srcW, srcH, nil
	}
	dstW := maxWidth
	dstH := int(math.Round(float64(srcH) * float64(maxWidth) / float64(srcW)))
	if dstH < 1 {
		dstH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), full, full.Bounds(), draw.Src, nil)
	return dst, srcW, srcH, nil
}

func captureDesktopFrameROICrop(req desktopFrameRequest, _ bool) (desktopFrameResult, error) {
	img, srcW, srcH, err := captureDarwinNoCGO(req.DisplayID, 0)
	if err != nil {
		return desktopFrameResult{}, err
	}
	return cropAndEncodeDesktopImage(img, srcW, srcH, req)
}

func captureDesktopFrameJPEG(maxWidth, quality int, _ bool, displayID string) (desktopFrameResult, error) {
	img, srcW, srcH, err := captureDarwinNoCGO(displayID, maxWidth)
	if err != nil {
		return desktopFrameResult{}, err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return desktopFrameResult{}, err
	}
	b := img.Bounds()
	did := strings.TrimSpace(displayID)
	if did == "" || strings.EqualFold(did, "primary") {
		did = "0"
	}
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
	img, _, _, err := captureDarwinNoCGO("", maxWidth)
	if err != nil {
		return nil, err
	}
	return rcDarwinNoCGOTileDiffer.Diff(img, quality, forceFull), nil
}

func applyRemoteDesktopInput(_ desktopInputEvent) error {
	return errors.New("当前非 CGO macOS 构建暂不支持远控键鼠输入")
}

func captureDesktopAudioChunk() desktopAudioResult {
	return desktopAudioResult{MIME: "audio/wav"}
}
