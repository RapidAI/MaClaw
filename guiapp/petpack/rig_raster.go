package petpack

import (
	"image"
	"math"
	"sync"
)

// premulTexture stores a decoded rig texture in premultiplied RGBA order along
// with its tight non-transparent bounding box. Pre-multiplying once at load
// time eliminates per-pixel float division during compositing AND prevents
// dark-fringe artifacts when bilinear filtering samples across alpha edges.
type premulTexture struct {
	w, h   int
	stride int
	pix    []uint8 // premultiplied R, G, B, A
	// Tight content box [minX, maxX) x [minY, maxY) in texel coordinates.
	minX, minY, maxX, maxY int
	empty                  bool
}

func newPremulTexture(src *image.NRGBA) *premulTexture {
	if src == nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return &premulTexture{empty: true}
	}
	pix := make([]uint8, w*h*4)
	minX, minY := w, h
	maxX, maxY := 0, 0
	srcPix := src.Pix
	srcStride := src.Stride
	for y := 0; y < h; y++ {
		srow := y * srcStride
		drow := y * w * 4
		for x := 0; x < w; x++ {
			si := srow + x*4
			a := srcPix[si+3]
			if a == 0 {
				continue
			}
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x+1 > maxX {
				maxX = x + 1
			}
			if y+1 > maxY {
				maxY = y + 1
			}
			di := drow + x*4
			if a == 255 {
				pix[di] = srcPix[si]
				pix[di+1] = srcPix[si+1]
				pix[di+2] = srcPix[si+2]
				pix[di+3] = 255
			} else {
				aa := uint32(a)
				pix[di] = uint8((uint32(srcPix[si])*aa + 127) / 255)
				pix[di+1] = uint8((uint32(srcPix[si+1])*aa + 127) / 255)
				pix[di+2] = uint8((uint32(srcPix[si+2])*aa + 127) / 255)
				pix[di+3] = a
			}
		}
	}
	if minX >= maxX || minY >= maxY {
		return &premulTexture{w: w, h: h, stride: w * 4, pix: pix, empty: true}
	}
	return &premulTexture{
		w: w, h: h, stride: w * 4, pix: pix,
		minX: minX, minY: minY, maxX: maxX, maxY: maxY,
	}
}

// invAlphaLUT maps alpha in 1..255 to round((255 << 16) / a) for fast
// division-free un-premultiplication back to straight NRGBA.
var invAlphaLUT = func() [256]uint32 {
	var lut [256]uint32
	for a := 1; a <= 255; a++ {
		lut[a] = uint32(((255 << 16) + a/2) / a)
	}
	return lut
}()

// premulCanvasPool recycles temporary premultiplied RGBA scratch buffers across
// frames so steady-state rendering avoids allocating a fresh 230KB slice per tick.
var premulCanvasPool = sync.Pool{
	New: func() any {
		buf := make([]uint8, 0, 256*256*4)
		return &buf
	},
}

func borrowPremulCanvas(size int) (*[]uint8, []uint8) {
	need := size * size * 4
	p := premulCanvasPool.Get().(*[]uint8)
	buf := *p
	if cap(buf) < need {
		buf = make([]uint8, need)
	} else {
		buf = buf[:need]
		clear(buf)
	}
	*p = buf
	return p, buf
}

func releasePremulCanvas(p *[]uint8) {
	if p == nil {
		return
	}
	// Do not keep abnormally huge buffers in the pool.
	if cap(*p) <= 512*512*4 {
		premulCanvasPool.Put(p)
	}
}

// premulToNRGBARect clears dstPix via fast runtime memclr and unpacks only the
// dirty bounding rectangle [minX, maxX) x [minY, maxY) from srcPremul, skipping
// the 60-75% transparent margin around desktop pet silhouettes.
func premulToNRGBARect(dstPix, srcPremul []uint8, size, minX, minY, maxX, maxY int) {
	clear(dstPix)
	if minX >= maxX || minY >= maxY || size <= 0 {
		return
	}
	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX > size {
		maxX = size
	}
	if maxY > size {
		maxY = size
	}
	stride := size * 4
	for y := minY; y < maxY; y++ {
		row := y * stride
		end := row + maxX*4
		if end > len(dstPix) || end > len(srcPremul) {
			break
		}
		// BCE hint for the scanline.
		_ = dstPix[end-1]
		_ = srcPremul[end-1]
		for i := row + minX*4; i < end; i += 4 {
			a := srcPremul[i+3]
			if a == 0 {
				continue
			}
			if a == 255 {
				dstPix[i] = srcPremul[i]
				dstPix[i+1] = srcPremul[i+1]
				dstPix[i+2] = srcPremul[i+2]
				dstPix[i+3] = 255
				continue
			}
			inv := invAlphaLUT[a]
			r := (uint32(srcPremul[i])*inv + 32768) >> 16
			g := (uint32(srcPremul[i+1])*inv + 32768) >> 16
			b := (uint32(srcPremul[i+2])*inv + 32768) >> 16
			if r > 255 {
				r = 255
			}
			if g > 255 {
				g = 255
			}
			if b > 255 {
				b = 255
			}
			dstPix[i] = uint8(r)
			dstPix[i+1] = uint8(g)
			dstPix[i+2] = uint8(b)
			dstPix[i+3] = a
		}
	}
}

