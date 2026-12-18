package guiapp

import (
	"bytes"
	"strings"
	"testing"
)

// TestCodegraphOutputSinkBoundsRetention pins the capture cap: a command that
// floods stdout/stderr must not grow the buffer without bound, and Write must
// still report the full length so the pipe keeps draining.
func TestCodegraphOutputSinkBoundsRetention(t *testing.T) {
	const limit = 64
	sink := &codegraphOutputSink{max: limit}
	chunk := bytes.Repeat([]byte("x"), 1024)
	for i := 0; i < 1000; i++ {
		n, err := sink.Write(chunk)
		if err != nil || n != len(chunk) {
			t.Fatalf("Write #%d = (%d, %v), want (%d, nil)", i, n, err, len(chunk))
		}
	}
	if len(sink.buf) != limit {
		t.Fatalf("retained %d bytes, want %d", len(sink.buf), limit)
	}
	if got := sink.String(); got != strings.Repeat("x", limit) {
		t.Fatalf("captured content changed: len=%d", len(got))
	}

	small := &codegraphOutputSink{max: limit}
	if _, err := small.Write([]byte("hello")); err != nil {
		t.Fatalf("small Write err = %v", err)
	}
	if small.String() != "hello" {
		t.Fatalf("small capture = %q, want %q", small.String(), "hello")
	}
}

// TestCodegraphCommandOutputLimitLeavesNavigationCapHeadroom keeps the capture
// cap well above the navigation output cap so truncation stays a display
// concern and never drops a heading the accept check needs.
func TestCodegraphCommandOutputLimitLeavesNavigationCapHeadroom(t *testing.T) {
	if codegraphCommandOutputLimit < 24000*4 {
		t.Fatalf("codegraphCommandOutputLimit = %d, want >= %d", codegraphCommandOutputLimit, 24000*4)
	}
}
