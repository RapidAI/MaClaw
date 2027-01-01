package desktopd

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// Per-bot egress.
//
// A bot that drives a display inside its owner's container shares that
// container's address: the account's traffic and the bot's leave the
// machine the same way, so a route stored for the bot alone would never be
// read. The host therefore gives the bot a proxy entry of its own — a
// dedicated local port whose listener routes by that bot instead of by the
// address the connection comes from — and the supervisor injects that URL
// into the bot display's browser. The account's own browser and the
// account's other bots keep using the container-level proxy.
//
// A phone or a tablet needs no entry of its own: it runs in a container of
// its own, and the host reads the bot's route from that container's
// address.

// botProxyPortMin and botProxyPortMax are the host ports a bot's own proxy
// entry may take. They sit outside the ranges this host already uses: the
// egress proxy itself, the container's published CDP and noVNC gates, and
// the redroid ADB ports.
const (
	botProxyPortMin = 19200
	botProxyPortMax = 19399
)

// botProxyEntry is one bot's own proxy entry: the port it owns, the
// listener bound to it and the URL the bot's browser must use.
type botProxyEntry struct {
	Port   string
	Addr   string
	URL    string
	Tenant string
	User   string
	Type   string
}

// botProxy returns the proxy entry of one bot, nil when it has none.
func (s *Service) botProxy(user string) *botProxyEntry {
	if s == nil {
		return nil
	}
	s.botProxyMu.Lock()
	defer s.botProxyMu.Unlock()
	return s.botProxies[user]
}

// setBotProxy records one bot's proxy entry.
func (s *Service) setBotProxy(user string, entry *botProxyEntry) {
	if s == nil || user == "" {
		return
	}
	s.botProxyMu.Lock()
	defer s.botProxyMu.Unlock()
	if s.botProxies == nil {
		s.botProxies = map[string]*botProxyEntry{}
	}
	s.botProxies[user] = entry
}

// dropBotProxy closes one bot's proxy entry and forgets it. The bot's
// traffic then leaves the machine with the account again.
func (s *Service) dropBotProxy(user string) {
	if s == nil || user == "" {
		return
	}
	s.botProxyMu.Lock()
	entry := s.botProxies[user]
	delete(s.botProxies, user)
	s.botProxyMu.Unlock()
	if entry == nil {
		return
	}
	if proxy := s.hostEgressProxy(); proxy != nil {
		proxy.DropListener(entry.Addr)
	}
	if s.ProxyModes != nil {
		s.ProxyModes.DropBotProxyRecord(user)
	}
	log.Printf("[desktopd] bot proxy entry for %s closed (%s)", user, entry.Addr)
}

// botProxyURL is the URL the bot's browser must use. It is empty when the
// bot has no entry of its own.
func (s *Service) botProxyURL(botUser string) string {
	entry := s.botProxy(botUser)
	if entry == nil {
		return ""
	}
	return entry.URL
}

// botEnsureArgs builds the supervisor command that opens a bot's screen.
//
// The proxy URL of the bot's own entry travels with it. The supervisor drops
// the bot's stored route when the command carries no URL, and the browser
// then leaves the machine by the owner's route: the bot's traffic must not be
// told apart from the owner's by the exit proxy.
func (s *Service) botEnsureArgs(container, key string, spec Spec) []string {
	args := []string{"exec", container, "python3", "/desktop_supervisor.py", "ensure", key}
	if spec.BotID == "" {
		return args
	}
	if proxyURL := s.botProxyURL(desktop.BotDesktopUser(spec.UserID, spec.BotID)); proxyURL != "" {
		args = append(args, proxyURL)
	}
	return args
}

// ensureBotProxy gives one bot a proxy entry of its own: a host port whose
// listener routes by that bot instead of by the address the connection
// comes from.
func (s *Service) ensureBotProxy(tenantID, botUser, desktopType string) (*botProxyEntry, error) {
	return s.ensureBotProxyOn(tenantID, botUser, desktopType, "")
}

