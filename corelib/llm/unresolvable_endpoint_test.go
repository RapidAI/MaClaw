package llm

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestIsUnresolvableEndpoint(t *testing.T) {
	if IsUnresolvableEndpoint(nil) {
		t.Fatal("a nil error is not an unresolvable endpoint")
	}
	nxdomain := &net.DNSError{Err: "no such host", Name: "codegen.qianxin-inc.cn", IsNotFound: true}
	if !IsUnresolvableEndpoint(nxdomain) {
		t.Fatal("an NXDOMAIN DNS error is an unresolvable endpoint")
	}
	wrapped := fmt.Errorf("Post \"https://codegen.qianxin-inc.cn/api/v1\": %w", nxdomain)
	if !IsUnresolvableEndpoint(wrapped) {
		t.Fatal("a wrapped NXDOMAIN error is an unresolvable endpoint")
	}
	text := errors.New("dial tcp: lookup codegen.qianxin-inc.cn on 8.8.8.8:53: no such host")
	if !IsUnresolvableEndpoint(text) {
		t.Fatal("a flattened no-such-host error is an unresolvable endpoint")
	}
	// A resolver timeout is transient: the name may well exist.
	timeout := &net.DNSError{Err: "i/o timeout", Name: "example.test", IsTimeout: true}
	if IsUnresolvableEndpoint(timeout) {
		t.Fatal("a resolver timeout is not an unresolvable endpoint")
	}
	if IsUnresolvableEndpoint(errors.New("connection refused")) {
		t.Fatal("a refused connection is not an unresolvable endpoint")
	}
	if IsUnresolvableEndpoint(&HTTPStatusError{StatusCode: 500, Body: []byte("boom")}) {
		t.Fatal("an HTTP error is not an unresolvable endpoint")
	}
}

func TestUserFacingErrorNamesAnUnresolvableEndpoint(t *testing.T) {
	err := fmt.Errorf("Post \"https://codegen.qianxin-inc.cn/api/v1\": %w",
		&net.DNSError{Err: "no such host", Name: "codegen.qianxin-inc.cn", IsNotFound: true})
	got := UserFacingError(err)
	if got != unresolvableEndpointMessage {
		t.Fatalf("UserFacingError = %q, want %q", got, unresolvableEndpointMessage)
	}
	if !strings.Contains(got, "无法解析") {
		t.Fatalf("message must name the cause: %q", got)
	}
	// The resolver address must not leak into the sentence the person reads.
	if strings.Contains(got, "8.8.8.8") || strings.Contains(got, "no such host") {
		t.Fatalf("message must not leak transport internals: %q", got)
	}
	// An ordinary error keeps its own wording.
	other := UserFacingError(errors.New("boom"))
	if other != "boom" {
		t.Fatalf("ordinary error changed: %q", other)
	}
}
