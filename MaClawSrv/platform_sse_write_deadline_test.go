package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// The platform runtime answers one SSE response for the whole turn. The
// server write deadline is absolute, so a turn that works longer than
// WriteTimeout loses its connection in the middle of the answer: the frame
// write fails, the server cancels the request context, the turn ends as
// "cancelled" with no text, and the Hub reports the cut stream as
// "MaClawSrv runtime SSE read failed: unexpected EOF" (2026-12-10).
func TestPlatformSSEWriterOutlivesServerWriteTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler: withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sse := newPlatformSSEWriter(w)
			sse.WriteHeader()
			sse.WriteActivity("accepted", "")
			time.Sleep(400 * time.Millisecond)
			sse.WriteActivity("tool_done", "ripgrep")
			sse.WriteDone("answer", nil, nil, nil)
		})),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      150 * time.Millisecond,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	frames := readSSEDataFrames(t, resp.Body)
	if !containsFrame(frames, "tool_done") {
		t.Fatalf("the late frame never arrived: %v", frames)
	}
	if !containsFrame(frames, "done") {
		t.Fatalf("the done frame never arrived: %v", frames)
	}
}

// TestServerWriteTimeoutDropsTheLateFrameWithoutThePlatformWriter is the
// control: the same server, the same late frame, written without the
// platform writer. It proves the deadline - not the test - is what cuts the
// stream, so the fix above is what keeps it alive.
func TestServerWriteTimeoutDropsTheLateFrameWithoutThePlatformWriter(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler: withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			time.Sleep(400 * time.Millisecond)
			fmt.Fprint(w, "data: {\"status\":\"tool_done\"}\n\n")
		})),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      150 * time.Millisecond,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	var frames []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			frames = append(frames, strings.TrimPrefix(line, "data: "))
		}
	}
	if err := scanner.Err(); err == nil && len(frames) > 0 {
		t.Fatalf("the server write deadline did not cut the stream: %v", frames)
	}
}

func readSSEDataFrames(t *testing.T, body io.Reader) []string {
	t.Helper()
	scanner := bufio.NewScanner(body)
	var frames []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			frames = append(frames, strings.TrimPrefix(line, "data: "))
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("sse read: %v", err)
	}
	return frames
}

func containsFrame(frames []string, needle string) bool {
	for _, frame := range frames {
		if strings.Contains(frame, needle) {
			return true
		}
	}
	return false
}
