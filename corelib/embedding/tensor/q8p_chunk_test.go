package tensor

import "testing"

// TestQ8PChunkSize pins the work-stealing chunk policy. Short shapes used to
// get chunk=1 and re-read each 32-column weight panel from L3 for every row
// group; the raised small chunk keeps the panel in L1/L2 across adjacent row
// groups, while big totals keep the original large chunk.
func TestQ8PChunkSize(t *testing.T) {
	cases := []struct {
		name      string
		total, nw int
		want      int
	}{
		{"short qkv (M=26, 128 panels x 7 groups)", 896, 12, 4},
		{"short ffn (M=26, 96 panels x 7 groups)", 672, 12, 4},
		{"short o/down (M=26, 32 panels x 7 groups)", 224, 12, 4},
		{"long qkv (M=377)", 128 * 95, 12, 15},
		{"long ffn (M=377)", 96 * 95, 12, 11},
		{"long o/down (M=377)", 32 * 95, 12, 4},
		{"tiny total keeps chunk 1", 48, 12, 1},
		{"balance cap limits raise", 120, 12, 2},
	}
	for _, c := range cases {
		if got := q8pChunkSize(c.total, c.nw); got != c.want {
			t.Errorf("%s: q8pChunkSize(%d, %d) = %d, want %d", c.name, c.total, c.nw, got, c.want)
		}
	}
}
