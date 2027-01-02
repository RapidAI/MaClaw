package desktop

import "testing"

func TestRunWorkDir(t *testing.T) {
	cases := []struct {
		bot, run, want string
	}{
		{"", "", "/home/desktop/work/main"},
		{"bot1", "", "/home/desktop/work/bot1"},
		{"bot:1", "run_0123456789abcdef", "/home/desktop/work/bot_1/0123456789ab"},
		{"..", "run_abc", "/home/desktop/work/main/abc"},
		{"bot1", "..", "/home/desktop/work/bot1"},
		{"../x", "a/b", "/home/desktop/work/.._x/a_b"},
	}
	for _, tc := range cases {
		if got := RunWorkDir(tc.bot, tc.run); got != tc.want {
			t.Fatalf("RunWorkDir(%q, %q) = %q, want %q", tc.bot, tc.run, got, tc.want)
		}
	}
}
