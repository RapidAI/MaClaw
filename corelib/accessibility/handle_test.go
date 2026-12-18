package accessibility

import "testing"

func TestWindowHandleHexKeepsTheHighBits(t *testing.T) {
	const id = uint64(0x180000001)
	if got := WindowHandleHex(id); got != "180000001" {
		t.Fatalf("hex = %q", got)
	}
}
