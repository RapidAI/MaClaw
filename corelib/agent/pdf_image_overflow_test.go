package agent

import (
	"bytes"
	"fmt"
	"testing"
)

// buildTestImagePDF creates a minimal valid single-page PDF with an A4 MediaBox
// (595.3 x 841.9 pt), an XObject of the given subtype (/Image or /Form), and
// the given content stream.
func buildTestImagePDF(t *testing.T, xobjName, subtype, stream string) []byte {
	t.Helper()
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595.3 841.9] /Resources << /XObject << /%s 4 0 R >> >> /Contents 5 0 R >>", xobjName),
		fmt.Sprintf("<< /Type /XObject /Subtype /%s /Width 10 /Height 10 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length 0 >>\nstream\n\nendstream", subtype),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

func TestPDFOverflowImagesDetectsLibreOfficeUnscaledImage(t *testing.T) {
	// Mirrors LibreOffice HTML->PDF output on A4 (595.3 x 841.9 pt):
	// 1145x1374px rendered at 96 DPI -> 858.75x1030.5pt starting at x=56.7, y=-216.9.
	pdf := buildTestImagePDF(t, "Im13", "Image", "q 858.75 0 0 1030.5 56.7 -216.911 cm\n/Im13 Do Q")
	got, err := PDFOverflowImages(pdf)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("overflows = %d, want 1: %+v", len(got), got)
	}
	if got[0].Page != 1 || got[0].ImageName != "Im13" || got[0].OverflowX < 300 || got[0].OverflowY < 200 {
		t.Fatalf("unexpected overflow detail: %+v", got[0])
	}
}

func TestPDFOverflowImagesAllowsFittedImage(t *testing.T) {
	// 512x512px -> 384x384pt at (56.7, 223.9) fits comfortably inside A4.
	pdf := buildTestImagePDF(t, "Im24", "Image", "q 384 0 0 384 56.7 223.889 cm\n/Im24 Do Q")
	got, err := PDFOverflowImages(pdf)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("fitted image flagged as overflow: %+v", got)
	}
}

func TestPDFOverflowImagesIgnoresFormXObject(t *testing.T) {
	// Form XObjects are not raster images and must not trigger image overflow.
	pdf := buildTestImagePDF(t, "Fm1", "Form", "q 960 0 0 720 56.7 93.6 cm\n/Fm1 Do Q")
	got, err := PDFOverflowImages(pdf)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("form xobject flagged as image overflow: %+v", got)
	}
}

func TestPDFOverflowImagesHandlesComposedCTM(t *testing.T) {
	// Outer translate + inner scale composing past the right edge.
	pdf := buildTestImagePDF(t, "Im1", "Image", "q 1 0 0 1 100 100 cm q 700 0 0 400 0 0 cm /Im1 Do Q Q")
	got, err := PDFOverflowImages(pdf)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(got) != 1 || got[0].OverflowX < 200 {
		t.Fatalf("composed CTM overflow missed: %+v", got)
	}
}

func TestPDFOverflowImagesFailOpenOnMalformedInput(t *testing.T) {
	for _, raw := range [][]byte{nil, []byte(""), []byte("not a pdf"), []byte("%PDF-1.4\ntruncated")} {
		got, err := PDFOverflowImages(raw)
		if err != nil || len(got) != 0 {
			t.Fatalf("malformed input %q returned got=%+v err=%v", raw, got, err)
		}
	}
}

func TestPDFOverflowImagesHandlesFlippedAndBadCM(t *testing.T) {
	// Flipped horizontally within page bounds: x spans [50, 450], y spans [100, 400].
	flippedFit := buildTestImagePDF(t, "ImF", "Image", "q -400 0 0 300 450 100 cm /ImF Do Q")
	if got, err := PDFOverflowImages(flippedFit); err != nil || len(got) != 0 {
		t.Fatalf("flipped fitted image flagged: got=%+v err=%v", got, err)
	}
	// Flipped past the left edge: x spans [-100, 500].
	flippedOv := buildTestImagePDF(t, "ImF", "Image", "q -600 0 0 300 500 100 cm /ImF Do Q")
	if got, err := PDFOverflowImages(flippedOv); err != nil || len(got) != 1 || got[0].OverflowX < 90 {
		t.Fatalf("flipped overflow missed: got=%+v err=%v", got, err)
	}
	// Short cm stack must be ignored cleanly, followed by a valid overflowing draw.
	badCM := buildTestImagePDF(t, "ImB", "Image", "q 1 2 cm 800 0 0 400 20 20 cm /ImB Do Q")
	if got, err := PDFOverflowImages(badCM); err != nil || len(got) != 1 {
		t.Fatalf("short cm corrupted subsequent draw: got=%+v err=%v", got, err)
	}
}

func TestPDFOverflowImagesHandlesArrayContents(t *testing.T) {
	s1 := "q 900 0 0 500 56.7 100 cm"
	s2 := "/ImA Do Q"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595.3 841.9] /Resources << /XObject << /ImA 4 0 R >> >> /Contents [5 0 R 6 0 R] >>",
		"<< /Type /XObject /Subtype /Image /Width 10 /Height 10 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length 0 >>\nstream\n\nendstream",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s1), s1),
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(s2), s2),
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects)+1)
	for i, obj := range objects {
		offsets[i+1] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, off := range offsets[1:] {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)

	got, err := PDFOverflowImages(out.Bytes())
	if err != nil || len(got) != 1 || got[0].ImageName != "ImA" {
		t.Fatalf("array contents overflow missed: got=%+v err=%v", got, err)
	}
}
