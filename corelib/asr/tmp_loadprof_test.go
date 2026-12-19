package asr

import (
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTmpLoadProfile(t *testing.T) {
	modelPath := filepath.Join("..", "..", "sensevoice-small-q8.gguf")
	for i := 0; i < 3; i++ {
		t0 := time.Now()
		m, err := NewSenseVoice(modelPath)
		if err != nil {
			t.Skip(err)
		}
		el := time.Since(t0)
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		t.Logf("load %d=%v heapAlloc=%.1fMB", i, el, float64(ms.HeapAlloc)/1e6)
		m.Close()
	}
}
