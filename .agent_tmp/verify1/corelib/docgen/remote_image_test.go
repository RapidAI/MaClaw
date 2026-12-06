package docgen

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gopdf "github.com/VantageDataChat/GoPDF2"
	"golang.org/x/image/bmp"
)

func TestRemoteImageDestinationStripsMarkup(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<https://cdn.example/a.png> "气温"`, "https://cdn.example/a.png"},
		{"<https://cdn.example/my chart.png>", "https://cdn.example/my chart.png"},
		{`//cdn.example/a.png "title"`, "https://cdn.example/a.png"},
		{`https://cdn.example/a.png "title"`, "https://cdn.example/a.png"},
	}
	for _, tc := range cases {
		if got := remoteImageDestination(tc.in); got != tc.want {
			t.Fatalf("destination(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRemoteImageMediaAllowed(t *testing.T) {
	if remoteImageMediaAllowed("text/html; charset=utf-8") || remoteImageMediaAllowed("image/svg+xml") {
		t.Fatal("html and svg were accepted")
	}
	for _, ok := range []string{"", "image/png", "image/apng", "image/x-png", "image/jpeg", "image/x-jpeg", "application/octet-stream"} {
		if !remoteImageMediaAllowed(ok) {
			t.Fatalf("%q was refused", ok)
		}
	}
}

func TestNormalizeRemoteImageScalesAndRejectsATornPNG(t *testing.T) {
	wide := image.NewNRGBA(image.Rect(0, 0, remoteImageMaxEdge+1, 2))
	wide.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, wide); err != nil {
		t.Fatal(err)
	}
	ext, payload, err := normalizeRemoteImage(buf.Bytes())
	if err != nil || ext != ".png" {
		t.Fatalf("scaled ext=%s err=%v", ext, err)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width > remoteImageMaxEdge || cfg.Height < 1 {
		t.Fatalf("scaled size = %dx%d", cfg.Width, cfg.Height)
	}

	torn := buf.Bytes()[:len(buf.Bytes())-12]
	if _, _, err := normalizeRemoteImage(torn); err == nil {
		t.Fatal("a truncated png was accepted")
	}
}

func TestRemoteImageEXIFOrientationRotates90CW(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	img.Set(3, 1, color.RGBA{B: 255, A: 255})
	got := applyEXIFOrientation(img, 6).(*image.NRGBA)
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 4 {
		t.Fatalf("size %v", got.Bounds())
	}
	if c := got.NRGBAAt(1, 0); c.R != 255 || c.G != 0 || c.B != 0 {
		t.Fatalf("top-right = %+v", c)
	}
	if c := got.NRGBAAt(0, 3); c.B != 255 || c.R != 0 {
		t.Fatalf("bottom-left = %+v", c)
	}
	turned := applyEXIFOrientation(img, 3).(*image.NRGBA)
	if c := turned.NRGBAAt(3, 1); c.R != 255 {
		t.Fatalf("180 red = %+v", c)
	}
	side := applyEXIFOrientation(img, 8).(*image.NRGBA)
	if side.Bounds().Dx() != 2 || side.Bounds().Dy() != 4 {
		t.Fatalf("270 size %v", side.Bounds())
	}
	if c := side.NRGBAAt(0, 3); c.R != 255 {
		t.Fatalf("270 red = %+v", c)
	}
	if applyEXIFOrientation(img, 1) != img {
		t.Fatal("upright image was copied")
	}
	flipH := applyEXIFOrientation(img, 2).(*image.NRGBA)
	if c := flipH.NRGBAAt(3, 0); c.R != 255 || flipH.NRGBAAt(0, 1).B != 255 {
		t.Fatalf("flip horizontal red=%+v blue=%+v", flipH.NRGBAAt(3, 0), flipH.NRGBAAt(0, 1))
	}
	flipV := applyEXIFOrientation(img, 4).(*image.NRGBA)
	if c := flipV.NRGBAAt(0, 1); c.R != 255 || flipV.NRGBAAt(3, 0).B != 255 {
		t.Fatalf("flip vertical red=%+v blue=%+v", flipV.NRGBAAt(0, 1), flipV.NRGBAAt(3, 0))
	}
	transpose := applyEXIFOrientation(img, 5).(*image.NRGBA)
	if transpose.Bounds().Dx() != 2 || transpose.NRGBAAt(0, 0).R != 255 || transpose.NRGBAAt(1, 3).B != 255 {
		t.Fatalf("transpose size=%v red=%+v blue=%+v", transpose.Bounds(), transpose.NRGBAAt(0, 0), transpose.NRGBAAt(1, 3))
	}
	transverse := applyEXIFOrientation(img, 7).(*image.NRGBA)
	if transverse.Bounds().Dx() != 2 || transverse.NRGBAAt(1, 3).R != 255 || transverse.NRGBAAt(0, 0).B != 255 {
		t.Fatalf("transverse size=%v red=%+v blue=%+v", transverse.Bounds(), transverse.NRGBAAt(1, 3), transverse.NRGBAAt(0, 0))
	}
}

func TestNormalizeRemoteImageRedrawsEXIFOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 4, 2))
	img.Set(0, 0, color.RGBA{R: 220, A: 255})
	raw := jpegWithEXIFOrientation(t, img, 6)
	if jpegEXIFOrientation(raw) != 6 {
		t.Fatalf("tag = %d", jpegEXIFOrientation(raw))
	}
	ext, payload, err := normalizeRemoteImage(raw)
	if err != nil || ext != ".jpg" || bytes.Equal(payload, raw) {
		t.Fatalf("ext=%s err=%v unchanged=%v", ext, err, bytes.Equal(payload, raw))
	}
	got, err := jpeg.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 4 {
		t.Fatalf("size %v", got.Bounds())
	}
	if jpegEXIFOrientation(payload) > 1 {
		t.Fatal("redrawn jpeg kept a sideways tag")
	}
	// A one-pixel red sample is blurred by JPEG chroma, so compare the
	// corner it should land on with the corner it started in.
	r, _, _, _ := got.At(1, 0).RGBA()
	other, _, _, _ := got.At(0, 0).RGBA()
	if r <= other {
		t.Fatalf("rotated red tr=%x tl=%x", r, other)
	}
}

