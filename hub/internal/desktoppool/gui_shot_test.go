package desktoppool

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// guiShotPNG is a picture the fake computer answers with. The geometry
// travels in the headers, so the picture itself can be small.
func guiShotPNG(t *testing.T) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, 2, 2))
	draw.Draw(picture, picture.Bounds(), &image.Uniform{C: color.RGBA{10, 20, 30, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, picture); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// guiShotNode answers the screenshot route the way the GUI desktop
// environment service does: the picture beside the geometry headers that
// say how its pixels map onto the screen.
func guiShotNode(seen *[]string, png []byte) *http.Client {
	return &http.Client{Transport: guiNodeRT(func(r *http.Request) (*http.Response, error) {
		*seen = append(*seen, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/v1/desktops/ensure":
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"status":"running"}`)),
				Request:    r,
			}, nil
		case "/v1/desktops/screenshot":
			header := http.Header{"Content-Type": []string{"image/png"}}
			header.Set(desktop.HeaderShotScreen, "1440x900")
			header.Set(desktop.HeaderShotImage, "2880x1800")
			header.Set(desktop.HeaderShotRegion, "0,0,1440,900")
			header.Set(desktop.HeaderShotScale, "2.000000")
			return &http.Response{StatusCode: http.StatusOK, Header: header, Body: io.NopCloser(bytes.NewReader(png)), Request: r}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader("404 page not found")),
			Request:    r,
		}, nil
	})}
}

// A registered computer answers a screenshot with the geometry headers.
// The hub reads the scale from them, so the picture pixels a bot clicks
// in become the screen units the computer's own input simulator drives:
// a retina screen is a scale of 2.
func TestPersonalComputerShotCarriesTheGeometry(t *testing.T) {
	pool := New(&memSettings{}, memDir{})
	var seen []string
	pool.Nodes = func(context.Context, string, string, string) *http.Client {
		return guiShotNode(&seen, guiShotPNG(t))
	}
	pool.NodeOnline = func(context.Context, string, string) bool { return true }
	ctx := context.Background()
	if _, err := pool.AttachOwnedServer(ctx, "tenant-a", "alice", Server{
		Name: "alice-pc", BaseURL: NodeBaseURL("node-gui"), AccessToken: "desk-token", NodeID: "node-gui",
	}); err != nil {
		t.Fatal(err)
	}
	botUser := desktop.BotDesktopUser("alice", "bot_a")
	pinned := WithComputer(ctx, "node-gui")

	shot, _, err := pool.ScreenshotWith(pinned, "tenant-a", botUser, "", "", desktop.ShotOptions{})
	if err != nil {
		t.Fatalf("read the screen of the registered computer: %v", err)
	}
	if shot.Scale != 2 {
		t.Fatalf("scale = %v, want 2", shot.Scale)
	}
	if shot.ScreenWidth != 1440 || shot.ScreenHeight != 900 {
		t.Fatalf("screen = %dx%d", shot.ScreenWidth, shot.ScreenHeight)
	}
	if shot.ImageWidth != 2880 || shot.ImageHeight != 1800 {
		t.Fatalf("image = %dx%d", shot.ImageWidth, shot.ImageHeight)
	}
	if x, y := shot.ToScreen(1440, 900); x != 720 || y != 450 {
		t.Fatalf("the middle of the picture landed on %d,%d", x, y)
	}

	// The headers are also what lets a caller ask for a smaller picture:
	// without them the hub refuses every optioned screenshot.
	if _, _, err := pool.ScreenshotWith(pinned, "tenant-a", botUser, "", "", desktop.ShotOptions{MaxWidth: 1024}); err != nil {
		t.Fatalf("the optioned screenshot was refused: %v", err)
	}
}
