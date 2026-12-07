package desktopd

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
)

// redroidDNSServers reads the resolvers the redroid containers are created
// with. DESKTOPD_DNS_SERVERS is a comma separated list of IPv4 addresses.
// Empty leaves docker's default alone.
//
// A redroid container has no /etc/resolv.conf of its own, so a name cannot
// be resolved inside it unless the resolvers are named. This is the
// container's own resolver; the Android system resolver is a different
// thing. netd takes its servers from the image's static ethernet
// configuration (8.8.8.8 in the redroid image) and does not read this file,
// so a change here does not change what Android resolves. The device's
// browser reaches the network through the system proxy instead, which
// desktopd writes after boot.
func (s *Service) redroidDNSServers() []string {
	raw := strings.TrimSpace(os.Getenv("DESKTOPD_DNS_SERVERS"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		parsed := net.ParseIP(part)
		if parsed == nil || parsed.To4() == nil {
			log.Printf("[desktopd] redroid dns: %q is not an ipv4 address, skipped", part)
			continue
		}
		out = append(out, part)
	}
	return out
}

// applyRedroidDNS writes the resolver list into a container that is already
// up. docker writes /etc/resolv.conf when it creates a container, so a
// container created before the resolvers were configured has none and keeps
// none until it is recreated. Writing the file repairs that without a
// rebuild.
//
// A failure here is logged and swallowed: a missing resolver inside the
// container must not fail the desktop open.
func (s *Service) applyRedroidDNS(ctx context.Context, container string, servers []string) error {
	if s == nil || strings.TrimSpace(container) == "" || len(servers) == 0 {
		return nil
	}
	var body strings.Builder
	for _, server := range servers {
		parsed := net.ParseIP(server)
		if parsed == nil || parsed.To4() == nil {
			return fmt.Errorf("%w: dns server must be an ipv4 address", ErrInvalid)
		}
		body.WriteString("nameserver ")
		body.WriteString(server)
		body.WriteString("\n")
	}
	// The body holds only "nameserver <ipv4>" lines, so the single quotes
	// around it cannot be broken by anything the operator wrote.
	script := fmt.Sprintf("printf '%s' > /etc/resolv.conf", body.String())
	if _, err := s.docker(ctx, "exec", strings.TrimSpace(container), "sh", "-c", script); err != nil {
		return fmt.Errorf("%w: redroid dns: %v", ErrDocker, err)
	}
	return nil
}
