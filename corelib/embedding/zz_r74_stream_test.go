package embedding

// TEMPORARY PROBE (round 74): pure sequential-stream bandwidth, to know
// whether the forward's ~14 GB/s is a machine ceiling or a kernel pattern.

import (
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

func TestZZR74StreamBandwidth(t *testing.T) {
	buf := make([]byte, 440<<20)
	for i := range buf {
		buf[i] = byte(i)
	}
	touch := func(b []byte) uint64 {
		var s uint64
		for _, v := range b {
			s += uint64(v)
		}
		return s
	}
	_ = touch(buf[:1<<20])
	for _, nw := range []int{1, 2, 4, 8, 12, 16} {
		var ds []time.Duration
		for rep := 0; rep < 12; rep++ {
			var wg sync.WaitGroup
			chunk := len(buf) / nw
			var acc []uint64
			for i := 0; i < nw; i++ {
				lo, hi := i*chunk, (i+1)*chunk
				if i == nw-1 {
					hi = len(buf)
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					s := touch(buf[lo:hi])
					acc = append(acc, s)
				}()
			}
			t0 := time.Now()
			wg.Wait()
			ds = append(ds, time.Since(t0))
			_ = acc
		}
		t.Logf("R74 stream nw=%2d median=%.2f ms  %.1f GB/s", nw, float64(zzR74Med(ds).Microseconds())/1000, float64(len(buf))/float64(zzR74Med(ds).Nanoseconds())*1e9)
	}
	t.Logf("R74 pool workers=%d", tensor.PoolWorkers())
}