// MirrorNRGBAInPlace mirrors an NRGBA image horizontally without allocating a
// new buffer.
func MirrorNRGBAInPlace(img *image.NRGBA) {
	if img == nil {
		return
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 1 || h <= 0 {
		return
	}
	pix := img.Pix
	stride := img.Stride
	half := w / 2
	for y := 0; y < h; y++ {
		row := y * stride
		for x := 0; x < half; x++ {
			li := row + x*4
			ri := row + (w-1-x)*4
			pix[li], pix[ri] = pix[ri], pix[li]
			pix[li+1], pix[ri+1] = pix[ri+1], pix[li+1]
			pix[li+2], pix[ri+2] = pix[ri+2], pix[li+2]
			pix[li+3], pix[ri+3] = pix[ri+3], pix[li+3]
		}
	}
}

// drawPremulTexture rasterizes a premultiplied texture onto a premultiplied
// destination canvas using a 16.16 fixed-point incremental affine stepper with
// bilinear filtering and optional shear (skew), custom pivot, tint modulation,
// and horizontal mirroring. Zero floating-point operations or heap allocations
// occur inside the pixel loop.
func drawPremulTexture(
	dst []uint8,
	dw, dh int,
	tex *premulTexture,
	tr rigTransform,
	pivotX, pivotY float64,
	alpha float64,
	tintR, tintG, tintB uint8,
	tinted bool,
	flipX bool,
) (int, int, int, int, bool) {
	if tex == nil || tex.empty || dw <= 0 || dh <= 0 || alpha <= 0 {
		return 0, 0, 0, 0, false
	}
	alpha256 := uint32(alpha*256 + 0.5)
	if alpha256 == 0 {
		return 0, 0, 0, 0, false
	}
	if alpha256 > 256 {
		alpha256 = 256
	}

	scale := float64(dw) / 256.0
	sw, sh := tex.w, tex.h
	if pivotX <= 0 || pivotX > 1 {
		pivotX = 0.5
	}
	if pivotY <= 0 || pivotY > 1 {
		pivotY = 0.5
	}
	cx, cy := float64(sw)*pivotX, float64(sh)*pivotY
	sx, sy := tr.sx*scale, tr.sy*scale
	if sx == 0 || sy == 0 {
		return 0, 0, 0, 0, false
	}

	angle := tr.rotation * (math.Pi / 180.0)
	cosA, sinA := math.Cos(angle), math.Sin(angle)

	// Build 2x2 forward linear transform M = Rotate * Shear * Scale.
	var a00, a01, a10, a11 float64
	if tr.skewX == 0 && tr.skewY == 0 {
		a00 = cosA * sx
		a01 = -sinA * sy
		a10 = sinA * sx
		a11 = cosA * sy
	} else {
		shx := math.Tan(tr.skewX * (math.Pi / 180.0))
		shy := math.Tan(tr.skewY * (math.Pi / 180.0))
		a00 = (cosA - sinA*shy) * sx
		a01 = (cosA*shx - sinA) * sy
		a10 = (sinA + cosA*shy) * sx
		a11 = (sinA*shx + cosA) * sy
	}
	dx, dy := tr.x*scale, tr.y*scale
	if flipX {
		a00 = -a00
		a01 = -a01
		dx = float64(dw) - dx
	}

	det := a00*a11 - a01*a10
	if math.Abs(det) < 1e-9 {
		return 0, 0, 0, 0, false
	}
	invDet := 1.0 / det
	i00 := a11 * invDet  // du/dx
	i01 := -a01 * invDet // du/dy
	i10 := -a10 * invDet // dv/dx
	i11 := a00 * invDet  // dv/dy

	// Compute tight destination AABB from the opaque content box corners.
	u0, v0 := float64(tex.minX)-cx, float64(tex.minY)-cy
	u1, v1 := float64(tex.maxX)-cx, float64(tex.maxY)-cy
	minX, minY := math.MaxInt32, math.MaxInt32
	maxX, maxY := math.MinInt32, math.MinInt32
	for _, c := range [4][2]float64{{u0, v0}, {u1, v0}, {u0, v1}, {u1, v1}} {
		x := a00*c[0] + a01*c[1] + dx
		y := a10*c[0] + a11*c[1] + dy
		ix0, iy0 := int(math.Floor(x))-1, int(math.Floor(y))-1
		ix1, iy1 := int(math.Ceil(x))+2, int(math.Ceil(y))+2
		if ix0 < minX {
			minX = ix0
		}
		if iy0 < minY {
			minY = iy0
		}
		if ix1 > maxX {
			maxX = ix1
		}
		if iy1 > maxY {
			maxY = iy1
		}
	}
	if minX < 0 {
		minX = 0
	}
	if minY < 0 {
		minY = 0
	}
	if maxX > dw {
		maxX = dw
	}
	if maxY > dh {
		maxY = dh
	}
	if minX >= maxX || minY >= maxY {
		return 0, 0, 0, 0, false
	}

	const fpScale = 65536.0
	dux := int32(math.Round(i00 * fpScale))
	dvx := int32(math.Round(i10 * fpScale))

	srcPix := tex.pix
	srcStride := tex.stride
	dstStride := dw * 4
	swMinus1 := sw - 1
	shMinus1 := sh - 1
	tR := uint32(tintR)
	tG := uint32(tintG)
	tB := uint32(tintB)
	opaqueNoMod := alpha256 == 256 && !tinted

	// Center texel sampling: subtract 0.5 so texel (0,0) center maps to u=0.5.
	// For 1x1 textures, keep exact center sampling without filtering away alpha.
	centerOff := 0.5
	if sw == 1 && sh == 1 {
		centerOff = 0.0
	}

	px0 := float64(minX) + 0.5 - dx
	baseU := i00*px0 + cx - centerOff
	baseV := i10*px0 + cy - centerOff
	uSwMinus1 := uint(swMinus1)
	uShMinus1 := uint(shMinus1)

	for y := minY; y < maxY; y++ {
		py := float64(y) + 0.5 - dy
		u := int32(math.Round((baseU + i01*py) * fpScale))
		v := int32(math.Round((baseV + i11*py) * fpScale))
		drow := y * dstStride
		_ = dst[drow+maxX*4-1]

		for x := minX; x < maxX; x++ {
			ix := int(u >> 16)
			iy := int(v >> 16)

			var sr, sg, sb, sa uint32
			if uint(ix) < uSwMinus1 && uint(iy) < uShMinus1 {
				// Fast interior bilinear path (95%+ of visible pixels).
				row0 := iy*srcStride + ix*4
				row1 := row0 + srcStride
				_ = srcPix[row1+7]
				a00 := uint32(srcPix[row0+3])
				a01 := uint32(srcPix[row0+7])
				a10 := uint32(srcPix[row1+3])
				a11 := uint32(srcPix[row1+7])
				if (a00 | a01 | a10 | a11) == 0 {
					u += dux
					v += dvx
					continue
				}
				fx := uint32((u >> 8) & 0xFF)
				fy := uint32((v >> 8) & 0xFF)
				ifx := 256 - fx
				ify := 256 - fy
				w00 := ifx * ify
				w01 := fx * ify
				w10 := ifx * fy
				w11 := fx * fy
				// Solid-opaque fast path: skip alpha blend & SrcOver completely.
				if opaqueNoMod && (a00&a01&a10&a11) == 255 {
					di := drow + x*4
					dst[di] = uint8((uint32(srcPix[row0])*w00 + uint32(srcPix[row0+4])*w01 + uint32(srcPix[row1])*w10 + uint32(srcPix[row1+4])*w11 + 32768) >> 16)
					dst[di+1] = uint8((uint32(srcPix[row0+1])*w00 + uint32(srcPix[row0+5])*w01 + uint32(srcPix[row1+1])*w10 + uint32(srcPix[row1+5])*w11 + 32768) >> 16)
					dst[di+2] = uint8((uint32(srcPix[row0+2])*w00 + uint32(srcPix[row0+6])*w01 + uint32(srcPix[row1+2])*w10 + uint32(srcPix[row1+6])*w11 + 32768) >> 16)
					dst[di+3] = 255
					u += dux
					v += dvx
					continue
				}
				sa = (a00*w00 + a01*w01 + a10*w10 + a11*w11 + 32768) >> 16
				if sa == 0 {
					u += dux
					v += dvx
					continue
				}
				sr = (uint32(srcPix[row0])*w00 + uint32(srcPix[row0+4])*w01 + uint32(srcPix[row1])*w10 + uint32(srcPix[row1+4])*w11 + 32768) >> 16
				sg = (uint32(srcPix[row0+1])*w00 + uint32(srcPix[row0+5])*w01 + uint32(srcPix[row1+1])*w10 + uint32(srcPix[row1+5])*w11 + 32768) >> 16
				sb = (uint32(srcPix[row0+2])*w00 + uint32(srcPix[row0+6])*w01 + uint32(srcPix[row1+2])*w10 + uint32(srcPix[row1+6])*w11 + 32768) >> 16
			} else if ix >= -1 && iy >= -1 && ix < sw && iy < sh {
				// 1px anti-aliased border bilinear path (out-of-bounds = transparent).
				if sw == 1 && sh == 1 {
					if ix != 0 || iy != 0 {
						u += dux
						v += dvx
						continue
					}
					sr = uint32(srcPix[0])
					sg = uint32(srcPix[1])
					sb = uint32(srcPix[2])
					sa = uint32(srcPix[3])
				} else {
					fx := uint32((u >> 8) & 0xFF)
					fy := uint32((v >> 8) & 0xFF)
					ifx := 256 - fx
					ify := 256 - fy
					var accR, accG, accB, accA uint32
					if ix >= 0 && iy >= 0 {
						si := iy*srcStride + ix*4
						w := ifx * ify
						accR += uint32(srcPix[si]) * w
						accG += uint32(srcPix[si+1]) * w
						accB += uint32(srcPix[si+2]) * w
						accA += uint32(srcPix[si+3]) * w
					}
					if ix+1 < sw && iy >= 0 {
						si := iy*srcStride + (ix+1)*4
						w := fx * ify
						accR += uint32(srcPix[si]) * w
						accG += uint32(srcPix[si+1]) * w
						accB += uint32(srcPix[si+2]) * w
						accA += uint32(srcPix[si+3]) * w
					}
					if ix >= 0 && iy+1 < sh {
						si := (iy+1)*srcStride + ix*4
						w := ifx * fy
						accR += uint32(srcPix[si]) * w
						accG += uint32(srcPix[si+1]) * w
						accB += uint32(srcPix[si+2]) * w
						accA += uint32(srcPix[si+3]) * w
					}
					if ix+1 < sw && iy+1 < sh {
						si := (iy+1)*srcStride + (ix+1)*4
						w := fx * fy
						accR += uint32(srcPix[si]) * w
						accG += uint32(srcPix[si+1]) * w
						accB += uint32(srcPix[si+2]) * w
						accA += uint32(srcPix[si+3]) * w
					}
					sa = (accA + 32768) >> 16
					if sa == 0 {
						u += dux
						v += dvx
						continue
					}
					sr = (accR + 32768) >> 16
					sg = (accG + 32768) >> 16
					sb = (accB + 32768) >> 16
				}
			} else {
				u += dux
				v += dvx
				continue
			}

			if alpha256 < 256 {
				sr = (sr*alpha256 + 128) >> 8
				sg = (sg*alpha256 + 128) >> 8
				sb = (sb*alpha256 + 128) >> 8
				sa = (sa*alpha256 + 128) >> 8
				if sa == 0 {
					u += dux
					v += dvx
					continue
				}
			}
			if tinted {
				sr = (sr*tR + 128) >> 8
				sg = (sg*tG + 128) >> 8
				sb = (sb*tB + 128) >> 8
			}

			di := drow + x*4
			if sa >= 255 {
				dst[di] = uint8(sr)
				dst[di+1] = uint8(sg)
				dst[di+2] = uint8(sb)
				dst[di+3] = 255
			} else {
				invA := 255 - sa
				// Exact rounded premul SrcOver: out = src + round(dst*(255-sa)/255), zero divisions.
				tr := uint32(dst[di])*invA + 128
				tg := uint32(dst[di+1])*invA + 128
				tb := uint32(dst[di+2])*invA + 128
				ta := uint32(dst[di+3])*invA + 128
				dr := sr + ((tr + (tr >> 8)) >> 8)
				dg := sg + ((tg + (tg >> 8)) >> 8)
				db := sb + ((tb + (tb >> 8)) >> 8)
				da := sa + ((ta + (ta >> 8)) >> 8)
				if dr > 255 {
					dr = 255
				}
				if dg > 255 {
					dg = 255
				}
				if db > 255 {
					db = 255
				}
				if da > 255 {
					da = 255
				}
				dst[di] = uint8(dr)
				dst[di+1] = uint8(dg)
				dst[di+2] = uint8(db)
				dst[di+3] = uint8(da)
			}

			u += dux
			v += dvx
		}
	}
	return minX, minY, maxX, maxY, true
}
