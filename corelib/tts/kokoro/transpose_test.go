package kokoro

import "testing"

func TestTransposeChannelTimeMatchesScalar(t *testing.T) {
	shapes := [][2]int{{16, 64}, {16, 70}, {128, 200}, {24, 80}, {22, 80}, {512, 65}, {8, 16}, {128, 8192}, {128, 8257}, {256, 4096}}
	for _, s := range shapes {
		channels, T := s[0], s[1]
		x := make([]float32, channels*T)
		for i := range x {
			x[i] = float32(i%97) - 40
		}
		got := make([]float32, channels*T)
		want := make([]float32, channels*T)
		transposeChannelTime(got, x, channels, T)
		for c := 0; c < channels; c++ {
			for tt := 0; tt < T; tt++ {
				want[tt*channels+c] = x[c*T+tt]
			}
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("channels=%d T=%d at %d got %v want %v", channels, T, i, got[i], want[i])
			}
		}
	}
}
