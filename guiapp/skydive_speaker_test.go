package guiapp

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"path/filepath"
	"testing"
	"time"
)

func makeTestPCM16B64(samples int, val int16) string {
	buf := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(val))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func TestSkydiveSpeakerEnrollVerifyAndClear(t *testing.T) {
	tmp := t.TempDir()
	origPath := skydiveVoiceprintPathFn
	origEmbed := skydiveSpeakerEmbedFn
	t.Cleanup(func() {
		skydiveVoiceprintPathFn = origPath
		skydiveSpeakerEmbedFn = origEmbed
		skydiveSpeakerMu.Lock()
		skydiveSpeakerLoaded = false
		skydiveSpeakerEmbedding = nil
		skydiveSpeakerMu.Unlock()
	})
	skydiveVoiceprintPathFn = func(*App) (string, error) {
		return filepath.Join(tmp, skydiveVoiceprintFilename), nil
	}
	skydiveSpeakerMu.Lock()
	skydiveSpeakerLoaded = false
	skydiveSpeakerEmbedding = nil
	skydiveSpeakerMu.Unlock()

	mode := "owner"
	skydiveSpeakerEmbedFn = func(_ *App, _ []float32) ([]float32, error) {
		if mode == "owner" {
			return []float32{1, 0, 0, 0}, nil
		}
		return []float32{0, 1, 0, 0}, nil
	}

	app := &App{}
	if st := app.SkydiveSpeakerStatus(); st["enrolled"] != false {
		t.Fatalf("expected enrolled=false initially, got %+v", st)
	}
	// Enroll with 1s of 16kHz PCM.
	oneSec := makeTestPCM16B64(16000, 1000)
	if _, err := app.SkydiveEnrollSpeakerVoiceprint(oneSec, 16000); err != nil {
		t.Fatalf("enroll failed: %v", err)
	}
	if st := app.SkydiveSpeakerStatus(); st["enrolled"] != true {
		t.Fatalf("expected enrolled=true after enroll, got %+v", st)
	}
	// Matching speaker passes.
	res, err := app.SkydiveVerifySpeakerPCM(oneSec, 16000)
	if err != nil || res["matched"] != true || res["skipped"] != false {
		t.Fatalf("owner verify failed: res=%+v err=%v", res, err)
	}
	// Non-matching speaker is rejected.
	mode = "other"
	res, err = app.SkydiveVerifySpeakerPCM(oneSec, 16000)
	if err != nil || res["matched"] != false {
		t.Fatalf("other speaker should be rejected: res=%+v err=%v", res, err)
	}
	// Very short clip (<400ms, e.g. "停止") skips verification so control phrases never lock out.
	shortClip := makeTestPCM16B64(3200, 1000)
	res, err = app.SkydiveVerifySpeakerPCM(shortClip, 16000)
	if err != nil || res["matched"] != true || res["skipped"] != true {
		t.Fatalf("short clip should skip verify: res=%+v err=%v", res, err)
	}
	// Clear resets state.
	if err := app.SkydiveClearSpeakerVoiceprint(); err != nil {
		t.Fatalf("clear failed: %v", err)
	}
	if st := app.SkydiveSpeakerStatus(); st["enrolled"] != false {
		t.Fatalf("expected enrolled=false after clear, got %+v", st)
	}
}

func TestSkydiveCaptureModeAndPTT(t *testing.T) {
	origKey := skydivePTTKeyDownFn
	t.Cleanup(func() {
		skydivePTTKeyDownFn = origKey
		skydiveCaptureModeMu.Lock()
		skydiveCaptureMode = skydiveCaptureModeContinuous
		skydiveCaptureModeMu.Unlock()
	})
	log := newSkydiveEventLog()
	app := &App{ctx: context.Background(), testEmit: log.emit}
	if err := app.SkydiveSetCaptureMode("invalid"); err == nil {
		t.Fatal("expected error for invalid capture mode")
	}
	if err := app.SkydiveSetCaptureMode("ptt"); err != nil {
		t.Fatalf("set ptt failed: %v", err)
	}
	if got := app.SkydiveGetCaptureMode(); got != "ptt" {
		t.Fatalf("capture mode=%q, want ptt", got)
	}

	down := true
	skydivePTTKeyDownFn = func() bool { return down }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.skydivePTTLoop(ctx)
	}()
	time.Sleep(80 * time.Millisecond)
	down = false
	time.Sleep(80 * time.Millisecond)
	cancel()
	<-done

	evts := log.all("skydive:ptt")
	if len(evts) < 2 {
		t.Fatalf("expected at least 2 skydive:ptt transitions, got %v", evts)
	}
}

func TestSkydiveTrimSilenceAndObserveTimeoutRefused(t *testing.T) {
	// 1s leading silence + 0.6s active speech + 1s trailing silence at 16kHz.
	pcm := make([]float32, 16000+9600+16000)
	for i := 16000; i < 16000+9600; i++ {
		pcm[i] = 0.2
	}
	trimmed := skydiveTrimSilencePCM(pcm, 16000)
	if len(trimmed) >= len(pcm)-16000 || len(trimmed) < 9600 {
		t.Fatalf("unexpected trimmed length=%d (original=%d)", len(trimmed), len(pcm))
	}
	if !skydiveObserveRefused("skydive: observe timed out") {
		t.Fatal("observe timeout message must be refused so it is never cached or sent to the LLM")
	}
}
