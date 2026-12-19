package pptx

import (
	"path/filepath"
	"testing"
)

func TestReview5BackgroundSVGBlipFallsBackPastMissingRaster(t *testing.T) {
	dir := t.TempDir()
	base := gapPictureTemplate(t, dir)
	files := gapReadZip(t, base)
	slideKey := "ppt/slides/slide2.xml"
	relsKey := "ppt/slides/_rels/slide2.xml.rels"
	files[relsKey] = appendRelationship(files[relsKey], "rId99", relationshipTypeImage, "../media/icon.svg")
	files["ppt/media/icon.svg"] = []byte(review4SvgIcon)
	ensureDefaultContentType(files, "svg", "image/svg+xml")

	slide := files[slideKey]
	root, err := documentElement(slide)
	if err != nil {
		t.Fatal(err)
	}
	csld := root.findAll("cSld")
	if len(csld) == 0 {
		t.Fatal("content slide has no cSld")
	}
	bg := `<p:bg><p:bgPr><a:blipFill><a:blip r:embed="rIdMissing"><a:extLst><a:ext uri="` + review4SvgBlipURI + `"><asvg:svgBlip r:embed="rId99"/></a:ext></a:extLst></a:blip><a:stretch><a:fillRect/></a:stretch></a:blipFill><a:effectLst/></p:bgPr></p:bg>`
	withBG := make([]byte, 0, len(slide)+len(bg))
	withBG = append(withBG, slide[:csld[0].innerStart]...)
	withBG = append(withBG, bg...)
	withBG = append(withBG, slide[csld[0].innerStart:]...)
	slide = withBG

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
	path := filepath.Join(dir, "bg-svg.pptx")
	gapWriteZip(t, path, files)

	digest, err := BuildImportDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest.Slides) != 2 || digest.Slides[1].Background != "icon.svg" {
		t.Fatalf("background did not fall back to svgBlip: %+v", digest.Slides)
	}
}

func TestReview5DigestAcceptsRichOnlyTemplates(t *testing.T) {
	dir := t.TempDir()
	chartFrame := `<p:graphicFrame><p:nvGraphicFramePr><p:cNvPr id="5" name="Chart"/></p:nvGraphicFramePr><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/chart"><c:chart xmlns:c="http://schemas.openxmlformats.org/drawingml/2006/chart" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" r:id="rId9"/></a:graphicData></a:graphic></p:graphicFrame>`
	for _, tc := range []struct {
		name  string
		body  string
		check func(*testing.T, ImportDigest)
	}{
		{"picture-only", logoPic(), func(t *testing.T, d ImportDigest) {
			if len(d.Slides) != 1 || len(d.Slides[0].Pictures) != 1 {
				t.Fatalf("picture-only digest = %+v", d.Slides)
			}
		}},
		{"chart-only", chartFrame, func(t *testing.T, d ImportDigest) {
			if len(d.Slides) != 1 || len(d.Slides[0].Charts) != 1 {
				t.Fatalf("chart-only digest = %+v", d.Slides)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name+".pptx")
			writePackage(t, path, []slideSpec{{part: "slide1.xml", media: "image1.jpeg", body: tc.body}})
			digest, err := BuildImportDigest(path)
			if err != nil {
				t.Fatalf("%s template was rejected: %v", tc.name, err)
			}
			tc.check(t, digest)
		})
	}
}