func jpegWithEXIFOrientation(t *testing.T, img image.Image, orientation byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	if len(raw) < 2 || raw[0] != 0xff || raw[1] != 0xd8 {
		t.Fatal("encoded jpeg has no SOI")
	}
	body := []byte("Exif\x00\x00")
	body = append(body, 0x49, 0x49, 0x2a, 0x00)
	body = append(body, 0x08, 0x00, 0x00, 0x00)
	body = append(body, 0x01, 0x00)
	body = append(body, 0x12, 0x01)
	body = append(body, 0x03, 0x00)
	body = append(body, 0x01, 0x00, 0x00, 0x00)
	body = append(body, orientation, 0x00, 0x00, 0x00)
	body = append(body, 0x00, 0x00, 0x00, 0x00)
	seg := []byte{0xff, 0xe1, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	seg = append(seg, body...)
	out := make([]byte, 0, len(raw)+len(seg))
	out = append(out, raw[:2]...)
	out = append(out, seg...)
	out = append(out, raw[2:]...)
	return out
}

func TestNormalizeRemoteImageRedrawsGIF(t *testing.T) {
	frame := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.White, color.Black})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, frame, nil); err != nil {
		t.Fatal(err)
	}
	ext, payload, err := normalizeRemoteImage(buf.Bytes())
	if err != nil || ext != ".png" || len(payload) < 26 || payload[24] != 8 || payload[25] != 2 {
		t.Fatalf("gif ext=%s err=%v depth=%d type=%d", ext, err, payloadDepth(payload), payloadType(payload))
	}
}

