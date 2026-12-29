package httpapi

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/llmpool"
)

func TestReadLLMEndpointBodyGzipAndErrors(t *testing.T) {
	payload := []byte(`{"model":"auto","input":"` + strings.Repeat("hub ingress gzip ", 100) + `"}`)
	gz, ok := llmpool.CompressRequestBodyGzip(payload)
	if !ok {
		t.Fatal("expected payload to compress")
	}

	// Valid gzip body
	req := httptest.NewRequest(http.MethodPost, "/api/llm/v1/responses", bytes.NewReader(gz))
	req.Header.Set("Content-Encoding", "gzip")
	rr := httptest.NewRecorder()
	got, ok := readLLMEndpointBody(rr, req)
	if !ok || !bytes.Equal(got, payload) {
		t.Fatalf("readLLMEndpointBody gzip: ok=%v code=%d len=%d", ok, rr.Code, len(got))
	}

	// Unsupported encoding -> 415
	badEncReq := httptest.NewRequest(http.MethodPost, "/api/llm/v1/responses", bytes.NewReader(payload))
	badEncReq.Header.Set("Content-Encoding", "zstd")
	rr = httptest.NewRecorder()
	if _, ok := readLLMEndpointBody(rr, badEncReq); ok || rr.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("unsupported encoding: ok=%v code=%d, want false/415", ok, rr.Code)
	}

	// Corrupt gzip -> 400
	badGzReq := httptest.NewRequest(http.MethodPost, "/api/llm/v1/chat/completions", bytes.NewReader(payload))
	badGzReq.Header.Set("Content-Encoding", "gzip")
	rr = httptest.NewRecorder()
	if _, ok := readLLMEndpointBody(rr, badGzReq); ok || rr.Code != http.StatusBadRequest {
		t.Fatalf("corrupt gzip: ok=%v code=%d, want false/400", ok, rr.Code)
	}

	// Zip-bomb exceeding 10MB limit -> 413
	var bomb bytes.Buffer
	zw := gzip.NewWriter(&bomb)
	chunk := bytes.Repeat([]byte("A"), 1<<20)
	for i := 0; i < 11; i++ {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	bombReq := httptest.NewRequest(http.MethodPost, "/api/llm/v1/responses", bytes.NewReader(bomb.Bytes()))
	bombReq.Header.Set("Content-Encoding", "gzip")
	rr = httptest.NewRecorder()
	if _, ok := readLLMEndpointBody(rr, bombReq); ok || rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("zip-bomb: ok=%v code=%d, want false/413", ok, rr.Code)
	}
}

func TestHubLLMEndpointsAdvertiseGzipRequestEncoding(t *testing.T) {
	settings := &testSystemSettingsRepo{}
	handlers := []struct {
		name    string
		method  string
		path    string
		handler http.HandlerFunc
	}{
		{"status", http.MethodGet, "/api/llm/service/status", GetLLMServiceStatusHandler(nil, settings, nil)},
		{"account", http.MethodGet, "/api/llm/service/account", GetLLMServiceAccountHandler(nil, settings, nil)},
		{"chat_completions", http.MethodPost, "/api/llm/v1/chat/completions", LLMV1ChatCompletionsHandler(nil, settings, nil)},
		{"responses", http.MethodPost, "/api/llm/v1/responses", LLMV1ResponsesHandler(nil, settings, nil)},
	}
	for _, tc := range handlers {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rr := httptest.NewRecorder()
			tc.handler.ServeHTTP(rr, req)
			if !llmpool.HeaderSupportsGzipRequestEncoding(rr.Header()) {
				t.Fatalf("%s missing %s: gzip header (got %q)", tc.path, llmpool.RequestEncodingHeader, rr.Header().Get(llmpool.RequestEncodingHeader))
			}
		})
	}
}
