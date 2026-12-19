package pptx

import (
	"bytes"
	"image/color"
	"path/filepath"
	"strings"
	"testing"

	ppt "github.com/Vantagics/GoPPT"
)

const (
	review4SvgBlipNS  = "http://schemas.microsoft.com/office/drawing/2016/SVG/main"
	review4SvgBlipURI = "{96DAC541-7B7A-43D3-8B79-37D633B846F1}"
	review4SvgIcon    = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><rect width="16" height="16" fill="#09f"/></svg>`
)

// review4PictureSlots marks only the content slide's picture as fillable, so
// the test isolates picture handling from table/chart slots.
func review4PictureSlots() ImportedSlotMap {
	return ImportedSlotMap{Slides: []ImportedSlideSlot{
		{Index: 0, Role: "cover", Clone: "once", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}},
		{Index: 1, Role: "content", Clone: "per_content", Texts: []ImportedTextSlot{
			{Shape: 0, Paragraph: 0, Fill: true, Slot: "title"},
		}, Pictures: []ImportedPictureSlot{{Picture: 0, Fill: true}}},
	}}
}

func review4TemplateImageRel(t *testing.T, files map[string][]byte) (string, string) {
	t.Helper()
	rels := files["ppt/slides/_rels/slide2.xml.rels"]
	root, err := documentElement(rels)
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range root.findAll("Relationship") {
		if strings.HasSuffix(strings.ToLower(rel.attr("Type")), "/image") {
			return rel.attr("Id"), rel.attr("Target")
		}
	}
	t.Fatal("template content slide has no image relationship")
	return "", ""
}

// review4AddSvgBlip rewrites a template picture to carry the Microsoft SVG
// extension. raster=true keeps the raster r:embed as PowerPoint writes it;
// raster=false leaves only asvg:svgBlip, the generator form that has no
// r:embed on a:blip.
func review4AddSvgBlip(t *testing.T, master string, raster bool) (string, string, string) {
	t.Helper()
	files := gapReadZip(t, master)
	slideKey := "ppt/slides/slide2.xml"
	relsKey := "ppt/slides/_rels/slide2.xml.rels"
	oldRasterID, oldRasterTarget := review4TemplateImageRel(t, files)
	rels := files[relsKey]
	if !raster {
		rels = removeRelationship(rels, oldRasterID)
	}
	rels = appendRelationship(rels, "rId99", relationshipTypeImage, "../media/icon.svg")
	files[relsKey] = rels
	files["ppt/media/icon.svg"] = []byte(review4SvgIcon)
	ensureDefaultContentType(files, "svg", "image/svg+xml")

	slide := files[slideKey]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	blips := root.findAll("blip")
	if len(blips) == 0 {
		t.Fatal("template content slide has no blip")
	}
	blip := blips[0]
	ext := `<a:extLst><a:ext uri="` + review4SvgBlipURI + `"><asvg:svgBlip r:embed="rId99"/></a:ext></a:extLst>`
	oldOpen := slide[blip.start:blip.innerStart]
	var newBlip []byte
	if raster {
		if blip.selfClose {
			open := strings.TrimSuffix(string(oldOpen), "/>") + ">"
			newBlip = []byte(open + ext + "</a:blip>")
		} else {
			var b []byte
			b = append(b, slide[blip.start:blip.innerEnd]...)
			b = append(b, ext...)
			b = append(b, slide[blip.innerEnd:blip.end]...)
			newBlip = b
		}
	} else {
		stripped := stripTagAttrs(oldOpen, "embed")
		if blip.selfClose {
			open := strings.TrimSuffix(string(stripped), "/>") + ">"
			newBlip = []byte(open + ext + "</a:blip>")
		} else {
			var b []byte
			b = append(b, stripped...)
			b = append(b, slide[blip.innerStart:blip.innerEnd]...)
			b = append(b, ext...)
			b = append(b, slide[blip.innerEnd:blip.end]...)
			newBlip = b
		}
	}
	outSlide := make([]byte, 0, len(slide)+len(newBlip))
	outSlide = append(outSlide, slide[:blip.start]...)
	outSlide = append(outSlide, newBlip...)
	outSlide = append(outSlide, slide[blip.end:]...)
	slide = outSlide

	newRoot, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := newRoot.attrs["xmlns:asvg"]; !ok {
		at := newRoot.innerStart - 1
		withNS := make([]byte, 0, len(slide)+len(review4SvgBlipNS)+16)
		withNS = append(withNS, slide[:at]...)
		withNS = append(withNS, ` xmlns:asvg="`...)
		withNS = append(withNS, review4SvgBlipNS...)
		withNS = append(withNS, `"`...)
		withNS = append(withNS, slide[at:]...)
		slide = withNS
	}
	files[slideKey] = slide

	out := filepath.Join(filepath.Dir(master), "svgblip-master.pptx")
	gapWriteZip(t, out, files)
	return out, oldRasterID, oldRasterTarget
}