func TestNormalizeRemoteImageRedrawsIndexedPNGTransparency(t *testing.T) {
	plain := indexedPNG(t, false)
	if payloadType(plain) != 3 || payloadDepth(plain) != 8 || !pngEmbeddableAsIs(plain) {
		t.Fatalf("opaque indexed type=%d depth=%d", payloadType(plain), payloadDepth(plain))
	}
	if _, payload, err := normalizeRemoteImage(plain); err != nil || !bytes.Equal(payload, plain) {
		t.Fatal("opaque indexed png was redrawn")
	}

	soft := indexedPNG(t, true)
	if payloadType(soft) != 3 || payloadDepth(soft) != 8 || pngEmbeddableAsIs(soft) {
		t.Fatalf("indexed transparency type=%d depth=%d embeddable=%v", payloadType(soft), payloadDepth(soft), pngEmbeddableAsIs(soft))
	}
	ext, payload, err := normalizeRemoteImage(soft)
	if err != nil || ext != ".png" || len(payload) < 26 || payload[24] != 8 || payload[25] != 2 {
		t.Fatalf("ext=%s err=%v depth=%d type=%d", ext, err, payloadDepth(payload), payloadType(payload))
	}
	got, err := png.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	r, g, _, a := got.At(0, 0).RGBA()
	if a < 0xff00 || g < 0x4000 || r <= g {
		t.Fatalf("flattened index r=%x g=%x a=%x", r, g, a)
	}
}

func indexedPNG(t *testing.T, transparent bool) []byte {
	t.Helper()
	pal := make(color.Palette, 17)
	for i := range pal {
		pal[i] = color.NRGBA{R: uint8(i * 8), G: 20, B: 20, A: 255}
	}
	if transparent {
		pal[0] = color.NRGBA{R: 255, A: 128}
	}
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), pal)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestNormalizeRemoteImageFlattensAnAlphaPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 128})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if pngEmbeddableAsIs(buf.Bytes()) {
		t.Fatal("alpha png was copied through")
	}
	ext, payload, err := normalizeRemoteImage(buf.Bytes())
	if err != nil || ext != ".png" || len(payload) < 26 || payload[24] != 8 || payload[25] != 2 {
		t.Fatalf("ext=%s err=%v depth=%d type=%d", ext, err, payloadDepth(payload), payloadType(payload))
	}
	got, err := png.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	r, g, _, a := got.At(0, 0).RGBA()
	if a < 0xff00 || g < 0x4000 || r <= g {
		t.Fatalf("flattened pixel r=%x g=%x a=%x", r, g, a)
	}
}

func TestTrimShownImageTarget(t *testing.T) {
	short := "https://cdn.example/a.png"
	if trimShownImageTarget(short) != short {
		t.Fatal("short url changed")
	}
	long := "https://cdn.example/" + strings.Repeat("a", 300)
	got := trimShownImageTarget(long)
	if !strings.HasSuffix(got, "…") || len([]rune(got)) != 181 {
		t.Fatalf("trimmed len=%d %q", len([]rune(got)), got[:40])
	}
	signed := "https://user:token@cdn.example/a.png?" + strings.Repeat("s", 300) + "#frag"
	got = trimShownImageTarget(signed)
	if got != "https://cdn.example/a.png" {
		t.Fatalf("signed url leaked: %q", got)
	}
}

func TestRemoteImageReasonDropsTheURL(t *testing.T) {
	err := fmt.Errorf("Get \"https://cdn.example/a.png?sig=secret\": dial tcp: i/o timeout")
	got := remoteImageReason(err)
	if got != "dial tcp: i/o timeout" {
		t.Fatalf("reason = %q", got)
	}
	wrapped := &url.Error{Op: "Get", URL: "https://cdn.example/a.png?sig=secret", Err: fmt.Errorf("dial tcp: i/o timeout")}
	if got := remoteImageReason(wrapped); got != "dial tcp: i/o timeout" {
		t.Fatalf("wrapped reason = %q", got)
	}
}

