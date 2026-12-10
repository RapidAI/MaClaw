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

const (
	// The server write deadline is absolute: it starts when the request
	// headers are read and writing frames does not move it. The test lets
	// the handler write its first frames well inside the window and then
	// waits past it for the late frame. The margins are wide enough that a
	// loaded machine cannot turn the early write into the late one.
	sseTestWriteTimeout = 250 * time.Millisecond
	sseTestLateWrite    = 800 * time.Millisecond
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
			time.Sleep(sseTestLateWrite)
			sse.WriteActivity("tool_done", "ripgrep")
			sse.WriteDone("answer", nil, nil, nil)
		})),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      sseTestWriteTimeout,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	frames, readErr := readSSEDataFrames(resp.Body)
	if !containsFrame(frames, "tool_done") {
		t.Fatalf("the late frame never arrived (read error: %v): %v", readErr, frames)
	}
	if !containsFrame(frames, "done") {
		t.Fatalf("the done frame never arrived (read error: %v): %v", readErr, frames)
	}
}

// TestServerWriteTimeoutDropsTheLateFrameWithoutThePlatformWriter is the
// control: the same server, the same early and late frames, written without
// the platform writer. The early frame proves the stream was alive when the
// handler went to sleep, so the missing late frame can only be the write
// deadline - which is exactly what the fix above has to keep from happening.
func TestServerWriteTimeoutDropsTheLateFrameWithoutThePlatformWriter(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler: withRequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)
			fmt.Fprint(w, "data: {\"status\":\"accepted\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(sseTestLateWrite)
			fmt.Fprint(w, "data: {\"status\":\"tool_done\"}\n\n")
		})),
		ReadHeaderTimeout: time.Second,
		WriteTimeout:      sseTestWriteTimeout,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Get("http://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	frames, _ := readSSEDataFrames(resp.Body)
	if !containsFrame(frames, "accepted") {
		t.Fatalf("the early frame never arrived, so the control proves nothing: %v", frames)
	}
	if containsFrame(frames, "tool_done") {
		t.Fatalf("the server write deadline did not cut the stream: %v", frames)
	}
}

func readSSEDataFrames(body io.Reader) ([]string, error) {
	scanner := bufio.NewScanner(body)
	var frames []string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			frames = append(frames, strings.TrimPrefix(line, "data: "))
		}
	}
	return frames, scanner.Err()
}

func containsFrame(frames []string, needle string) bool {
	for _, frame := range frames {
		if strings.Contains(frame, needle) {
			return true
		}
	}
	return false
}
