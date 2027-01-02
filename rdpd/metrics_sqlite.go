package rdpd

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

// StreamMetricRow maps 1:1 to the strongly-typed SQLite rdpd_stream_metrics table
// (no JSON blobs, compliant with AGENTS.md storage rules).
type StreamMetricRow struct {
	RecordedAtMS   int64
	SessionID      string
	Transport      string // lan_ws | webrtc_p2p | hub_relay
	CaptureMethod  string // dxgi_zc | dxgi_cpu | gdi_dib | printwindow
	Codec          string // h264 | hevc | av1
	EncoderName    string
	HWEncode       bool
	HWDecode       bool
	Width          int
	Height         int
	FPSx10         int
	BitrateKBPS    int
	CapMS          int64
	VPMS           int64
	EncMSx10       int
	NetRTTMS       int64
	InflightFrames int
	PolishFrames   int
}

const rdpdMetricsSchema = `
CREATE TABLE IF NOT EXISTS rdpd_stream_metrics (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    recorded_at_ms  INTEGER NOT NULL,
    session_id      TEXT    NOT NULL,
    transport       TEXT    NOT NULL,
    capture_method  TEXT    NOT NULL,
    codec           TEXT    NOT NULL,
    encoder_name    TEXT    NOT NULL,
    hw_encode       INTEGER NOT NULL,
    hw_decode       INTEGER NOT NULL,
    width           INTEGER NOT NULL,
    height          INTEGER NOT NULL,
    fps_x10         INTEGER NOT NULL,
    bitrate_kbps    INTEGER NOT NULL,
    cap_ms          INTEGER NOT NULL,
    vp_ms           INTEGER NOT NULL,
    enc_ms_x10      INTEGER NOT NULL,
    net_rtt_ms      INTEGER NOT NULL,
    inflight_frames INTEGER NOT NULL,
    polish_frames   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_rdpd_metrics_time ON rdpd_stream_metrics(recorded_at_ms);
`

// MetricsStore persists MRDP/3 telemetry rows in SQLite.
type MetricsStore struct {
	mu sync.Mutex
	db *sql.DB
}

// OpenMetricsStore opens or creates the SQLite metrics database at dbPath.
func OpenMetricsStore(dbPath string) (*MetricsStore, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("rdpd: empty metrics db path")
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA busy_timeout=3000;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(rdpdMetricsSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &MetricsStore{db: db}, nil
}

// Record inserts one strongly-typed telemetry sample.
func (s *MetricsStore) Record(r StreamMetricRow) error {
	if s == nil || s.db == nil {
		return nil
	}
	hwEnc, hwDec := 0, 0
	if r.HWEncode {
		hwEnc = 1
	}
	if r.HWDecode {
		hwDec = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO rdpd_stream_metrics (
			recorded_at_ms, session_id, transport, capture_method, codec, encoder_name,
			hw_encode, hw_decode, width, height, fps_x10, bitrate_kbps,
			cap_ms, vp_ms, enc_ms_x10, net_rtt_ms, inflight_frames, polish_frames
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RecordedAtMS, r.SessionID, r.Transport, r.CaptureMethod, r.Codec, r.EncoderName,
		hwEnc, hwDec, r.Width, r.Height, r.FPSx10, r.BitrateKBPS,
		r.CapMS, r.VPMS, r.EncMSx10, r.NetRTTMS, r.InflightFrames, r.PolishFrames,
	)
	return err
}

// Recent returns up to limit newest rows ordered newest-first.
func (s *MetricsStore) Recent(limit int) ([]StreamMetricRow, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(
		`SELECT recorded_at_ms, session_id, transport, capture_method, codec, encoder_name,
			hw_encode, hw_decode, width, height, fps_x10, bitrate_kbps,
			cap_ms, vp_ms, enc_ms_x10, net_rtt_ms, inflight_frames, polish_frames
		 FROM rdpd_stream_metrics ORDER BY id DESC LIMIT ?`, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StreamMetricRow
	for rows.Next() {
		var r StreamMetricRow
		var hwEnc, hwDec int
		if err := rows.Scan(
			&r.RecordedAtMS, &r.SessionID, &r.Transport, &r.CaptureMethod, &r.Codec, &r.EncoderName,
			&hwEnc, &hwDec, &r.Width, &r.Height, &r.FPSx10, &r.BitrateKBPS,
			&r.CapMS, &r.VPMS, &r.EncMSx10, &r.NetRTTMS, &r.InflightFrames, &r.PolishFrames,
		); err != nil {
			return nil, err
		}
		r.HWEncode = hwEnc != 0
		r.HWDecode = hwDec != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// Close closes the underlying SQLite connection.
func (s *MetricsStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}
