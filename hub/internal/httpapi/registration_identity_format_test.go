package httpapi

import "testing"

// A scheme-qualified identity ("mail:someone@example.com") is not a valid
// address, but reporting it as a plain invalid email hides the cause. The
// registration endpoints must distinguish the two so the client can tell the
// operator what to fix.
func TestRegistrationContactEmailErrorDistinguishesPrefixedIdentity(t *testing.T) {
	prefixed := []string{
		"mail:121438331@qq.com",
		"MAIL:someone@example.com",
		"tel:13800138000",
		"phone:13800138000",
	}
	for _, value := range prefixed {
		if !looksLikePrefixedRegistrationIdentity(value) {
			t.Fatalf("expected %q to be detected as a prefixed identity", value)
		}
		code, message := registrationContactEmailError(value)
		if code != "INVALID_IDENTITY_FORMAT" {
			t.Fatalf("registrationContactEmailError(%q) code = %q, want INVALID_IDENTITY_FORMAT", value, code)
		}
		if message != "User ID contains an unexpected prefix" {
			t.Fatalf("registrationContactEmailError(%q) message = %q", value, message)
		}
	}

	plain := []string{
		"someone@example.com",
		"user+tag@example.com",
		"missing-domain@example",
		"User <user@example.com>",
		"someone@example.com\r\nBcc: victim@example.com",
	}
	for _, value := range plain {
		if looksLikePrefixedRegistrationIdentity(value) {
			t.Fatalf("did not expect %q to be detected as a prefixed identity", value)
		}
		code, message := registrationContactEmailError(value)
		if code != "INVALID_EMAIL" {
			t.Fatalf("registrationContactEmailError(%q) code = %q, want INVALID_EMAIL", value, code)
		}
		if message != "Valid email is required" {
			t.Fatalf("registrationContactEmailError(%q) message = %q", value, message)
		}
	}
}
