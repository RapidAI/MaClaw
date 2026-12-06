package docgen

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	stddraw "image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	xdraw "golang.org/x/image/draw"

	"github.com/RapidAI/CodeClaw/corelib/websearch"
)

// Remote figures arrive as ordinary Markdown image lines. A public http(s)
// URL is downloaded once per render into the same scratch directory as a
// data-URL image, then embedded by the path the renderer already understands.
// Private, link-local, and credentialed URLs are refused before any dial.

const (
	remoteImageMaxBytes = 8 << 20
	remoteImageMaxCount = 16
	remoteImageTimeout  = 20 * time.Second
	// remoteImageMaxEdge is the longest side stored for the PDF. The column
	// is at most 480pt, so 2000px is already sharper than the page. Larger
	// photos are scaled once here: pagination measures the same file many
	// times, and embedding the original would repeat that cost.
	remoteImageMaxEdge = 2000
	// remoteImageFetchParallel is how many public figures download at once
	// before pagination. More than that just queues behind the same hosts.
	remoteImageFetchParallel = 4
	// remoteImageUserAgent is a desktop Chrome string. Image CDNs refuse a
	// product token such as MaClawPDF, and a rotating agent would make a
	// retry look like a different browser. This matches the first entry of
	// websearch's list and stays fixed on purpose.
	remoteImageUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// remoteFlight is one in-progress download. Callers that arrive while it
// runs wait on done and share the result. path is written before done is
// closed.
type remoteFlight struct {
	done chan struct{}
	path string
	ok   bool
}

// remotePublicClient is one SSRF-guarded client for every remote figure.
// A fresh client per image leaves its idle transport alive until GC.
var (
	remotePublicClientOnce sync.Once
	remotePublicClient     *http.Client
)

// remoteImageFn replaces the public downloader in tests. Production leaves it
// nil. The hook returns the response body; format checks still run.
var (
	remoteImageMu sync.RWMutex
	remoteImageFn func(ctx context.Context, rawURL string) ([]byte, error)
)

func setRemoteImageFetcher(fn func(ctx context.Context, rawURL string) ([]byte, error)) {
	remoteImageMu.Lock()
	remoteImageFn = fn
	remoteImageMu.Unlock()
}

// markdownImageTarget is the destination inside a Markdown image, with the
// angle brackets and the trailing "title" removed. Spaces inside <...> stay:
// they belong to the address, unlike the title that follows an unbracketed one.
func markdownImageTarget(raw string) string {
	path := strings.TrimSpace(raw)
	if len(path) >= 2 && path[0] == '<' {
		if end := strings.Index(path, ">"); end > 1 {
			return strings.TrimSpace(path[1:end])
		}
	}
	if i := strings.IndexAny(path, " \t"); i > 0 {
		path = path[:i]
	}
	return path
}

// remoteImageDestination is the URL inside a Markdown image target. A
// protocol-relative URL is fetched as https.
func remoteImageDestination(raw string) string {
	return normalizeRemoteImageURL(markdownImageTarget(raw))
}

// filesystemImagePath turns a file URL or a slash path into a local path.
// file://localhost/C:/a%20b.jpg and file:///C:/a%20b.jpg both name C:\a b.jpg.
func filesystemImagePath(path string) string {
	if strings.HasPrefix(strings.ToLower(path), "file://") {
		if u, err := url.Parse(path); err == nil && strings.EqualFold(u.Scheme, "file") {
			p := u.Path
			if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = p[1:]
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return `\\` + u.Host + filepath.FromSlash(p)
			}
			return filepath.FromSlash(p)
		}
	}
	return filepath.FromSlash(path)
}

func normalizeRemoteImageURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}

