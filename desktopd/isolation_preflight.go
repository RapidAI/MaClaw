package desktopd

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

// IsolationHostCheck is one host prerequisite observation. Required checks
// make the report fail; the others (kernel version, binderfs) are risks for
// the later phases and are reported for the operator without blocking the
// phase-1 network isolation.
type IsolationHostCheck struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Detail   string `json:"detail,omitempty"`
}

// IsolationPreflightReport is the read-only host preflight result. It never
// writes a firewall rule, a bridge, or a sysctl.
type IsolationPreflightReport struct {
	OK     bool                 `json:"ok"`
	Checks []IsolationHostCheck `json:"checks"`
}

// CheckIsolationPreflight inspects the kernel modules, netfilter tables and
// sysctl that EnableUserIsolation needs. Every check is read-only: modules
// are named with modprobe -n, tables are listed, and sysctl is read.
func (s *Service) CheckIsolationPreflight(ctx context.Context) IsolationPreflightReport {
	if ctx == nil {
		ctx = context.Background()
	}
	var checks []IsolationHostCheck
	add := func(name string, required bool, ok bool, detail string) {
		checks = append(checks, IsolationHostCheck{Name: name, OK: ok, Required: required, Detail: strings.TrimSpace(detail)})
	}
	for _, mod := range IsolationRequiredModules {
		out, err := s.hostCommand(ctx, "modprobe", "-n", mod)
		if err != nil {
			add("module:"+mod, true, false, err.Error())
			continue
		}
		add("module:"+mod, true, true, lastLine(out))
	}
	tableCheck := func(name string, argv ...string) {
		out, err := s.hostCommand(ctx, argv...)
		if err != nil {
			add(name, true, false, err.Error())
			return
		}
		add(name, true, true, lastLine(out))
	}
	// Use the same probe the enable path uses: an iptables, iptables-nft,
	// or iptables-legacy backend must agree on DOCKER-USER and the chosen
	// backend must also see the raw table. Hard-coding plain iptables here
	// could pass a host that enable refuses, or refuse one enable accepts.
	if bin, missing, mismatch := s.probeIPv4Backend(ctx); missing {
		add("iptables:filter+raw", true, false, "no backend can read DOCKER-USER and raw PREROUTING")
	} else if mismatch {
		add("iptables:filter+raw", true, false, "iptables backends disagree")
	} else {
		if bin != "" {
			s.isolationIPTables = bin
		}
		add("iptables:filter+raw", true, true, bin)
	}
	tableCheck("ip6tables:filter", "ip6tables", "-t", "filter", "-S")
	// Mirror the enable probe: ebtables nat when usable, otherwise nft
	// (desktopd creates the bridge maclaw prerouting table/chain at enable
	// time, so preflight only needs a working nft ruleset query).
	if backend, missing := s.probeARPBackend(ctx); missing {
		add("arp-backend", true, false, "ebtables nat and nft ruleset query are both unavailable")
	} else {
		add("arp-backend", true, true, backend)
	}
	if out, err := s.hostCommand(ctx, "sysctl", "-n", "net.bridge.bridge-nf-call-ip6tables"); err != nil {
		add("sysctl:bridge-nf-call-ip6tables", true, false, err.Error())
	} else {
		value := strings.TrimSpace(out)
		add("sysctl:bridge-nf-call-ip6tables", true, value == "1", value)
	}
	// Fixed bridge subnets must not already belong to another interface or
	// route. Our own exact br-maclaw / br-redroid routes are expected and
	// allowed; an overlapping supernet or sub-prefix (for example
	// 172.16.0.0/12 on eth0) is a conflict too.
	if out, err := s.hostCommand(ctx, "ip", "-4", "route", "show"); err != nil {
		add("subnet:isolation-bridges", true, false, err.Error())
	} else {
		conflict := isolationRouteConflict(out)
		add("subnet:isolation-bridges", true, conflict == "", conflict)
	}
	// Phase-1 risk report only: redroid stays privileged until binderfs and
	// a kernel of at least 5.4. Neither blocks network isolation.
	if out, err := s.hostCommand(ctx, "uname", "-r"); err != nil {
		add("kernel", false, false, err.Error())
	} else {
		release := strings.TrimSpace(out)
		ok := kernelAtLeast(release, 5, 4)
		add("kernel", false, ok, release)
	}
	add("binderfs", false, hostBinderFS(), binderFSPath)
	report := IsolationPreflightReport{Checks: checks}
	report.OK = true
	for _, c := range checks {
		if c.Required && !c.OK {
			report.OK = false
			break
		}
	}
	return report
}