func TestFetchPublicRemoteImageRejectsNonPublicHosts(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1/a.png",
		"http://169.254.169.254/latest/meta-data/",
		"https://user:pass@example.com/a.png",
		"file:///etc/passwd",
		"http://localhost/a.png",
	} {
		if _, err := fetchPublicRemoteImage(context.Background(), raw); err == nil {
			t.Fatalf("%s was accepted", raw)
		}
	}
}

func TestNormalizeRemoteImageKeepsJPEGAndReencodesBMP(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	img.Set(0, 0, color.RGBA{R: 200, G: 10, B: 10, A: 255})
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	ext, payload, err := normalizeRemoteImage(jpg.Bytes())
	if err != nil || ext != ".jpg" || !bytes.Equal(payload, jpg.Bytes()) {
		t.Fatalf("jpeg ext=%s err=%v changed=%v", ext, err, !bytes.Equal(payload, jpg.Bytes()))
	}

	var bitmap bytes.Buffer
	if err := bmp.Encode(&bitmap, img); err != nil {
		t.Fatal(err)
	}
	ext, payload, err = normalizeRemoteImage(bitmap.Bytes())
	if err != nil || ext != ".png" || len(payload) < 26 || payload[24] != 8 || payload[25] != 2 {
		t.Fatalf("bmp ext=%s err=%v depth=%d type=%d", ext, err, payloadDepth(payload), payloadType(payload))
	}
	if _, _, err := normalizeRemoteImage([]byte("<html>not a picture</html>")); err == nil {
		t.Fatal("html was accepted as an image")
	}
	if !jpegEmbeddableAsIs(jpg.Bytes()) || jpegEXIFOrientation(jpg.Bytes()) > 1 {
		t.Fatal("baseline jpeg was not embeddable")
	}
	if jpegColorEmbeddable(color.CMYKModel) {
		t.Fatal("cmyk jpeg would be copied inverted")
	}
	progressive := append([]byte(nil), jpg.Bytes()...)
	sof := bytes.Index(progressive, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("encoded jpeg has no baseline frame")
	}
	progressive[sof+1] = 0xc2
	if jpegEmbeddableAsIs(progressive) {
		t.Fatal("progressive jpeg was treated as baseline")
	}
	if ext, payload, err = normalizeRemoteImage(progressive); err == nil && bytes.Equal(payload, progressive) {
		t.Fatalf("progressive jpeg stored unchanged ext=%s", ext)
	}
	truncated := jpg.Bytes()[:len(jpg.Bytes())-2]
	if jpegEmbeddableAsIs(truncated) {
		t.Fatal("truncated jpeg was embeddable")
	}
	if _, _, err := normalizeRemoteImage(truncated); err == nil {
		t.Fatal("truncated jpeg was accepted")
	}
}

func TestRemoteMarkdownImageDownloadsOnce(t *testing.T) {
	pngBytes := tinyMermaidPNG(t)
	var calls atomic.Int32
	setRemoteImageFetcher(func(_ context.Context, rawURL string) ([]byte, error) {
		calls.Add(1)
		if rawURL != "https://cdn.example/chart.png" {
			t.Errorf("url = %s", rawURL)
		}
		return pngBytes, nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })

	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	line := "![气温](<https://cdn.example/chart.png> \"曲线\")"
	html := markdownToHTMLStyled(scratch, line, false, Style{})
	if calls.Load() != 1 || !strings.Contains(html, "<img src=") || strings.Contains(html, "图片下载失败") || strings.Contains(html, "cdn.example") {
		t.Fatalf("calls=%d html=%s", calls.Load(), html)
	}
	if !strings.Contains(html, "气温") {
		t.Fatalf("caption missing: %s", html)
	}
	again := markdownToHTMLStyled(scratch, line, false, Style{})
	if calls.Load() != 1 || again != html {
		t.Fatalf("refetch calls=%d same=%v", calls.Load(), again == html)
	}
}

