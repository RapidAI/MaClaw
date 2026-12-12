package desktopbot

import "testing"

// The modal particle on a confirmation does not turn it into work. The
// person wrote 「继续呀」 — a request to go on — and the table has to read it
// as one, or the word becomes a task of its own.
func TestBareConfirmationReadsTheModalParticle(t *testing.T) {
	for _, yes := range []string{"继续呀", "继续啊", "接着呀", "接着啊", "继续吧"} {
		if _, ok := DetectBareConfirmation(yes); !ok {
			t.Fatalf("bare confirmation missed: %q", yes)
		}
	}
	for _, no := range []string{"继续做那件事", "继续训练分类头", "接着再写一版"} {
		if _, ok := DetectBareConfirmation(no); ok {
			t.Fatalf("work read as a bare confirmation: %q", no)
		}
	}
}