// resolveRemote downloads one public image and returns the file to embed.
// A failed URL is remembered so pagination does not download it again.
// Callers that ask for the same URL together share one download.
func (s *dataURLScratch) resolveRemote(raw string) (path string, ok bool) {
	if s == nil {
		return "", false
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || !isRemoteURL(raw) {
		return "", false
	}
	sum := sha256.Sum256([]byte(raw))
	memoKey := hex.EncodeToString(sum[:])
	// Read the test hook before taking s.mu. fetchRemoteImage takes the
	// same mutex later, and it must not be held in the other order.
	hooked := remoteImageHooked()

	s.mu.Lock()
	if s.remoteMemo == nil {
		s.remoteMemo = make(map[string]string)
	}
	if cached, found := s.remoteMemo[memoKey]; found {
		if cached == "" {
			s.mu.Unlock()
			return "", false
		}
		if info, err := os.Stat(cached); err == nil && !info.IsDir() {
			s.mu.Unlock()
			return cached, true
		}
		delete(s.remoteMemo, memoKey)
	}
	if flight, waiting := s.remoteFlight[memoKey]; waiting {
		s.mu.Unlock()
		<-flight.done
		return flight.path, flight.ok
	}
	// A URL that fails the public-host check never dials, so it does not
	// spend one of the 16 slots. A name that only fails once DNS runs still
	// does: that dial is a real attempt. The test hook skips this check so
	// fixtures can use reserved example hosts.
	if !hooked {
		if _, err := websearch.ValidatePublicHTTPURL(raw); err != nil {
			s.remoteMemo[memoKey] = ""
			s.mu.Unlock()
			log.Printf("[DocGen] 远程图片已拒绝 %s: %s", remoteImageHost(raw), remoteImageReason(err))
			return "", false
		}
	}
	if s.remoteAttempts >= remoteImageMaxCount {
		s.remoteMemo[memoKey] = ""
		s.mu.Unlock()
		log.Printf("[DocGen] 远程图片超过单次 %d 张上限，跳过 %s", remoteImageMaxCount, remoteImageHost(raw))
		return "", false
	}
	s.remoteAttempts++
	flight := &remoteFlight{done: make(chan struct{})}
	if s.remoteFlight == nil {
		s.remoteFlight = make(map[string]*remoteFlight)
	}
	s.remoteFlight[memoKey] = flight
	s.mu.Unlock()

	// Close the flight on the way out, including a panic or a Goexit from
	// the test hook. A waiter blocked on done would otherwise hang for the
	// rest of the render.
	finished := false
	defer func() {
		rec := recover()
		if !finished {
			s.rememberRemote(memoKey, "")
			flight.path, flight.ok = "", false
			close(flight.done)
			s.dropRemoteFlight(memoKey)
		}
		if rec != nil {
			panic(rec)
		}
	}()

	path, ok = s.downloadRemote(memoKey, raw)
	flight.path, flight.ok = path, ok
	close(flight.done)
	finished = true
	s.dropRemoteFlight(memoKey)
	return path, ok
}

func (s *dataURLScratch) downloadRemote(memoKey, raw string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), remoteImageTimeout)
	defer cancel()
	payload, ext, err := fetchRemoteImage(ctx, raw)
	if err != nil {
		log.Printf("[DocGen] 远程图片下载失败 %s: %s", remoteImageHost(raw), remoteImageReason(err))
		s.rememberRemote(memoKey, "")
		return "", false
	}
	dir, err := s.dirFor()
	if err != nil || dir == "" {
		s.rememberRemote(memoKey, "")
		return "", false
	}
	path := filepath.Join(dir, "u"+memoKey+ext)
	if err := os.WriteFile(path, payload, 0o600); err != nil {
		log.Printf("[DocGen] 远程图片写入失败 %s: %s", remoteImageHost(raw), remoteImageReason(err))
		s.rememberRemote(memoKey, "")
		return "", false
	}
	s.rememberRemote(memoKey, path)
	return path, true
}

func remoteImageHooked() bool {
	remoteImageMu.RLock()
	defer remoteImageMu.RUnlock()
	return remoteImageFn != nil
}

func (s *dataURLScratch) rememberRemote(key, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.remoteMemo == nil {
		s.remoteMemo = make(map[string]string)
	}
	s.remoteMemo[key] = path
}

func (s *dataURLScratch) dropRemoteFlight(key string) {
	s.mu.Lock()
	delete(s.remoteFlight, key)
	s.mu.Unlock()
}

func fetchRemoteImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	remoteImageMu.RLock()
	fn := remoteImageFn
	remoteImageMu.RUnlock()
	var (
		data []byte
		err  error
	)
	if fn != nil {
		data, err = fn(ctx, rawURL)
	} else {
		data, err = fetchPublicRemoteImage(ctx, rawURL)
	}
	if err != nil {
		return nil, "", err
	}
	ext, payload, err := normalizeRemoteImage(data)
	if err != nil {
		return nil, "", err
	}
	return payload, ext, nil
}