// isolationRouteConflict returns the first route line that overlaps one of
// the fixed isolation bridge subnets without being that exact subnet on its
// own bridge device. The default route is ignored. Unparsable destinations
// are ignored: the kernel accepted them, and Docker's own network create
// will refuse a pool overlap anyway.
func isolationRouteConflict(routes string) string {
	desktops := netip.MustParsePrefix(IsolationSubnetDesktops)
	redroid := netip.MustParsePrefix(IsolationSubnetRedroid)
	for _, line := range strings.Split(routes, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// "ip route show" may prefix a route with its type, for example
		// "blackhole 172.30.0.0/24" or "unicast 172.30.0.0/24 dev ...".
		if isolationRouteTypeWord(fields[0]) && len(fields) > 1 {
			fields = fields[1:]
		}
		dest := fields[0]
		if dest == "default" || dest == "0.0.0.0/0" {
			continue
		}
		prefix, err := netip.ParsePrefix(dest)
		if err != nil || !prefix.Addr().Is4() {
			continue
		}
		dev := ""
		for i := 0; i+1 < len(fields); i++ {
			if fields[i] == "dev" {
				dev = fields[i+1]
				break
			}
		}
		allowed := func(want netip.Prefix, wantDev string) bool {
			return prefix == want && dev == wantDev
		}
		if prefix.Overlaps(desktops) && !allowed(desktops, IsolationDevDesktops) {
			return strings.TrimSpace(line)
		}
		if prefix.Overlaps(redroid) && !allowed(redroid, IsolationDevRedroid) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

// isolationRouteTypeWord reports a leading route type keyword that
// "ip route show" can print before the destination prefix.
func isolationRouteTypeWord(word string) bool {
	switch word {
	case "unicast", "local", "broadcast", "multicast", "anycast", "nat",
		"unreachable", "prohibit", "blackhole", "throw":
		return true
	}
	return false
}

// kernelAtLeast compares a kernel release such as "4.15.0-213-generic"
// against major.minor. A release that cannot be parsed is not assumed new.
func kernelAtLeast(release string, major, minor int) bool {
	release = strings.TrimSpace(release)
	fields := strings.FieldsFunc(release, func(r rune) bool { return r == '.' || r == '-' })
	if len(fields) < 2 {
		return false
	}
	maj, err1 := strconv.Atoi(fields[0])
	min, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil {
		return false
	}
	if maj != major {
		return maj > major
	}
	return min >= minor
}

// ApplyIsolationBoot loads the required kernel modules and writes the bridge
// sysctl that the host firewall needs at boot. It is safe to run more than
// once and does not create bridges, containers, or firewall rules.
func (s *Service) ApplyIsolationBoot(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var problems []string
	for _, mod := range IsolationRequiredModules {
		if _, err := s.hostCommand(ctx, "modprobe", mod); err != nil {
			problems = append(problems, fmt.Sprintf("modprobe %s: %v", mod, err))
		}
	}
	if _, err := s.hostCommand(ctx, "sysctl", "-w", "net.bridge.bridge-nf-call-ip6tables=1"); err != nil {
		problems = append(problems, fmt.Sprintf("sysctl bridge-nf-call-ip6tables: %v", err))
	}
	if err := s.ensureIsolationBootPersistence(); err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return fmt.Errorf("isolation boot baseline: %s", strings.Join(problems, "; "))
	}
	return nil
}

// RunIsolationPreflightCommand is the desktopd -isolation-preflight entry.
// It prints one line per check and returns an error when a required check fails.
func RunIsolationPreflightCommand(ctx context.Context, out io.Writer) error {
	svc := &Service{PublishBind: "127.0.0.1"}
	report := svc.CheckIsolationPreflight(ctx)
	for _, c := range report.Checks {
		fmt.Fprintln(out, isolationPreflightLine(c))
	}
	if !report.OK {
		return fmt.Errorf("isolation preflight: required host prerequisites are missing")
	}
	return nil
}

// isolationPreflightLine formats one preflight check for the maintenance
// window. Only a failed required check prints FAIL; an unmet optional risk
// prints warn so it cannot be mistaken for an enable refusal.
func isolationPreflightLine(c IsolationHostCheck) string {
	status := "ok"
	if !c.OK {
		if c.Required {
			status = "FAIL"
		} else {
			status = "warn"
		}
	}
	label := "required"
	if !c.Required {
		label = "risk"
	}
	line := fmt.Sprintf("[isolation-preflight] %-4s %-8s %s", status, label, c.Name)
	if c.Detail != "" {
		line += ": " + c.Detail
	}
	return line
}

// RunIsolationBootCommand is the desktopd -isolation-boot entry. It applies
// the module and sysctl baseline and prints what it did.
func RunIsolationBootCommand(ctx context.Context, out io.Writer) error {
	svc := &Service{IsolationManageHostFiles: true}
	for _, mod := range IsolationRequiredModules {
		fmt.Fprintf(out, "[isolation-boot] modprobe %s\n", mod)
	}
	if err := svc.ApplyIsolationBoot(ctx); err != nil {
		fmt.Fprintf(out, "[isolation-boot] failed: %v\n", err)
		return err
	}
	fmt.Fprintln(out, "[isolation-boot] baseline applied")
	return nil
}
