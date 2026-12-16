package httpapi

import (
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/config"
)

const trustedProxiesEnv = "MACLAW_TRUSTED_PROXIES"

type trustedProxyEntry struct {
	ip      net.IP
	network *net.IPNet
}

func parseTrustedProxies(raw string) []trustedProxyEntry {
	var entries []trustedProxyEntry
	for _, part := range strings.Split(raw, ",") {
		token := strings.TrimSpace(part)
		if token == "" {
			continue
		}
		if strings.Contains(token, "/") {
			if _, network, err := net.ParseCIDR(token); err == nil {
				entries = append(entries, trustedProxyEntry{network: network})
			}
			continue
		}
		if ip := net.ParseIP(token); ip != nil {
			entries = append(entries, trustedProxyEntry{ip: ip})
		}
	}
	return entries
}

func isTrustedProxyIP(ip net.IP, entries []trustedProxyEntry) bool {
	if ip == nil {
		return false
	}
	// A reverse proxy colocated on the same host connects from loopback.
	if ip.IsLoopback() {
		return true
	}
	for _, entry := range entries {
		if entry.network != nil {
			if entry.network.Contains(ip) {
				return true
			}
			continue
		}
		if entry.ip.Equal(ip) {
			return true
		}
	}
	return false
}

func remoteAddrHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return strings.TrimSpace(host)
	}
	return strings.TrimSpace(r.RemoteAddr)
}

// clientIPFromRequest resolves the caller IP used for auditing and rate
// limiting. Forwarding headers are only honoured when the direct peer is a
// loopback address or is listed in MACLAW_TRUSTED_PROXIES, otherwise any client
// could forge its own rate-limit key. X-Forwarded-For is walked from right to
// left so the right-most address appended by our trusted proxy wins over
// client-supplied entries.
func clientIPFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}

	remoteHost := remoteAddrHost(r)
	remoteIP := net.ParseIP(remoteHost)
	trusted := parseTrustedProxies(os.Getenv(trustedProxiesEnv))
	if remoteIP == nil || !isTrustedProxyIP(remoteIP, trusted) {
		if remoteIP != nil {
			return remoteIP.String()
		}
		return remoteHost
	}

	if forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		parts := strings.Split(forwarded, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			candidate := strings.TrimSpace(parts[i])
			if candidate == "" {
				continue
			}
			ip := net.ParseIP(candidate)
			if ip == nil {
				// Malformed chain: do not trust anything further upstream.
				return remoteIP.String()
			}
			if isTrustedProxyIP(ip, trusted) {
				continue
			}
			return ip.String()
		}
	}

	if realIP := strings.TrimSpace(r.Header.Get("X-Real-IP")); realIP != "" {
		if ip := net.ParseIP(realIP); ip != nil {
			return ip.String()
		}
	}

	return remoteIP.String()
}

func requestHAFQDNHint(r *http.Request) string {
	if r == nil {
		return ""
	}
	candidates := []string{
		strings.TrimSpace(r.Header.Get("X-Forwarded-Host")),
		strings.TrimSpace(r.Header.Get("X-Original-Host")),
		strings.TrimSpace(r.Host),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		parts := strings.Split(candidate, ",")
		for _, part := range parts {
			if fqdn := config.NormalizeHAFQDN(part); fqdn != "" {
				return fqdn
			}
		}
	}
	return ""
}