func fetchPublicRemoteImage(ctx context.Context, rawURL string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	u, err := websearch.ValidatePublicHTTPURL(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", remoteImageUserAgent)
	// No */*. A wildcard lets a CDN negotiate AVIF, which this renderer
	// cannot embed, and the figure then fails after the download.
	req.Header.Set("Accept", "image/png,image/apng,image/jpeg,image/gif,image/webp,image/bmp")
	// Same-origin Referer satisfies hosts that refuse a request with none.
	// It is the image's own origin, so the document address is not sent.
	req.Header.Set("Referer", u.Scheme+"://"+u.Host+"/")
	resp, err := publicRemoteImageClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Drop a short error page so the shared connection can be reused.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// Unknown length is -1 and is enforced while reading. A declared size
	// past the cap is refused before the body is pulled onto the machine.
	if resp.ContentLength > remoteImageMaxBytes {
		return nil, fmt.Errorf("image exceeds %d bytes", remoteImageMaxBytes)
	}
	if !remoteImageMediaAllowed(resp.Header.Get("Content-Type")) {
		// A short error page can be discarded so the shared connection is
		// reusable. An oversized body is not: closing it is the point.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		return nil, fmt.Errorf("not an image (%s)", resp.Header.Get("Content-Type"))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteImageMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > remoteImageMaxBytes {
		return nil, fmt.Errorf("image exceeds %d bytes", remoteImageMaxBytes)
	}
	return data, nil
}

func publicRemoteImageClient() *http.Client {
	remotePublicClientOnce.Do(func() {
		client := websearch.NewPublicHTTPClient(remoteImageTimeout)
		// Several figures often share one CDN. The public client's default
		// keeps two idle connections per host, so the rest of a parallel
		// batch would be closed and dialed again on the next render pass.
		if transport, ok := client.Transport.(*http.Transport); ok && transport.MaxIdleConnsPerHost < remoteImageFetchParallel {
			transport.MaxIdleConnsPerHost = remoteImageFetchParallel
		}
		remotePublicClient = client
	})
	return remotePublicClient
}

// remoteImageDecodeMu keeps one re-encode in flight. A download is a few
// megabytes; decoding it is the whole bitmap, and four of those at once
// are hundreds of megabytes. The fast path never takes this lock.
var remoteImageDecodeMu sync.Mutex

// remoteImageMediaAllowed reports whether a response Content-Type is worth
// reading. An empty type is sniffed from the bytes. SVG and HTML are refused
// before the body is buffered: GoPDF would drop them and the page would show
// a caption with no picture.
func remoteImageMediaAllowed(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	if err != nil || media == "" {
		return true
	}
	switch strings.ToLower(media) {
	case "image/png", "image/x-png", "image/apng", "image/jpeg", "image/jpg", "image/pjpeg", "image/x-jpeg",
		"image/gif", "image/webp", "image/bmp", "image/x-ms-bmp",
		"application/octet-stream", "binary/octet-stream":
		return true
	default:
		return false
	}
}

// normalizeRemoteImage returns bytes GoPDF can embed. Downloaded figures,
// data URLs, and local files all pass through here.
//
// PNG and baseline JPEG that already fit the page are kept as-is. GIF, WebP,
// and BMP are redrawn as PNG, because GoPDF only embeds PNG and JPEG directly
// and silently skips a GIF or WebP it cannot decode. Interlaced and 16-bit
// PNGs, and progressive or truncated JPEGs, are redrawn for the same reason:
// GoPDF would place the caption and drop the picture. A picture larger than
// remoteImageMaxEdge is scaled down once so later pagination passes do not
// re-decode it.
func normalizeRemoteImage(data []byte) (string, []byte, error) {
	if len(data) == 0 || len(data) > remoteImageMaxBytes {
		return "", nil, fmt.Errorf("empty or oversized image")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return "", nil, fmt.Errorf("not an image")
	}
	if int64(cfg.Width)*int64(cfg.Height) > maxReencodePixels {
		return "", nil, fmt.Errorf("image too large (%dx%d)", cfg.Width, cfg.Height)
	}
	edge := cfg.Width
	if cfg.Height > edge {
		edge = cfg.Height
	}
	orient := 1
	switch format {
	case "png":
		if edge <= remoteImageMaxEdge && pngEmbeddableAsIs(data) {
			return ".png", data, nil
		}
	case "jpeg":
		// CMYK is left out of the fast path: a JPEG CMYK frame is inverted
		// relative to PDF DeviceCMYK, so copying it paints the wrong colors.
		// An EXIF orientation other than 1 is stored sideways; redrawing
		// turns the pixels and drops the tag.
		orient = jpegEXIFOrientation(data)
		if edge <= remoteImageMaxEdge && jpegColorEmbeddable(cfg.ColorModel) && jpegEmbeddableAsIs(data) && orient <= 1 {
			return ".jpg", data, nil
		}
	case "gif", "webp", "bmp":
	default:
		return "", nil, fmt.Errorf("unsupported image format %s", format)
	}
	remoteImageDecodeMu.Lock()
	defer remoteImageDecodeMu.Unlock()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil || img == nil {
		return "", nil, fmt.Errorf("not an image")
	}
	// Scale before turning. A phone photo is often 12 megapixels with an
	// EXIF rotation, and turning that frame first allocates the full
	// bitmap. The scale is uniform, so the upright result matches.
	img = scaleRemoteImage(img)
	if orient > 1 {
		img = applyEXIFOrientation(img, orient)
	}
	if format == "jpeg" && imageOpaque(img) {
		return encodeRemoteJPEG(img)
	}
	return encodeRemotePNG(img)
}

// pngEmbeddableAsIs reports whether GoPDF can place this PNG without
// converting it. A torn file, a depth other than 8, an alpha color type,
// a non-zero compression or filter method, or interlacing makes
// InsertHTMLBox drop the picture or paint the wrong colors.
// pngPayloadIntact has already required a 13-byte IHDR, so these offsets
// are the IHDR fields.
func pngEmbeddableAsIs(data []byte) bool {
	if !pngPayloadIntact(data) || len(data) < 29 {
		return false
	}
	// signature 8 + length 4 + type 4 + width 4 + height 4, then
	// bit depth, color type, compression, filter, interlace.
	// Gray and RGB (0, 2) at 8 bits go through the PDF predictor. Alpha
	// color types 4 and 6 are split with one shared filter byte, which
	// paints the wrong colors. An indexed tRNS chunk is a per-entry alpha,
	// and the renderer keeps only the first fully clear index, so the rest
	// of a palette-quantized picture paints as solid color.
	switch data[25] {
	case 0, 2:
	case 3:
		if pngHasChunk(data, "tRNS") {
			return false
		}
	default:
		return false
	}
	if data[24] != 8 || data[26] != 0 || data[27] != 0 || data[28] != 0 {
		return false
	}
	return true
}

func jpegColorEmbeddable(model color.Model) bool {
	switch model {
	case color.YCbCrModel, color.GrayModel:
		return true
	default:
		return false
	}
}

// jpegEXIFOrientation reads the orientation tag from the first Exif APP1
// segment. 1 means the stored pixels are already upright. 0 means the file
// has no usable tag, which is treated the same as upright.
func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return 1
	}
	i := 2
	for i+4 < len(data) {
		if data[i] != 0xff {
			return 1
		}
		i++
		for i < len(data) && data[i] == 0xff {
			i++
		}
		if i >= len(data) {
			return 1
		}
		marker := data[i]
		i++
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
			if marker == 0xda || marker == 0xd9 {
				return 1
			}
			continue
		}
		if i+2 > len(data) {
			return 1
		}
		seglen := int(data[i])<<8 | int(data[i+1])
		if seglen < 2 || i+seglen > len(data) {
			return 1
		}
		if marker == 0xe1 {
			if o := exifOrientation(data[i+2 : i+seglen]); o >= 1 && o <= 8 {
				return o
			}
		}
		if marker == 0xda {
			return 1
		}
		i += seglen
	}
	return 1
}

