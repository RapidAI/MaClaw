package kokoro

import "testing"

func resizeChannelTimeScalar(x []float32, channels, inT, outT int) []float32 {
	out := make([]float32, channels*outT)
	if inT <= 0 {
		return out
	}
	if outT == 1 {
		for c := 0; c < channels; c++ {
			out[c] = x[c*inT]
		}
		return out
	}
	for c := 0; c < channels; c++ {
		for t := 0; t < outT; t++ {
			pos := float64(t) * float64(inT-1) / float64(outT-1)
			lo := int(pos)
			if lo >= inT-1 {
				out[c*outT+t] = x[c*inT+inT-1]
				continue
			}
			frac := float32(pos - float64(lo))
			out[c*outT+t] = x[c*inT+lo]*(1-frac) + x[c*inT+lo+1]*frac
		}
	}
	return out
}

func TestResizeChannelTimeMatchesScalar(t *testing.T) {
	shapes := [][3]int{
		{1, 1, 1},
		{1, 1, 8},
		{2, 2, 1},
		{3, 5, 5},
		{4, 7, 13},
		{8, 9, 4},
		{16, 20, 100},
		{128, 64, 65},
		{128, 41280, 41281},
		{256, 6879, 6880},
	}
	for _, s := range shapes {
		channels, inT, outT := s[0], s[1], s[2]
		x := make([]float32, channels*inT)
		for i := range x {
			x[i] = float32(int(i%97)-40) * 0.03
		}
		got := resizeChannelTime(x, channels, inT, outT)
		want := resizeChannelTimeScalar(x, channels, inT, outT)
		if len(got) != len(want) {
			t.Fatalf("%v len %d vs %d", s, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%v sample %d got %g want %g", s, i, got[i], want[i])
			}
		}
	}
	// inT <= 0 still returns a zero buffer.
	zeros := resizeChannelTime(nil, 3, 0, 4)
	if len(zeros) != 12 {
		t.Fatalf("empty input len %d", len(zeros))
	}
	for i, v := range zeros {
		if v != 0 {
			t.Fatalf("empty input sample %d = %g", i, v)
		}
	}
}

func TestGeneratorSourceRejectsBadSpectrum(t *testing.T) {
	var m Model
	if _, err := m.generatorSourceForStage([]float32{1, 2, 3}, 4, 8, nil, 0); err == nil {
		t.Fatal("expected a length error")
	}
	if _, err := m.generatorSourceForStage(make([]float32, 22), 4, 0, nil, 0); err == nil {
		t.Fatal("expected a channel error")
	}
}

func TestFloat32Overlaps(t *testing.T) {
	if float32Overlaps(nil, []float32{1}) || float32Overlaps([]float32{1}, nil) {
		t.Fatal("empty slices overlap")
	}
	a := []float32{1, 2, 3, 4}
	b := []float32{1, 2, 3, 4}
	if float32Overlaps(a, b) {
		t.Fatal("distinct buffers overlap")
	}
	if !float32Overlaps(a, a[1:3]) || !float32Overlaps(a[1:], a[:3]) {
		t.Fatal("shared storage was missed")
	}
	if float32Overlaps(a[:2], a[2:]) {
		t.Fatal("adjacent slices overlap")
	}
}

func TestGeneratorResBlockIntoRejectsLength(t *testing.T) {
	var m Model
	if err := m.generatorAdaINResBlock1Into(make([]float32, 3), make([]float32, 4), 1, 4, nil, "missing"); err == nil {
		t.Fatal("expected a length error")
	}
	dst := make([]float32, 4)
	x := make([]float32, 4)
	if err := m.generatorAdaINResBlock1Temps(dst, x, make([]float32, 3), make([]float32, 4), 1, 4, nil, "missing"); err == nil {
		t.Fatal("expected a scratch length error")
	}
}
