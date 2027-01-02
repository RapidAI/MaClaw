package rdpd

import (
	"bytes"
	"encoding/base64"
	"hash/fnv"
	"image"
	"image/jpeg"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

// DefaultTileSize is the edge length in pixels for incremental screen diff tiles.
const DefaultTileSize = 128

// TilePatch is one changed screen rectangle encoded as compact JPEG.
type TilePatch struct {
	X       int    `json:"x"`
	Y       int    `json:"y"`
	W       int    `json:"w"`
	H       int    `json:"h"`
	MIME    string `json:"mime"`
	DataB64 string `json:"data_b64"`
}

// TileFrame is the incremental response for dirty-tile streaming.
type TileFrame struct {
	Seq       uint64         `json:"seq"`
	Width     int            `json:"width"`
	Height    int            `json:"height"`
	TileSize  int            `json:"tile_size"`
	Full      bool           `json:"full,omitempty"`
	Unchanged bool           `json:"unchanged,omitempty"`
	Tiles     []TilePatch    `json:"tiles,omitempty"`
	DisplayID string         `json:"display_id,omitempty"`
	Monitors  []mrdp.Monitor `json:"monitors,omitempty"`
}

// TileDiffer tracks per-tile FNV-1a 64-bit hashes and emits only changed tiles.
type TileDiffer struct {
	mu       sync.Mutex
	tileSize int
	width    int
	height   int
	hashes   []uint64
	seq      uint64
}

// NewTileDiffer constructs a TileDiffer with tileSize (defaults to DefaultTileSize).
func NewTileDiffer(tileSize int) *TileDiffer {
	if tileSize <= 0 {
		tileSize = DefaultTileSize
	}
	return &TileDiffer{tileSize: tileSize}
}

// Reset clears previous tile hashes so the next Diff emits a full frame.
func (d *TileDiffer) Reset() {
	d.mu.Lock()
	d.width = 0
	d.height = 0
	d.hashes = nil
	d.mu.Unlock()
}

// Diff compares img against the previous frame's tile hashes and encodes only
// changed tiles (or all tiles when forceFull is true or dimensions changed).
func (d *TileDiffer) Diff(img *image.RGBA, quality int, forceFull bool) TileFrame {
	if img == nil {
		return TileFrame{TileSize: d.tileSize, Unchanged: true}
	}
	if quality <= 0 {
		quality = 62
	} else if quality < 30 {
		quality = 30
	} else if quality > 90 {
		quality = 90
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return TileFrame{TileSize: d.tileSize, Unchanged: true}
	}

	ts := d.tileSize
	cols := (w + ts - 1) / ts
	rows := (h + ts - 1) / ts
	total := cols * rows

	d.mu.Lock()
	defer d.mu.Unlock()

	resized := d.width != w || d.height != h || len(d.hashes) != total
	full := forceFull || resized
	if resized {
		d.width = w
		d.height = h
		d.hashes = make([]uint64, total)
	}

	var patches []TilePatch
	var buf bytes.Buffer

	for ry := 0; ry < rows; ry++ {
		y0 := ry * ts
		th := ts
		if y0+th > h {
			th = h - y0
		}
		for cx := 0; cx < cols; cx++ {
			x0 := cx * ts
			tw := ts
			if x0+tw > w {
				tw = w - x0
			}
			idx := ry*cols + cx
			hval := hashRGBATile(img, bounds.Min.X+x0, bounds.Min.Y+y0, tw, th)
			if !full && d.hashes[idx] == hval {
				continue
			}
			d.hashes[idx] = hval

			sub := img.SubImage(image.Rect(bounds.Min.X+x0, bounds.Min.Y+y0, bounds.Min.X+x0+tw, bounds.Min.Y+y0+th))
			buf.Reset()
			if err := jpeg.Encode(&buf, sub, &jpeg.Options{Quality: quality}); err != nil {
				continue
			}
			patches = append(patches, TilePatch{
				X:       x0,
				Y:       y0,
				W:       tw,
				H:       th,
				MIME:    "image/jpeg",
				DataB64: base64.StdEncoding.EncodeToString(buf.Bytes()),
			})
		}
	}

	d.seq++
	if !full && len(patches) == 0 {
		return TileFrame{
			Seq:       d.seq,
			Width:     w,
			Height:    h,
			TileSize:  ts,
			Unchanged: true,
		}
	}
	return TileFrame{
		Seq:      d.seq,
		Width:    w,
		Height:   h,
		TileSize: ts,
		Full:     full,
		Tiles:    patches,
	}
}

func hashRGBATile(img *image.RGBA, x, y, w, h int) uint64 {
	hasher := fnv.New64a()
	rowBytes := w * 4
	for dy := 0; dy < h; dy++ {
		off := img.PixOffset(x, y+dy)
		if off >= 0 && off+rowBytes <= len(img.Pix) {
			_, _ = hasher.Write(img.Pix[off : off+rowBytes])
		}
	}
	return hasher.Sum64()
}