func exifOrientation(seg []byte) int {
	if len(seg) < 8 || !bytes.HasPrefix(seg, []byte("Exif\x00\x00")) {
		return 0
	}
	tiff := seg[6:]
	if len(tiff) < 8 {
		return 0
	}
	little := false
	switch string(tiff[:2]) {
	case "II":
		little = true
	case "MM":
	default:
		return 0
	}
	u16 := func(b []byte) int {
		if len(b) < 2 {
			return 0
		}
		if little {
			return int(b[0]) | int(b[1])<<8
		}
		return int(b[0])<<8 | int(b[1])
	}
	u32 := func(b []byte) int {
		if len(b) < 4 {
			return 0
		}
		if little {
			return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24
		}
		return int(b[0])<<24 | int(b[1])<<16 | int(b[2])<<8 | int(b[3])
	}
	if u16(tiff[2:4]) != 42 {
		return 0
	}
	off := u32(tiff[4:8])
	if off < 0 || off+2 > len(tiff) {
		return 0
	}
	count := u16(tiff[off : off+2])
	off += 2
	for n := 0; n < count; n++ {
		if off+12 > len(tiff) {
			return 0
		}
		entry := tiff[off : off+12]
		off += 12
		if u16(entry[0:2]) != 0x0112 {
			continue
		}
		if u16(entry[2:4]) != 3 || u32(entry[4:8]) != 1 {
			return 0
		}
		return u16(entry[8:10])
	}
	return 0
}

