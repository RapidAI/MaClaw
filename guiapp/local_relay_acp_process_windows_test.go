//go:build windows

package guiapp

import (
	"strings"
	"testing"
)

func TestQuoteWindowsCmdArgQuotesMetaChars(t *testing.T) {
	for _, arg := range []string{"a&b", "a|b", "a>b", "a<b", "a^b", "a(b)", "a;b", "a,b", "a%PATH%", "a!b", "a b"} {
		got := quoteWindowsCmdArg(arg)
		if !strings.HasPrefix(got, "\"") || !strings.HasSuffix(got, "\"") {
			t.Fatalf("quoteWindowsCmdArg(%q) = %q, want quoted", arg, got)
		}
	}
	for _, arg := range []string{"acp", "/path/to/agent"} {
		if got := quoteWindowsCmdArg(arg); got != arg {
			t.Fatalf("quoteWindowsCmdArg(%q) = %q, want unchanged", arg, got)
		}
	}
	if got := quoteWindowsCmdArg(""); got != "\"\"" {
		t.Fatalf("quoteWindowsCmdArg(empty) = %q", got)
	}
}
