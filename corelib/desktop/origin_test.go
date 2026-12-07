package desktop

import "testing"

func TestDialableOrigin(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"127.0.0.1:18081", false},
		{"localhost:18081", false},
		{"LOCALHOST:18081", false},
		{"desktop.localhost:80", false},
		{"0.0.0.0:18081", false},
		{"[::1]:18081", false},
		{"", false},
		{"desktopd3.maclaw.top", true},
		{"desktopd3.maclaw.top:443", true},
		{"192.168.1.166:18081", true},
		{"10.0.0.5:18081", true},
	}
	for _, tc := range cases {
		if got := DialableOrigin(tc.raw); got != tc.want {
			t.Fatalf("DialableOrigin(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
