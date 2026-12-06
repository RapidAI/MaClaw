package desktop

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// Desktop egress routes. A route says how one desktop leaves the machine it
// runs on. The same vocabulary is used by Hub (storage and resolution),
// desktopd (the forward proxy that carries the traffic) and the GUI.
const (
	// RouteDefault follows the account default, and the account default
	// follows the tenant default.
	RouteDefault = "default"
	// RouteDirect dials every target from the desktop host itself.
	RouteDirect = "direct"
	// RouteSmart dials mainland sites and the host's direct list locally
	// and sends everything else through the host's upstream proxy.
	RouteSmart = "smart"
	// RouteProxy sends everything through the host's upstream proxy. A
	// host without one dials directly, so the route never blackholes the
	// desktop.
	RouteProxy = "proxy"
	// RouteCustom sends everything through the proxy server in ProxyURL.
	RouteCustom = "custom"
	// RouteRelay sends everything out through the person's MaClaw
	// machine, so the traffic appears to come from that machine's network.
	RouteRelay = "relay"
)

// NetworkSetting is one desktop's egress route and the proxy server it
// needs. An empty Route means the account default.
type NetworkSetting struct {
	// Route is one of the Route* values.
	Route string `json:"route,omitempty"`
	// ProxyURL is the proxy server of the "custom" route. It may carry
	// userinfo (http://user:pass@host:port).
	ProxyURL string `json:"proxy_url,omitempty"`
}

// UnmarshalJSON accepts the legacy shape, a bare mode string, so a record
// written before the route model still loads.
func (s *NetworkSetting) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = NetworkSetting{}
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var mode string
		if err := json.Unmarshal(data, &mode); err != nil {
			return err
		}
		*s = NetworkSetting{Route: mode}
		return nil
	}
	type plain NetworkSetting
	var out plain
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	*s = NetworkSetting(out)
	return nil
}

// NormalizeNetworkRoute maps a stored route onto the current vocabulary.
// An empty value, "default" and "inherit" all mean the account default;
// "always" is the old name of "proxy".
func NormalizeNetworkRoute(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default", "inherit":
		return RouteDefault, nil
	case RouteProxy, "always":
		return RouteProxy, nil
	case RouteDirect:
		return RouteDirect, nil
	case RouteSmart:
		return RouteSmart, nil
	case RouteCustom:
		return RouteCustom, nil
	case RouteRelay:
		return RouteRelay, nil
	}
	return "", fmt.Errorf("%w: network route must be default, direct, smart, proxy, custom or relay", ErrInvalid)
}

// Normalized returns the setting with its route and proxy server checked.
func (s NetworkSetting) Normalized() (NetworkSetting, error) {
	route, err := NormalizeNetworkRoute(s.Route)
	if err != nil {
		return NetworkSetting{}, err
	}
	out := NetworkSetting{Route: route, ProxyURL: strings.TrimSpace(s.ProxyURL)}
	if route == RouteCustom {
		if out.ProxyURL == "" {
			return NetworkSetting{}, fmt.Errorf("%w: the custom route needs a proxy server", ErrInvalid)
		}
		if err := ValidateProxyURL(out.ProxyURL); err != nil {
			return NetworkSetting{}, err
		}
		return out, nil
	}
	out.ProxyURL = ""
	return out, nil
}

// ValidateProxyURL checks a proxy server URL: http or https, a host and a
// port. Userinfo is allowed (the credentials of that proxy).
func ValidateProxyURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || u.Host == "" {
		return fmt.Errorf("%w: the proxy server URL is not a URL", ErrInvalid)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: the proxy server URL must be http or https", ErrInvalid)
	}
	if u.Port() == "" {
		return fmt.Errorf("%w: the proxy server URL needs a port", ErrInvalid)
	}
	return nil
}

// Effective reports whether the setting changes the route at all.
func (s NetworkSetting) Effective() bool {
	route, err := NormalizeNetworkRoute(s.Route)
	return err == nil && route != RouteDefault
}