func TestReview4PictureSVGBlipReferenceIsVisibleAndReplaced(t *testing.T) {
	for _, tc := range []struct {
		name   string
		raster bool
	}{
		{"raster-and-svg", true},
		{"svg-only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			base := gapPictureTemplate(t, dir)
			master, oldRasterID, oldRasterTarget := review4AddSvgBlip(t, base, tc.raster)

			digest, err := BuildImportDigest(master)
			if err != nil {
				t.Fatal(err)
			}
			if len(digest.Slides) != 2 || len(digest.Slides[1].Pictures) != 1 {
				t.Fatalf("digest did not expose the svgBlip picture: %+v", digest.Slides)
			}

			newPath := filepath.Join(dir, "new.png")
			newBytes := writeRichPNG(t, newPath, 24, 24, color.RGBA{B: 200, A: 255})
			outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
				Title:  "新内容标题",
				Images: []OutlineImage{{Path: newPath}},
			}}}
			dst := filepath.Join(dir, "out.pptx")
			if err := FillImportedDeck(dst, master, review4PictureSlots(), outline); err != nil {
				t.Fatal(err)
			}
			out := gapReadZip(t, dst)
			slide := string(out["ppt/slides/slide2.xml"])
			rels := string(out["ppt/slides/_rels/slide2.xml.rels"])
			if strings.Contains(slide, "svgBlip") {
				t.Fatalf("replaced picture kept the old svgBlip extension: %s", slide)
			}
			if strings.Contains(slide, review4SvgBlipURI) {
				t.Fatalf("replaced picture kept an empty SVG extension: %s", slide)
			}
			if strings.Contains(rels, "icon.svg") || strings.Contains(rels, `Id="rId99"`) {
				t.Fatalf("old svgBlip relationship was not removed: %s", rels)
			}
			if tc.raster {
				if strings.Contains(rels, `Id="`+oldRasterID+`"`) || strings.Contains(rels, filepath.Base(oldRasterTarget)) {
					t.Fatalf("old raster relationship was not removed: %s", rels)
				}
			}
			root, err := documentElement([]byte(slide))
			if err != nil {
				t.Fatal(err)
			}
			targets := relationshipTargets([]byte(rels))
			pics := slidePics(root, targets)
			if len(pics) != 1 {
				t.Fatalf("picture count after replacement = %d, want 1", len(pics))
			}
			embed := firstBlipEmbed(pics[0])
			part := resolvePart("ppt/slides", targets[embed])
			if part == "" || !bytes.Equal(out[part], newBytes) {
				t.Fatalf("new picture does not resolve to the new image bytes: embed=%q part=%q", embed, part)
			}
			if _, err := ppt.Open(dst); err != nil {
				t.Fatalf("replacement output cannot be reopened: %v", err)
			}
		})
	}
}

func TestReview4PictureFallsBackToSVGBlipWhenRasterRelMissing(t *testing.T) {
	dir := t.TempDir()
	base := gapPictureTemplate(t, dir)
	master, oldRasterID, _ := review4AddSvgBlip(t, base, true)
	files := gapReadZip(t, master)
	files["ppt/slides/_rels/slide2.xml.rels"] = removeRelationship(files["ppt/slides/_rels/slide2.xml.rels"], oldRasterID)
	broken := filepath.Join(dir, "broken-raster.pptx")
	gapWriteZip(t, broken, files)

	digest, err := BuildImportDigest(broken)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest.Slides) != 2 || len(digest.Slides[1].Pictures) != 1 {
		t.Fatalf("digest did not fall back to svgBlip when raster relationship is missing: %+v", digest.Slides)
	}
	newPath := filepath.Join(dir, "new.png")
	newBytes := writeRichPNG(t, newPath, 24, 24, color.RGBA{R: 255, A: 255})
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:  "新内容标题",
		Images: []OutlineImage{{Path: newPath}},
	}}}
	dst := filepath.Join(dir, "broken-out.pptx")
	if err := FillImportedDeck(dst, broken, review4PictureSlots(), outline); err != nil {
		t.Fatal(err)
	}
	out := gapReadZip(t, dst)
	slide := string(out["ppt/slides/slide2.xml"])
	rels := string(out["ppt/slides/_rels/slide2.xml.rels"])
	if strings.Contains(slide, "svgBlip") || strings.Contains(rels, "icon.svg") {
		t.Fatalf("fallback replacement left old SVG reference: slide=%s rels=%s", slide, rels)
	}
	root, err := documentElement([]byte(slide))
	if err != nil {
		t.Fatal(err)
	}
	targets := relationshipTargets([]byte(rels))
	pics := slidePics(root, targets)
	if len(pics) != 1 {
		t.Fatalf("picture count after fallback replacement = %d, want 1", len(pics))
	}
	embed := firstBlipEmbed(pics[0])
	part := resolvePart("ppt/slides", targets[embed])
	if part == "" || !bytes.Equal(out[part], newBytes) {
		t.Fatalf("fallback replacement does not resolve to new image bytes: embed=%q part=%q", embed, part)
	}
}

