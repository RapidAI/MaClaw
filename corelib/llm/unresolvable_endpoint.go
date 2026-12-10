package llm

import (
	"errors"
	"net"
	"strings"
)

// IsUnresolvableEndpoint reports that the endpoint's host name does not
// resolve at all. A DNS NXDOMAIN is not a transient outage: the name either
// does not exist for this machine (a LAN-only domain reached from a cloud
// box, for example) or the resolver is answering for a different network.
// Waiting cannot fix it, so a caller that only knows "the endpoint failed"
// must not sit in a retry loop for it.
//
// The typed net.DNSError case is authoritative. The text fallback exists
// because a proxy or a transport can flatten the error into a plain string
// before the loop sees it.
func IsUnresolvableEndpoint(err error) bool {
	if err == nil {
		return false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		// IsNotFound is the NXDOMAIN case. A temporary DNS failure (a
		// resolver timeout) is not: that one can clear on its own.
		return dnsErr.IsNotFound
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "no such host")
}