func TestRemoteProtocolRelativeImageUsesHTTPS(t *testing.T) {
	var gotURL string
	setRemoteImageFetcher(func(_ context.Context, rawURL string) ([]byte, error) {
		gotURL = rawURL
		return tinyMermaidPNG(t), nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	html := markdownToHTMLStyled(scratch, "![图](//cdn.example/a.png)", false, Style{})
	if gotURL != "https://cdn.example/a.png" || !strings.Contains(html, "<img src=") {
		t.Fatalf("url=%s html=%s", gotURL, html)
	}
}

func TestRemoteMarkdownImageKeepsADownloadFailure(t *testing.T) {
	var calls atomic.Int32
	setRemoteImageFetcher(func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return []byte("<html>nope</html>"), nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })

	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	html := markdownToHTMLStyled(scratch, "![气温](https://cdn.example/missing.png)", false, Style{})
	if calls.Load() != 1 || !strings.Contains(html, "图片下载失败") || strings.Contains(html, "<img ") {
		t.Fatalf("calls=%d html=%s", calls.Load(), html)
	}
	_ = markdownToHTMLStyled(scratch, "![气温](https://cdn.example/missing.png)", false, Style{})
	if calls.Load() != 1 {
		t.Fatalf("failure was fetched again: %d", calls.Load())
	}
}

func TestRemotePrivateImageStaysText(t *testing.T) {
	setRemoteImageFetcher(nil)
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	html := markdownToHTMLStyled(scratch, "![元数据](http://169.254.169.254/a.png)", false, Style{})
	if strings.Contains(html, "<img ") || !strings.Contains(html, "图片下载失败") {
		t.Fatalf("private image embedded: %s", html)
	}
}

func TestRemoteMarkdownImageHidesTheSignedURL(t *testing.T) {
	setRemoteImageFetcher(nil)
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	html := markdownToHTMLStyled(scratch, "![x](https://user:token@cdn.example/a.png?sig=secret)", false, Style{})
	if strings.Contains(html, "token") || strings.Contains(html, "sig=") || strings.Contains(html, "secret") {
		t.Fatalf("signed url leaked: %s", html)
	}
	if !strings.Contains(html, "图片下载失败") || !strings.Contains(html, "https://cdn.example/a.png") {
		t.Fatalf("html=%s", html)
	}
	if scratch.remoteAttempts != 0 {
		t.Fatalf("a refused url spent a slot: %d", scratch.remoteAttempts)
	}
}

func TestRemoteImageBudgetSkipsPrivateURLs(t *testing.T) {
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	scratch.remoteAttempts = remoteImageMaxCount - 1
	setRemoteImageFetcher(nil)
	html := markdownToHTMLStyled(scratch, "![x](http://127.0.0.1/a.png)", false, Style{})
	if scratch.remoteAttempts != remoteImageMaxCount-1 || !strings.Contains(html, "图片下载失败") {
		t.Fatalf("attempts=%d html=%s", scratch.remoteAttempts, html)
	}
	pngBytes := tinyMermaidPNG(t)
	var calls atomic.Int32
	setRemoteImageFetcher(func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return pngBytes, nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })
	html = markdownToHTMLStyled(scratch, "![x](https://cdn.example/ok.png)", false, Style{})
	if calls.Load() != 1 || !strings.Contains(html, "<img ") || scratch.remoteAttempts != remoteImageMaxCount {
		t.Fatalf("calls=%d attempts=%d html=%s", calls.Load(), scratch.remoteAttempts, html)
	}
}

func TestRemoteImageTargetsSkipFences(t *testing.T) {
	content := strings.Join([]string{
		"![图](https://cdn.example/real.png)",
		"",
		"```",
		"![例](https://cdn.example/sample.png)",
		"```",
		"",
		"~~~",
		"![例](https://cdn.example/tilde.png)",
		"~~~",
		"",
		"$$",
		"![式](https://cdn.example/math.png)",
		"$$",
		"",
		"![后](https://cdn.example/after.png)",
	}, "\n")
	got := remoteImageTargets(content)
	if len(got) != 2 || got[0] != "https://cdn.example/real.png" || got[1] != "https://cdn.example/after.png" {
		t.Fatalf("%v", got)
	}
}

