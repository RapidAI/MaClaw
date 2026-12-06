package desktopenv

import "testing"

// The GUI DesktopEnvPanel (desktopEnvErrorText) maps these sentinel texts to
// localized messages by exact match. Changing a wording here silently degrades
// the panel to raw English — pin the strings.
func TestEnrollSentinelStringsMatchFrontendMapping(t *testing.T) {
	cases := map[error]string{
		ErrCodeRequired: "enrollment code is required",
		ErrCodeInvalid:  "enrollment code is invalid",
		ErrCodeExpired:  "enrollment code has expired",
		ErrCodeUsed:     "enrollment code has already been used",
		ErrCodeAccount:  "enrollment code is bound to another account",
	}
	for err, want := range cases {
		if err == nil {
			t.Fatal("nil sentinel in cases")
		}
		if err.Error() != want {
			t.Errorf("sentinel %q drifted, want %q", err.Error(), want)
		}
	}
}
