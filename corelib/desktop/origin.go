package desktop

import (
	"net"
	"strings"
)

// DialableOrigin reports whether a published desktop origin can be dialed
// from the Hub.
//
// Loopback, unspecified, and localhost literally mean "the dialer itself":
// an intranet desktopd publishes such an address on purpose and expects the
// Hub to rewrite it onto the node tunnel first. Handing the raw address out
// makes the proxy dial the Hub's own port - another desktopd that answers
// 502 for every key it does not host.
//
// The Hub's picture gate and the admin page's diagnosis share this rule, so
// one change moves both. A node's virtual host is not an address at all:
// the tunnel carries it, and the rule must not refuse it.
func DialableOrigin(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return !ip.IsLoopback() && !ip.IsUnspecified()
}
