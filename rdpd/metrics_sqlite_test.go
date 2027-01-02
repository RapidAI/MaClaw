package rdpd

import (
	"path/filepath"
	"testing"
	"time"
)

func TestMetricsStoreRoundTrip(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "metrics.db")
	st, err := OpenMetricsStore(dbPath)
	if err != nil {
		t.Fatalf("OpenMetricsStore: %v", err)
	}
	defer st.Close()

	now := time.Now().UnixMilli()
	if err := st.Record(StreamMetricRow{
		RecordedAtMS:  now,
		SessionID:     "sess-1",
		Transport:     "lan_ws",
		CaptureMethod: "dxgi_cpu",
		Codec:         "h264",
		EncoderName:   "H264 Encoder MFT",
		HWEncode:      true,
		HWDecode:      true,
		Width:         1920,
		Height:        1080,
		FPSx10:        300,
		BitrateKBPS:   2500,
		CapMS:         4,
		VPMS:          2,
		EncMSx10:      38,
		NetRTTMS:      6,
		PolishFrames:  1,
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	rows, err := st.Recent(10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("Recent: len=%d err=%v", len(rows), err)
	}
	r := rows[0]
	if r.SessionID != "sess-1" || !r.HWEncode || r.Width != 1920 || r.PolishFrames != 1 {
		t.Fatalf("unexpected row: %+v", r)
	}
}
