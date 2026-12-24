package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
)

func testImageAndTextPDF(t *testing.T, text, imgStream string) []byte {
	t.Helper()
	stream := fmt.Sprintf("BT /F1 12 Tf 72 780 Td (%s) Tj ET\n%s", text, imgStream)
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595.3 841.9] /Resources << /Font << /F1 4 0 R >> /XObject << /Im1 5 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		"<< /Type /XObject /Subtype /Image /Width 10 /Height 10 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Length 0 >>\nstream\n\nendstream",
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

func TestDesktopRefuseOverflowImagePDF(t *testing.T) {
	overflow := testImageAndTextPDF(t, "Paper Summary", "q 960 0 0 720 56.7 93.6 cm\n/Im1 Do Q")
	err := desktopRefuseBrokenPDF("summary.pdf", overflow)
	if err == nil || !strings.Contains(err.Error(), "image_overflow_page") {
		t.Fatalf("overflowing PDF not refused: %v", err)
	}
	if !strings.Contains(err.Error(), "python-docx") {
		t.Fatalf("refusal missing actionable fix guidance: %v", err)
	}

	fitted := testImageAndTextPDF(t, "Paper Summary", "q 432 0 0 324 56.7 200 cm\n/Im1 Do Q")
	if err := desktopRefuseBrokenPDF("summary.pdf", fitted); err != nil {
		t.Fatalf("fitted PDF refused: %v", err)
	}

	if err := desktopRefuseBrokenPDF("notes.txt", overflow); err != nil {
		t.Fatalf("non-PDF refused: %v", err)
	}
	if err := desktopRefuseBrokenPDF("broken.pdf", []byte("not a pdf")); err != nil {
		t.Fatalf("unparseable PDF refused: %v", err)
	}
}

func TestDeliverDesktopLargeRefusesOverflowImagePDF(t *testing.T) {
	overflow := testImageAndTextPDF(t, "Paper Summary", "q 1050 0 0 840 56.7 28.3 cm\n/Im1 Do Q")
	oldBash, oldBytes, oldSay := desktopDeliverLargeBash, desktopDeliverLargeBytes, desktopDeliverLargeSay
	defer func() {
		desktopDeliverLargeBash = oldBash
		desktopDeliverLargeBytes = oldBytes
		desktopDeliverLargeSay = oldSay
	}()
	desktopDeliverLargeBash = func(_ context.Context, _ agentruntime.Scope, cmd string) (string, error) {
		if strings.HasPrefix(cmd, "rm -rf") {
			return "", nil
		}
		return fmt.Sprintf("MCLDL /tmp/maclaw-deliver.test %d\n", len(overflow)), nil
	}
	desktopDeliverLargeBytes = func(_ context.Context, _ agentruntime.Scope, _ string) (string, error) {
		return base64.StdEncoding.EncodeToString(overflow), nil
	}
	sayCalled := false
	desktopDeliverLargeSay = func(_ context.Context, _ map[string]any) error {
		sayCalled = true
		return nil
	}

	scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", InstanceID: "bot5", RunID: "run-overflow"}
	_, err := deliverDesktopLargeAtItem(context.Background(), scope, "/home/desktop/Desktop/summary.pdf", "summary.pdf", 1024, "")
	if err == nil || !strings.Contains(err.Error(), "image_overflow_page") {
		t.Fatalf("large deliver did not refuse overflowing PDF: %v", err)
	}
	if sayCalled {
		t.Fatal("desktopSayFile was called despite overflowing PDF")
	}
}
