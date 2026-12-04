package browser

import (
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestPNG(t *testing.T, path string, transparent bool) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if transparent && x < 4 {
				img.Set(x, y, color.RGBA{255, 0, 0, 0})
			} else {
				img.Set(x, y, color.RGBA{10, 20, 200, 255})
			}
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

func TestValidatePublishImageFilesAcceptsGoodPNG(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ok.png")
	writeTestPNG(t, p, false)
	if err := validatePublishImageFiles([]string{p}, false); err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestValidatePublishImageFilesNamesTruncatedPNG(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cut.png")
	writeTestPNG(t, p, false)
	data, _ := os.ReadFile(p)
	if err := os.WriteFile(p, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	err := validatePublishImageFiles([]string{p}, false)
	if err == nil || !strings.Contains(err.Error(), "picture file 1") || !strings.Contains(err.Error(), "corrupt or incomplete") {
		t.Fatalf("err=%v", err)
	}
}

func TestValidatePublishImageFilesMissingAndEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := validatePublishImageFiles([]string{filepath.Join(dir, "gone.png")}, false); err == nil || !strings.Contains(err.Error(), "cannot be read") {
		t.Fatalf("missing err=%v", err)
	}
	empty := filepath.Join(dir, "empty.jpg")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validatePublishImageFiles([]string{empty}, false); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty err=%v", err)
	}
}

func TestValidatePublishImageFilesSkipsUnknownExtensions(t *testing.T) {
	// svg/webp are not Go-decodable here; garbage in them must not be
	// refused by this check (the browser converts or the site takes them).
	p := filepath.Join(t.TempDir(), "x.svg")
	if err := os.WriteFile(p, []byte("not even xml"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validatePublishImageFiles([]string{p}, false); err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestRunPublishRefusesCorruptPictureBeforeAnyBrowserStep(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cut.png")
	writeTestPNG(t, p, false)
	data, _ := os.ReadFile(p)
	if err := os.WriteFile(p, data[:len(data)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	rep, err := RunPublish(nil, PublishSpec{
		Files: []string{p},
		Title: "一个正常的标题",
		Body:  "正文\n\n[[img:1]]\n",
	})
	if err == nil || rep.State != PublishNotSubmitted || rep.Stuck != "spec" {
		t.Fatalf("err=%v rep=%+v", err, rep)
	}
	if !strings.Contains(err.Error(), "corrupt or incomplete") || !strings.Contains(err.Error(), "nothing was filled or posted") {
		t.Fatalf("err=%v", err)
	}
}

func TestReencodePublishJPEGFlattensAlphaOnWhite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "alpha.png")
	writeTestPNG(t, p, true)
	out, err := reencodePublishJPEG(p)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !strings.HasSuffix(out, ".reenc.jpg") {
		t.Fatalf("out=%s", out)
	}
	img, err := decodePublishImage(out)
	if err != nil {
		t.Fatalf("reencoded file does not decode: %v", err)
	}
	// The transparent red half must be white-ish, not red-on-black.
	r, g, b, _ := img.At(1, 4).RGBA()
	if r>>8 < 200 || g>>8 < 200 || b>>8 < 200 {
		t.Fatalf("transparent pixel not flattened on white: r=%x g=%x b=%x", r>>8, g>>8, b>>8)
	}
	// The opaque blue half stays blue.
	_, _, b2, _ := img.At(6, 4).RGBA()
	if b2>>8 < 120 {
		t.Fatalf("opaque pixel lost: b=%x", b2>>8)
	}
}

func TestReencodePublishJPEGRefusesGIFAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	gif := filepath.Join(dir, "a.gif")
	if err := os.WriteFile(gif, []byte("GIF89a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reencodePublishJPEG(gif); err == nil || !strings.Contains(err.Error(), "gif") {
		t.Fatalf("gif err=%v", err)
	}
	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not a png at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reencodePublishJPEG(bad); err == nil {
		t.Fatalf("corrupt file re-encoded without error")
	}
}

func writeTestGIF(t *testing.T, path string, frames int) []byte {
	t.Helper()
	img := &gif.GIF{}
	for i := 0; i < frames; i++ {
		frame := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{
			color.RGBA{0, 0, 0, 255}, color.RGBA{255, byte(40 * i), 0, 255},
		})
		for x := 0; x < 8; x++ {
			frame.SetColorIndex(x, 4, 1)
		}
		img.Image = append(img.Image, frame)
		img.Delay = append(img.Delay, 5)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := gif.EncodeAll(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestValidatePublishImageFilesAcceptsMultiFrameGIF(t *testing.T) {
	p := filepath.Join(t.TempDir(), "anim.gif")
	writeTestGIF(t, p, 3)
	if err := validatePublishImageFiles([]string{p}, false); err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestValidatePublishImageFilesNamesTruncatedMultiFrameGIF(t *testing.T) {
	// image.Decode reads only the first frame, so a file cut between
	// frames passes a naive decode yet the animation is broken.
	p := filepath.Join(t.TempDir(), "cut.gif")
	data := writeTestGIF(t, p, 3)
	if err := os.WriteFile(p, data[:len(data)-2], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validatePublishImageFiles([]string{p}, false); err == nil || !strings.Contains(err.Error(), "corrupt or incomplete") {
		t.Fatalf("err=%v", err)
	}
}

func TestReencodePublishJPEGNeverCollidesAcrossSources(t *testing.T) {
	// a.png and a.jpg in one folder share the basename; the re-encoded
	// outputs must stay distinct or one retry would upload the other's
	// picture.
	dir := t.TempDir()
	png1 := filepath.Join(dir, "a.png")
	writeTestPNG(t, png1, false)
	writeTestPNG(t, filepath.Join(dir, "a.jpg.png"), false) // sibling content
	jpg1 := filepath.Join(dir, "a.jpg")
	writeTestPNG(t, jpg1, false) // content type is irrelevant to the naming
	out1, err := reencodePublishJPEG(png1)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := reencodePublishJPEG(jpg1)
	if err != nil {
		t.Fatal(err)
	}
	if out1 == out2 {
		t.Fatalf("colliding re-encode outputs: %s", out1)
	}
}

// On a remote/container desktop the files are bytes of the browser's own
// filesystem: host-side validation must not even look at them, or every
// real file is refused (bot_09cb98669853b948 2026-12-05: files existed in
// the container's shared volumes while the host paths did not, and every
// publish died here).
func TestValidatePublishImageFilesSkipsRemoteFiles(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "container-only.png")
	if err := validatePublishImageFiles([]string{missing}, true); err != nil {
		t.Fatalf("remote files must not be host-validated: %v", err)
	}
}
