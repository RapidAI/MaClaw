package browser

// Picture files are host bytes the browser reads through the picker. A
// truncated download passes a header check (file(1), image size probes)
// yet the site's server-side processing never finishes with it: the
// upload neither fails nor links, and the run burns the whole per-picture
// wait (bot_a6fdb830497769d3 2026-12-04: main_qual_img.png cut at exactly
// 307200 bytes, two publish calls died on picture 5 of 6 after 3m8s and
// 5m26s). Decoding the pixels here costs milliseconds and names the bad
// file before anything is filled; a valid-but-stalled picture is retried
// as a freshly encoded JPEG instead of the same bytes again.

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

// publishImageDecodableExt: extensions Go decodes completely, so a
// truncated/corrupt file is caught here instead of inside the site's
// upload pipeline. svg/webp/bmp and friends pass through unchecked —
// refusing them would break working runs.
func publishImageDecodableExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}

// decodePublishImage fully decodes one picture file (pixels, not just the
// header). gif is the exception: image.Decode reads only the first frame,
// so a file cut between frames would pass — here every frame must decode.
func decodePublishImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if strings.EqualFold(filepath.Ext(path), ".gif") {
		all, err := gif.DecodeAll(f)
		if err != nil {
			return nil, err
		}
		if len(all.Image) == 0 {
			return nil, fmt.Errorf("no frames")
		}
		return all.Image[0], nil
	}
	img, _, err := image.Decode(f)
	return img, err
}

// validatePublishImageFiles decodes every decodable picture file before
// the publish starts. A file that does not decode is named so the caller
// can re-download or fix it instead of discovering it minutes into the
// upload.
func validatePublishImageFiles(files []string, remote bool) error {
	if remote {
		// The files live in the browser's own filesystem; a host stat would
		// look at the wrong machine and refuse every real file. Existence
		// is the desktop probe's job (it checks inside the container), and
		// a corrupt file surfaces at the upload's stall/failure detection.
		return nil
	}
	for i, path := range files {
		if !publishImageDecodableExt(path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("picture file %d (%s) cannot be read: %v — the file is missing or unreadable; verify the path exists (ls it) and regenerate or re-download the picture first — do not retry publishing until the file is actually there", i+1, path, err)
		}
		if info.Size() == 0 {
			return fmt.Errorf("picture file %d (%s) is empty", i+1, path)
		}
		if _, err := decodePublishImage(path); err != nil {
			return fmt.Errorf("picture file %d (%s) does not decode (%v) — it is corrupt or incomplete; re-download or fix it before publishing", i+1, path, err)
		}
	}
	return nil
}

// reencodePublishJPEG decodes the picture and writes it as a fresh JPEG
// (transparent pixels flattened on white). It answers the stalled-upload
// retry: when a picture produces no link and no upload failure, either the
// bytes are bad or the site's processing chokes on that exact encoding —
// pasting the same bytes again cannot help, different bytes can. The new
// file sits next to the original so the browser reads it with the same
// permissions. gif is refused: flattening an animation into one still
// frame throws away the picture's point.
func reencodePublishJPEG(path string) (string, error) {
	if strings.EqualFold(filepath.Ext(path), ".gif") {
		return "", fmt.Errorf("gif is not flattened to jpeg")
	}
	img, err := decodePublishImage(path)
	if err != nil {
		return "", err
	}
	b := img.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	// White background first: jpeg drops alpha, and transparent pixels
	// would otherwise composite onto black noise.
	draw.Draw(rgba, rgba.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Over)
	// Append, not replace: distinct sources must never share one output
	// (a.png and a.jpg in the same folder would otherwise both land on
	// a.reenc.jpg and the second retry would upload the first picture).
	out := path + ".reenc.jpg"
	f, err := os.Create(out)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := jpeg.Encode(f, rgba, &jpeg.Options{Quality: 92}); err != nil {
		return "", err
	}
	return out, nil
}