// ensureBotProxyOn gives one bot a proxy entry of its own. A preferred port
// is tried first: a bot's browser holds the URL of its entry, so the entry
// has to keep its port when the host restarts.
func (s *Service) ensureBotProxyOn(tenantID, botUser, desktopType, preferred string) (*botProxyEntry, error) {
	if s == nil {
		return nil, fmt.Errorf("%w: this host has no desktop service", ErrInvalid)
	}
	botUser = strings.TrimSpace(botUser)
	if botUser == "" {
		return nil, fmt.Errorf("%w: the bot has no desktop user", ErrInvalid)
	}
	existing := s.botProxy(botUser)
	if existing != nil && existing.Type == desktopType {
		return existing, nil
	}
	if existing != nil {
		// The bot changed kind: the entry it had is of no use.
		s.dropBotProxy(botUser)
	}
	proxy := s.hostEgressProxy()
	if proxy == nil {
		return nil, fmt.Errorf("%w: this host has no egress proxy", ErrInvalid)
	}
	if !proxy.Listening() {
		return nil, fmt.Errorf("%w: the egress proxy is not serving", ErrInvalid)
	}
	host := s.botProxyGateway(desktopType)
	if host == "" {
		return nil, fmt.Errorf("%w: this host has no bridge gateway for the bot's proxy", ErrInvalid)
	}
	for _, port := range botProxyPorts(tenantID, botUser, preferred) {
		addr := net.JoinHostPort(host, strconv.Itoa(port))
		key := ProxyRouteKey{TenantID: tenantID, UserID: botUser}
		bound, err := proxy.AddRouteListener(addr, key)
		if err != nil {
			if errors.Is(err, errProxyAddrInUse) {
				continue
			}
			return nil, err
		}
		entry := &botProxyEntry{
			Port:   portOf(bound),
			Addr:   bound,
			URL:    "http://" + bound,
			Tenant: tenantID,
			User:   botUser,
			Type:   desktopType,
		}
		s.setBotProxy(botUser, entry)
		if s.ProxyModes != nil {
			s.ProxyModes.SetBotProxyRecord(botUser, BotProxyRecord{Tenant: tenantID, Port: entry.Port, Type: desktopType})
		}
		log.Printf("[desktopd] bot proxy entry for %s: %s", botUser, entry.URL)
		return entry, nil
	}
	return nil, fmt.Errorf("%w: no free port for the bot's own proxy", ErrInvalid)
}

// restoreBotProxies opens the proxy entries of the bots again after the
// host restarted. A bot's browser holds the URL of its entry, so the entry
// has to be there again with the same port; a port that cannot be taken is
// replaced and the bot is told the new URL.
func (s *Service) restoreBotProxies(ctx context.Context) {
	if s == nil || s.ProxyModes == nil {
		return
	}
	for user, record := range s.ProxyModes.BotProxyRecords() {
		entry, err := s.ensureBotProxyOn(record.Tenant, user, record.Type, record.Port)
		if err != nil {
			log.Printf("[desktopd] bot proxy entry for %s could not be opened again: %v", user, err)
			continue
		}
		if entry.Port != record.Port {
			// The port was taken by something else: the bot's browser
			// has to learn the new URL.
			if err := s.deliverBotProxy(ctx, record.Tenant, user, entry.URL); err != nil {
				log.Printf("[desktopd] bot proxy for %s waits for its screen: %v", user, err)
			}
		}
	}
}

// botProxyPorts is the order in which the ports of a bot's own proxy entry
// are tried: the port it had before, if any, then the ports of the range
// from the bot's own key. Two bots rarely land on the same one, and a port
// that is taken is skipped.
func botProxyPorts(tenantID, botUser, preferred string) []int {
	out := []int{}
	seen := map[int]bool{}
	add := func(port int) {
		if port < botProxyPortMin || port > botProxyPortMax || seen[port] {
			return
		}
		seen[port] = true
		out = append(out, port)
	}
	if number, err := strconv.Atoi(strings.TrimSpace(preferred)); err == nil {
		add(number)
	}
	base := botProxyPortOffset(tenantID, botUser)
	for step := 0; step <= botProxyPortMax-botProxyPortMin; step++ {
		add(botProxyPortMin + (base+step)%(botProxyPortMax-botProxyPortMin+1))
	}
	return out
}