// applyEXIFOrientation turns stored JPEG pixels into the upright image the
// orientation tag describes. The redrawn file does not keep the tag.
func applyEXIFOrientation(img image.Image, orientation int) image.Image {
	if img == nil || orientation < 2 || orientation > 8 {
		return img
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 1 || height < 1 {
		return img
	}
	src, ok := img.(*image.NRGBA)
	if !ok || src.Bounds().Min != (image.Point{}) || src.Stride != width*4 {
		buf := image.NewNRGBA(image.Rect(0, 0, width, height))
		stddraw.Draw(buf, buf.Bounds(), img, bounds.Min, stddraw.Src)
		src = buf
	}
	dstW, dstH := width, height
	if orientation >= 5 {
		dstW, dstH = height, width
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	sp, dp := src.Pix, dst.Pix
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = width-1-x, y
			case 3:
				dx, dy = width-1-x, height-1-y
			case 4:
				dx, dy = x, height-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = height-1-y, x
			case 7:
				dx, dy = height-1-y, width-1-x
			default: // 8, rotate 270 CW
				dx, dy = y, width-1-x
			}
			si := (y*width + x) * 4
			di := (dy*dstW + dx) * 4
			dp[di], dp[di+1], dp[di+2], dp[di+3] = sp[si], sp[si+1], sp[si+2], sp[si+3]
		}
	}
	return dst
}

// jpegEmbeddableAsIs reports whether GoPDF can copy this JPEG into the PDF.
// The DCTDecode stream has to be a complete baseline frame. Progressive,
// arithmetic, and truncated files are redrawn; copied as-is they leave a
// blank where the picture should be.
func jpegEmbeddableAsIs(data []byte) bool {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 || !jpegHasEOI(data) {
		return false
	}
	sawBaseline := false
	i := 2
	for i+1 < len(data) {
		if data[i] != 0xff {
			return false
		}
		i++
		for i < len(data) && data[i] == 0xff {
			i++
		}
		if i >= len(data) {
			return false
		}
		marker := data[i]
		i++
		// TEM, RST0–RST7, SOI, and EOI carry no length.
		if marker == 0x01 || (marker >= 0xd0 && marker <= 0xd9) {
			if marker == 0xd9 {
				return sawBaseline
			}
			continue
		}
		if i+2 > len(data) {
			return false
		}
		seglen := int(data[i])<<8 | int(data[i+1])
		if seglen < 2 || i+seglen > len(data) {
			return false
		}
		switch marker {
		case 0xc0: // baseline DCT
			sawBaseline = true
		case 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf:
			// Extended, progressive, lossless, or arithmetic coding.
			return false
		case 0xda: // start of scan; the frame type is already known
			return sawBaseline
		}
		i += seglen
	}
	return false
}

func jpegHasEOI(data []byte) bool {
	end := len(data)
	for end > 0 {
		switch data[end-1] {
		case 0, '\n', '\r', ' ', '\t':
			end--
			continue
		}
		break
	}
	return end >= 2 && data[end-2] == 0xff && data[end-1] == 0xd9
}

func scaleRemoteImage(img image.Image) image.Image {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	edge := width
	if height > edge {
		edge = height
	}
	if edge <= remoteImageMaxEdge || edge < 1 {
		return img
	}
	scale := float64(remoteImageMaxEdge) / float64(edge)
	nw := int(float64(width)*scale + 0.5)
	nh := int(float64(height)*scale + 0.5)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, bounds, xdraw.Src, nil)
	return dst
}

func encodeRemotePNG(img image.Image) (string, []byte, error) {
	// A paletted GIF encodes as a 1-bit PNG, and an alpha PNG stays a color
	// type this PDF renderer paints wrong. Opaque 8-bit gray and RGB already
	// encode as a form it can place, so those skip the extra frame.
	if !pngEncodesEmbeddable(img) {
		img = flattenForPDF(img)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", nil, err
	}
	return ".png", buf.Bytes(), nil
}