func TestRemoteImageConcurrentCallersDownloadOnce(t *testing.T) {
	pngBytes := tinyMermaidPNG(t)
	var calls atomic.Int32
	release := make(chan struct{})
	setRemoteImageFetcher(func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		<-release
		return pngBytes, nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	const rawURL = "https://cdn.example/chart.png"
	var wg sync.WaitGroup
	paths := make([]string, 2)
	oks := make([]bool, 2)
	wg.Add(2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		go func(i int) {
			defer wg.Done()
			<-start
			paths[i], oks[i] = scratch.resolveRemote(rawURL)
		}(i)
	}
	close(start)
	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if calls.Load() == 0 {
		close(release)
		wg.Wait()
		t.Fatal("download did not start")
	}
	time.Sleep(50 * time.Millisecond)
	if calls.Load() != 1 {
		close(release)
		wg.Wait()
		t.Fatalf("calls=%d before release", calls.Load())
	}
	close(release)
	wg.Wait()
	if calls.Load() != 1 || !oks[0] || !oks[1] || paths[0] == "" || paths[0] != paths[1] {
		t.Fatalf("calls=%d ok=%v,%v path=%q,%q", calls.Load(), oks[0], oks[1], paths[0], paths[1])
	}
}

func TestRemoteImageCountCapSkipsTheDownload(t *testing.T) {
	var calls atomic.Int32
	setRemoteImageFetcher(func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return tinyMermaidPNG(t), nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	scratch.remoteAttempts = remoteImageMaxCount
	html := markdownToHTMLStyled(scratch, "![x](https://cdn.example/capped.png)", false, Style{})
	if calls.Load() != 0 || !strings.Contains(html, "图片下载失败") {
		t.Fatalf("calls=%d html=%s", calls.Load(), html)
	}
}

func TestGenerateEmbedsARemoteImageOnce(t *testing.T) {
	gen := New()
	if !gen.HasFont() {
		t.Skip("跳过：系统未找到中文字体")
	}
	pngBytes := tinyMermaidPNG(t)
	var calls atomic.Int32
	setRemoteImageFetcher(func(context.Context, string) ([]byte, error) {
		calls.Add(1)
		return pngBytes, nil
	})
	t.Cleanup(func() { setRemoteImageFetcher(nil) })

	pdf, err := gen.Generate(Spec{
		Title:     "气温",
		Brand:     "MaClaw",
		PaperSize: "A4",
		Content:   "说明如下。\n\n![气温曲线](https://cdn.example/chart.png)\n\n图后说明。\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("downloads = %d, want 1", calls.Load())
	}
	if !bytes.Contains(pdf, []byte("/Subtype /Image")) && !bytes.Contains(pdf, []byte("/Subtype/Image")) {
		t.Fatal("the remote image was not embedded")
	}
	text, err := gopdf.ExtractTextFromPage(pdf, firstBodyPage)
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	for _, item := range text {
		page.WriteString(item.Text)
	}
	if strings.Contains(page.String(), "cdn.example") || strings.Contains(page.String(), "图片下载失败") {
		t.Fatalf("image fell back to text: %s", page.String())
	}
	if !strings.Contains(page.String(), "气温曲线") || !strings.Contains(page.String(), "图后说明") {
		t.Fatalf("body: %s", page.String())
	}
}

func TestNormalizeRemoteImageScalesBeforeOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, remoteImageMaxEdge+200, 10))
	img.Set(0, 0, color.RGBA{R: 220, A: 255})
	raw := jpegWithEXIFOrientation(t, img, 6)
	ext, payload, err := normalizeRemoteImage(raw)
	if err != nil || ext != ".jpg" {
		t.Fatalf("ext=%s err=%v", ext, err)
	}
	got, err := jpeg.Decode(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	b := got.Bounds()
	if b.Dx() > remoteImageMaxEdge || b.Dy() > remoteImageMaxEdge || b.Dy() <= b.Dx() {
		t.Fatalf("scaled upright size = %v", b)
	}
}

func TestLocalImageRedrawsSidewaysJPEGAndBMP(t *testing.T) {
	dir := t.TempDir()
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)

	base := image.NewRGBA(image.Rect(0, 0, 8, 4))
	base.Set(0, 0, color.RGBA{R: 200, A: 255})
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, base, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	basePath := filepath.Join(dir, "base.jpg")
	if err := os.WriteFile(basePath, jpg.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	html := markdownToHTMLStyled(scratch, "![b](<"+basePath+">)", false, Style{})
	if src := markdownImgSrc(t, html); src != basePath {
		t.Fatalf("baseline jpeg moved to %s", src)
	}

	side := image.NewRGBA(image.Rect(0, 0, 4, 2))
	side.Set(0, 0, color.RGBA{R: 220, A: 255})
	sidePath := filepath.Join(dir, "side.jpg")
	if err := os.WriteFile(sidePath, jpegWithEXIFOrientation(t, side, 6), 0o644); err != nil {
		t.Fatal(err)
	}
	html = markdownToHTMLStyled(scratch, "![s](<"+sidePath+">)", false, Style{})
	src := markdownImgSrc(t, html)
	if src == sidePath {
		t.Fatal("sideways jpeg was embedded unchanged")
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Dx() != 2 || got.Bounds().Dy() != 4 {
		t.Fatalf("local exif size = %v", got.Bounds())
	}
	again := markdownImgSrc(t, markdownToHTMLStyled(scratch, "![s](<"+sidePath+">)", false, Style{}))
	if again != src {
		t.Fatalf("redrawn twice: %s then %s", src, again)
	}

	var bitmap bytes.Buffer
	if err := bmp.Encode(&bitmap, base); err != nil {
		t.Fatal(err)
	}
	bmpPath := filepath.Join(dir, "fig.bmp")
	if err := os.WriteFile(bmpPath, bitmap.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	html = markdownToHTMLStyled(scratch, "![p](<"+bmpPath+">)", false, Style{})
	src = markdownImgSrc(t, html)
	pngBytes, err := os.ReadFile(src)
	if err != nil || !bytes.HasPrefix(pngBytes, pngSignature) {
		t.Fatalf("bmp src=%s err=%v", src, err)
	}

	junk := filepath.Join(dir, "junk.png")
	if err := os.WriteFile(junk, []byte("not-a-real-image"), 0o644); err != nil {
		t.Fatal(err)
	}
	html = markdownToHTMLStyled(scratch, "![j](<"+junk+">)", false, Style{})
	if strings.Contains(html, "图片未找到") || markdownImgSrc(t, html) != junk {
		t.Fatalf("unreadable file changed: %s", html)
	}
	if markdownImgSrc(t, markdownToHTML("![s](<"+sidePath+">)")) != sidePath {
		t.Fatal("a call outside a render rewrote a local file")
	}
}

func TestDataURLJPEGFollowsTheEmbeddableRules(t *testing.T) {
	base := image.NewRGBA(image.Rect(0, 0, 8, 4))
	base.Set(0, 0, color.RGBA{R: 200, A: 255})
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, base, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	path, ok := scratch.resolve("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpg.Bytes()))
	if !ok {
		t.Fatal("baseline data url was refused")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, jpg.Bytes()) {
		t.Fatalf("baseline data url changed err=%v", err)
	}

	side := image.NewRGBA(image.Rect(0, 0, 4, 2))
	side.Set(0, 0, color.RGBA{R: 220, A: 255})
	raw := jpegWithEXIFOrientation(t, side, 6)
	path, ok = scratch.resolve("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(raw))
	if !ok {
		t.Fatal("exif data url was refused")
	}
	decoded, err := jpeg.Decode(bytes.NewReader(mustReadFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds().Dx() != 2 || decoded.Bounds().Dy() != 4 {
		t.Fatalf("data url exif size = %v", decoded.Bounds())
	}
	again, ok := scratch.resolve("data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(raw))
	if !ok || again != path {
		t.Fatalf("data url decoded twice: %s", again)
	}
}

func TestNormalizeRemoteImageRedrawsAOneBitPNG(t *testing.T) {
	raw := oneBitPNG(t)
	if pngEmbeddableAsIs(raw) {
		t.Fatal("1-bit png was treated as embeddable")
	}
	ext, payload, err := normalizeRemoteImage(raw)
	if err != nil || ext != ".png" || len(payload) < 25 || payload[24] != 8 {
		t.Fatalf("ext=%s err=%v depth=%d", ext, err, payloadDepth(payload))
	}
}

func TestLocalImageTitleAndFileURLResolve(t *testing.T) {
	dir := t.TempDir()
	scratch := newDataURLScratch()
	t.Cleanup(scratch.cleanup)
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "board.jpg")
	if err := os.WriteFile(path, jpg.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	html := markdownToHTMLStyled(scratch, "![b](<"+path+`> "caption")`, false, Style{})
	if src := markdownImgSrc(t, html); src != path {
		t.Fatalf("titled path = %s", src)
	}
	if !strings.ContainsAny(path, " \t") {
		plain := markdownToHTMLStyled(scratch, "![b]("+path+` "caption")`, false, Style{})
		if src := markdownImgSrc(t, plain); src != path {
			t.Fatalf("bare titled path = %s", src)
		}
	}

	spaced := filepath.Join(dir, "my frame.jpg")
	if err := os.WriteFile(spaced, jpg.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(spaced)
	encoded := strings.ReplaceAll(slash, " ", "%20")
	if len(encoded) >= 2 && encoded[1] == ':' {
		encoded = "/" + encoded
	}
	fileURL := "file://localhost" + encoded
	html = markdownToHTMLStyled(scratch, "![f]("+fileURL+")", false, Style{})
	if src := markdownImgSrc(t, html); src != spaced {
		t.Fatalf("file url = %s, want %s", src, spaced)
	}
	dirHTML := markdownToHTML("![d](<" + dir + ">)")
	if strings.Contains(dirHTML, "<img ") || !strings.Contains(dirHTML, "图片未找到") {
		t.Fatalf("directory was embedded: %s", dirHTML)
	}
}

func oneBitPNG(t *testing.T) []byte {
	t.Helper()
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], 8)
	binary.BigEndian.PutUint32(ihdr[4:8], 1)
	ihdr[8] = 1
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := zw.Write([]byte{0, 0xff}); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	buf.Write(pngChunk("IHDR", ihdr))
	buf.Write(pngChunk("IDAT", z.Bytes()))
	buf.Write(pngChunk("IEND", nil))
	return buf.Bytes()
}

func pngChunk(typ string, data []byte) []byte {
	body := append([]byte(typ), data...)
	out := make([]byte, 4+len(body)+4)
	binary.BigEndian.PutUint32(out[:4], uint32(len(data)))
	copy(out[4:], body)
	binary.BigEndian.PutUint32(out[4+len(body):], crc32.ChecksumIEEE(body))
	return out
}

func payloadDepth(payload []byte) byte {
	if len(payload) < 25 {
		return 0
	}
	return payload[24]
}

func payloadType(payload []byte) byte {
	if len(payload) < 26 {
		return 0
	}
	return payload[25]
}

func markdownImgSrc(t *testing.T, html string) string {
	t.Helper()
	const key = `src="`
	i := strings.Index(html, key)
	if i < 0 {
		t.Fatalf("no img src in %s", html)
	}
	rest := html[i+len(key):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		t.Fatalf("unclosed src in %s", html)
	}
	return rest[:j]
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