func TestReview4PictureReplacementAndRemovalDropOldRelationship(t *testing.T) {
	t.Run("replace", func(t *testing.T) {
		dir := t.TempDir()
		master := gapPictureTemplate(t, dir)
		files := gapReadZip(t, master)
		oldID, oldTarget := review4TemplateImageRel(t, files)
		newPath := filepath.Join(dir, "new.png")
		newBytes := writeRichPNG(t, newPath, 24, 24, color.RGBA{R: 180, A: 255})
		outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
			Title:  "新内容标题",
			Images: []OutlineImage{{Path: newPath}},
		}}}
		dst := filepath.Join(dir, "replace.pptx")
		if err := FillImportedDeck(dst, master, review4PictureSlots(), outline); err != nil {
			t.Fatal(err)
		}
		out := gapReadZip(t, dst)
		slide := string(out["ppt/slides/slide2.xml"])
		rels := string(out["ppt/slides/_rels/slide2.xml.rels"])
		if strings.Contains(rels, `Id="`+oldID+`"`) || strings.Contains(rels, filepath.Base(oldTarget)) {
			t.Fatalf("old image relationship was not removed: %s", rels)
		}
		if strings.Contains(slide, `r:embed="`+oldID+`"`) {
			t.Fatalf("slide still embeds the old image id %q", oldID)
		}
		foundNew := false
		for name, body := range out {
			if strings.HasPrefix(name, "ppt/media/") && bytes.Equal(body, newBytes) {
				foundNew = true
			}
		}
		if !foundNew {
			t.Fatal("replacement package has no media with the new image bytes")
		}
	})

	t.Run("remove-without-data", func(t *testing.T) {
		dir := t.TempDir()
		master := gapPictureTemplate(t, dir)
		files := gapReadZip(t, master)
		oldID, oldTarget := review4TemplateImageRel(t, files)
		outline := Outline{Title: "新封面", Slides: []OutlineSlide{{Title: "新内容标题"}}}
		dst := filepath.Join(dir, "remove.pptx")
		if err := FillImportedDeck(dst, master, review4PictureSlots(), outline); err != nil {
			t.Fatal(err)
		}
		out := gapReadZip(t, dst)
		root, err := documentElement(out["ppt/slides/slide2.xml"])
		if err != nil {
			t.Fatal(err)
		}
		if pics := slidePics(root, relationshipTargets(out["ppt/slides/_rels/slide2.xml.rels"])); len(pics) != 0 {
			t.Fatalf("picture was not removed: %d left", len(pics))
		}
		rels := string(out["ppt/slides/_rels/slide2.xml.rels"])
		if strings.Contains(rels, `Id="`+oldID+`"`) || strings.Contains(rels, filepath.Base(oldTarget)) {
			t.Fatalf("removed picture left its old image relationship: %s", rels)
		}
	})
}

func TestReview4PictureReplacementKeepsSharedRelationship(t *testing.T) {
	dir := t.TempDir()
	master := gapPictureTemplate(t, dir)
	files := gapReadZip(t, master)
	slideKey := "ppt/slides/slide2.xml"
	oldID, oldTarget := review4TemplateImageRel(t, files)
	slide := files[slideKey]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	pics := root.findAll("pic")
	trees := root.findAll("spTree")
	if len(pics) == 0 || len(trees) == 0 {
		t.Fatal("template content slide has no picture or spTree")
	}
	clone := rewriteFirstShapeID(append([]byte(nil), slide[pics[0].start:pics[0].end]...), 999)
	withClone := make([]byte, 0, len(slide)+len(clone))
	withClone = append(withClone, slide[:trees[0].innerEnd]...)
	withClone = append(withClone, clone...)
	withClone = append(withClone, slide[trees[0].innerEnd:]...)
	files[slideKey] = withClone
	sharedMaster := filepath.Join(dir, "shared-master.pptx")
	gapWriteZip(t, sharedMaster, files)

	newPath := filepath.Join(dir, "new.png")
	writeRichPNG(t, newPath, 24, 24, color.RGBA{G: 200, A: 255})
	outline := Outline{Title: "新封面", Slides: []OutlineSlide{{
		Title:  "新内容标题",
		Images: []OutlineImage{{Path: newPath}},
	}}}
	dst := filepath.Join(dir, "shared-out.pptx")
	if err := FillImportedDeck(dst, sharedMaster, review4PictureSlots(), outline); err != nil {
		t.Fatal(err)
	}
	out := gapReadZip(t, dst)
	rels := string(out["ppt/slides/_rels/slide2.xml.rels"])
	if !strings.Contains(rels, `Id="`+oldID+`"`) || !strings.Contains(rels, filepath.Base(oldTarget)) {
		t.Fatalf("shared relation was removed while another picture still uses it: %s", rels)
	}
	root, err = documentElement(out[slideKey])
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, blip := range root.findAll("blip") {
		if id := blip.attr("embed"); id != "" {
			counts[id]++
		}
	}
	if counts[oldID] != 1 {
		t.Fatalf("expected the unmodified picture to keep %q once, got %#v", oldID, counts)
	}
	if len(counts) != 2 {
		t.Fatalf("expected one untouched and one replacement embed id, got %#v", counts)
	}
	if _, err := ppt.Open(dst); err != nil {
		t.Fatalf("shared-relationship output cannot be reopened: %v", err)
	}
}