// pngEncodesEmbeddable reports whether png.Encode will write 8-bit gray or
// RGB for img. The encoder picks a paletted bit depth before the color model,
// and 16-bit models become a depth GoPDF drops, so only these three qualify.
func pngEncodesEmbeddable(img image.Image) bool {
	if img == nil || !imageOpaque(img) {
		return false
	}
	switch img.(type) {
	case *image.Gray, *image.RGBA, *image.NRGBA:
		return true
	default:
		return false
	}
}

func flattenForPDF(img image.Image) *image.NRGBA {
	bounds := img.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	stddraw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, stddraw.Src)
	stddraw.Draw(dst, dst.Bounds(), img, bounds.Min, stddraw.Over)
	return dst
}

func encodeRemoteJPEG(img image.Image) (string, []byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return "", nil, err
	}
	return ".jpg", buf.Bytes(), nil
}

func imageOpaque(img image.Image) bool {
	if opaque, ok := img.(interface{ Opaque() bool }); ok {
		return opaque.Opaque()
	}
	return true
}

// trimShownImageTarget keeps a failed address from becoming a page-long line.
// The query, the fragment, and any userinfo are dropped first: a signed URL
// or a credential would otherwise be printed into a PDF that gets shared.
func trimShownImageTarget(raw string) string {
	const maxRunes = 180
	shown := stripRemoteImageSecrets(raw)
	if utf8.RuneCountInString(shown) <= maxRunes {
		return shown
	}
	runes := []rune(shown)
	return string(runes[:maxRunes]) + "…"
}

func stripRemoteImageSecrets(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	return u.String()
}

func remoteImageHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "unknown"
	}
	return u.Host
}

// remoteImageReason is the part of a download error that is safe to log.
// net/http reports `Get "https://host/path?sig=…": reason`, and the quoted
// URL is the signed address we just refused to put on the page.
func remoteImageReason(err error) string {
	if err == nil {
		return ""
	}
	// net/http wraps the failure as url.Error, whose Error() text starts
	// with the full request URL. Peel those wrappers so a signed address
	// stays out of the log. A hand-built message with the same shape is
	// cut the same way.
	for {
		var urlErr *url.Error
		if !errors.As(err, &urlErr) || urlErr.Err == nil {
			break
		}
		err = urlErr.Err
	}
	msg := err.Error()
	if i := strings.Index(msg, `": `); i >= 0 && i+3 <= len(msg) {
		msg = msg[i+3:]
	}
	return msg
}

// prefetchRemoteImages downloads the public figures in content before the
// pager measures it. Each measurement would otherwise meet the pictures one
// at a time. Fenced lines are examples, not figures, so they are skipped.
func prefetchRemoteImages(content string, scratch *dataURLScratch) {
	if scratch == nil || content == "" {
		return
	}
	urls := remoteImageTargets(content)
	if len(urls) == 0 {
		return
	}
	sem := make(chan struct{}, remoteImageFetchParallel)
	var wg sync.WaitGroup
	for _, raw := range urls {
		wg.Add(1)
		sem <- struct{}{}
		go func(raw string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[DocGen] 远程图片预取中断 %s: %v", remoteImageHost(raw), rec)
				}
			}()
			scratch.resolveRemote(raw)
		}(raw)
	}
	wg.Wait()
}

// remoteImagePrefetchCap bounds how many distinct addresses are fetched
// ahead of pagination. The download budget is 16; the extra room is for
// addresses refused before a dial, which do not spend that budget.
const remoteImagePrefetchCap = remoteImageMaxCount * 4

func remoteImageTargets(content string) []string {
	lines := strings.Split(content, "\n")
	var urls []string
	seen := make(map[string]struct{})
	fence := ""
	for i := 0; i < len(lines); i++ {
		if fence != "" {
			if isClosingFence(lines[i], fence) {
				fence = ""
			}
			continue
		}
		// Same order as the renderer: a display-math span owns its lines,
		// and a ``` inside it is not a code fence.
		if end, ok := MarkdownDisplayMathSpan(lines, i); ok {
			i = end
			continue
		}
		if marker, ok := markdownFenceMarker(strings.TrimSpace(lines[i])); ok {
			fence = marker
			continue
		}
		trim := strings.TrimSpace(lines[i])
		matches := markdownImageRe.FindStringSubmatch(trim)
		if len(matches) != 3 {
			continue
		}
		dest := remoteImageDestination(matches[2])
		if !isRemoteURL(dest) {
			continue
		}
		if _, ok := seen[dest]; ok {
			continue
		}
		seen[dest] = struct{}{}
		urls = append(urls, dest)
		if len(urls) >= remoteImagePrefetchCap {
			break
		}
	}
	return urls
}
