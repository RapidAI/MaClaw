package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckMbotCookieCSRF(t *testing.T) {
	newReq := func(method, target string, headers map[string]string) *http.Request {
		req := httptest.NewRequest(method, target, nil)
		req.Host = "hub.example.com"
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return req
	}

	cases := []struct {
		name string
		req  *http.Request
		want bool
	}{
		{
			name: "GET always allowed",
			req:  newReq(http.MethodGet, "/api/v1/bots", map[string]string{"Sec-Fetch-Site": "cross-site"}),
			want: true,
		},
		{
			name: "same-origin POST allowed",
			req:  newReq(http.MethodPost, "/api/v1/bots", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://hub.example.com"}),
			want: true,
		},
		{
			name: "cross-site Sec-Fetch-Site rejected",
			req:  newReq(http.MethodPost, "/api/v1/bots", map[string]string{"Sec-Fetch-Site": "cross-site"}),
			want: false,
		},
		{
			name: "mismatched Origin rejected",
			req:  newReq(http.MethodPost, "/api/v1/bots", map[string]string{"Origin": "https://evil.example.com"}),
			want: false,
		},
		{
			name: "null Origin rejected",
			req:  newReq(http.MethodDelete, "/api/v1/bots/1", map[string]string{"Origin": "null"}),
			want: false,
		},
		{
			name: "mismatched Referer rejected",
			req:  newReq(http.MethodPatch, "/api/v1/bots/1", map[string]string{"Referer": "https://evil.example.com/attack"}),
			want: false,
		},
		{
			name: "same-host X-Forwarded-Host allowed",
			req:  newReq(http.MethodPost, "/api/v1/bots", map[string]string{"X-Forwarded-Host": "app.corp.local", "Origin": "https://app.corp.local"}),
			want: true,
		},
		{
			name: "cross-scheme http Origin to https request rejected",
			req:  newReq(http.MethodPost, "/api/v1/bots", map[string]string{"X-Forwarded-Host": "localhost", "X-Forwarded-Proto": "https", "Origin": "http://localhost"}),
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkMbotCookieCSRF(tc.req); got != tc.want {
				t.Fatalf("checkMbotCookieCSRF() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNormalizeOriginHost(t *testing.T) {
	cases := []struct {
		host    string
		isHTTPS bool
		want    string
	}{
		{host: "localhost:443", isHTTPS: true, want: "localhost"},
		{host: "localhost:80", isHTTPS: false, want: "localhost"},
		{host: "localhost:8443", isHTTPS: true, want: "localhost:8443"},
		{host: "localhost:443", isHTTPS: false, want: "localhost:443"},
		{host: "[::1]:443", isHTTPS: true, want: "[::1]"},
	}
	for _, tc := range cases {
		if got := normalizeOriginHost(tc.host, tc.isHTTPS); got != tc.want {
			t.Errorf("normalizeOriginHost(%q, %v) = %q, want %q", tc.host, tc.isHTTPS, got, tc.want)
		}
	}
}
