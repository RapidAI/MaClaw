package embedding

import (
	"encoding/binary"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/embedding/tensor"
)

func TestPackMetalQ8StoresKThenN(t *testing.T) {
	const (
		n0 = 4
		n1 = 4
		K  = 64
	)
	mk := func(rows int, tag byte) *tensor.Q8Tensor {
		nb := K / 32
		data := make([]byte, rows*nb*34)
		for r := 0; r < rows; r++ {
			for b := 0; b < nb; b++ {
				blk := data[(r*nb+b)*34 : (r*nb+b+1)*34]
				binary.LittleEndian.PutUint16(blk[:2], 0x3c00) // f16 1
				for k := 0; k < 32; k++ {
					blk[2+k] = tag + byte(r) + byte(b*32+k)
				}
			}
		}
		return &tensor.Q8Tensor{Rows: rows, Cols: K, Data: data}
	}
	a, b := mk(n0, 0), mk(n1, 100)
	N := n0 + n1
	qa := make([]byte, N*K)
	sa := make([]float32, N*(K/32))
	qb, sf, err := packMetalQ8(qa, sa, a, b)
	if err != nil {
		t.Fatal(err)
	}
	if qb != N*K || sf != N*(K/32) {
		t.Fatalf("consumed qs=%d scales=%d", qb, sf)
	}
	for n := 0; n < N; n++ {
		tag := byte(0)
		row := n
		if n >= n0 {
			tag, row = 100, n-n0
		}
		for k := 0; k < K; k++ {
			if got, want := qa[k*N+n], tag+byte(row)+byte(k); got != want {
				t.Fatalf("qa[k=%d][n=%d]=%d want %d", k, n, got, want)
			}
		}
		for b := 0; b < K/32; b++ {
			if sa[n*(K/32)+b] != 1 {
				t.Fatalf("scale n=%d b=%d = %g", n, b, sa[n*(K/32)+b])
			}
		}
	}
}