// portOf is the port of a bound address.
func portOf(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	return port
}

// botProxyPortOffset is the first port a bot's own proxy entry may take.
func botProxyPortOffset(tenantID, botUser string) int {
	sum := sha256.Sum256([]byte(strings.TrimSpace(tenantID) + "\x00" + strings.TrimSpace(botUser)))
	value := binary.BigEndian.Uint32(sum[:4])
	return int(value % uint32(botProxyPortMax-botProxyPortMin+1))
}

// botProxyGateway is the address a bot's own proxy entry is reachable at:
// the gateway of the bridge the bot's container is on.
func (s *Service) botProxyGateway(desktopType string) string {
	if s == nil {
		return ""
	}
	if s.userIsolation() {
		linux, redroid := s.isolationGateways()
		if desktop.BotDesktopTypeIsAndroid(desktopType) {
			return redroid
		}
		return linux
	}
	// Without isolation every container is on the default bridge, and the
	// address the configured proxy already uses is that bridge's gateway.
	base := strings.TrimSpace(s.configuredDesktopProxy())
	if base == "" {
		return ""
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed == nil {
		return ""
	}
	return parsed.Hostname()
}

// applyBotNetwork gives one bot its own way out and reports whether the
// route really takes effect.
//
// A phone or a tablet runs in a container of its own, so the host reads
// the bot's route from that container's address and storing the route is
// enough. A Linux bot shares its owner's container, so the bot gets a
// proxy entry of its own and the supervisor injects it into the browser of
// that bot's display.
//
// The reason is empty when the route is in effect.
func (s *Service) applyBotNetwork(ctx context.Context, tenantID, botUser, desktopType string) (bool, string, string) {
	if desktop.BotDesktopTypeIsAndroid(desktopType) || desktop.BotDesktopTypeIsWindows(desktopType) {
		// The phone or PocketNT desktop has its own container, so the host
		// reads the bot's route from that container. A Linux proxy entry
		// would be injected into the owner's browser.
		s.dropBotProxy(botUser)
		return true, "", ""
	}
	entry, err := s.ensureBotProxy(tenantID, botUser, desktopType)
	if err != nil {
		log.Printf("[desktopd] bot proxy entry for %s could not be opened: %v", botUser, err)
		return false, "proxy_entry_unavailable", ""
	}
	if err := s.deliverBotProxy(ctx, tenantID, botUser, entry.URL); err != nil {
		// The screen is closed: the URL is handed over when it opens.
		log.Printf("[desktopd] bot proxy for %s waits for its screen: %v", botUser, err)
	}
	return true, "", entry.URL
}

// deliverBotProxy tells a running bot display which proxy its browser must
// use. A bot whose screen is not open keeps the URL for its next start.
func (s *Service) deliverBotProxy(ctx context.Context, tenantID, botUser, proxyURL string) error {
	owner, botID := desktop.SplitDesktopUser(botUser)
	if botID == "" {
		return fmt.Errorf("%w: this desktop user is not a bot", ErrInvalid)
	}
	key, err := desktop.BotKey(tenantID, owner, botID)
	if err != nil {
		return err
	}
	_, running, err := s.botDisplay(ctx, Spec{TenantID: tenantID, UserID: owner, BotID: botID})
	if err != nil || !running {
		return fmt.Errorf("%w: the bot's screen is not open", ErrInvalid)
	}
	name := containerName(tenantID, owner)
	_, err = s.docker(ctx, "exec", name, "python3", "/desktop_supervisor.py", "bot-proxy", key, proxyURL)
	return err
}
