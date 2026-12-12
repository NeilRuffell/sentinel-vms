package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func approvedInterface(ctx context.Context, ip string, allowed []string) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	run := func(cmd string, args ...string) string {
		c := exec.CommandContext(ctx, cmd, args...)
		c.Env = append(os.Environ(), "LC_ALL=C")
		b, err := c.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	dev := approvedRoute(run, ip, allowed)
	if ctx.Err() != nil {
		return ""
	}
	return dev
}

// Keep the OS queries injectable for deterministic route-policy tests.
func approvedRoute(run func(string, ...string) string, ip string, allowed []string) string {
	var routes []struct {
		Dev string `json:"dev"`
	}
	if json.Unmarshal([]byte(run("ip", "-j", "route", "get", ip)), &routes) != nil || len(routes) != 1 {
		return ""
	}
	dev := routes[0].Dev
	if dev == "" || strings.HasPrefix(dev, "-") {
		return ""
	}
	if dev == "tailscale0" {
		if approvedTailnet(run, ip, allowed) {
			return dev // bind to the tunnel, never bypass it
		}
		return ""
	}
	if approvedPhysical(run, dev, allowed) {
		return dev
	}
	return ""
}

func approvedPhysical(run func(string, ...string) string, dev string, allowed []string) bool {
	if dev == "" || strings.HasPrefix(dev, "-") {
		return false
	}
	fields := strings.Split(run("nmcli", "-g", "GENERAL.TYPE,GENERAL.CON-UUID,GENERAL.METERED", "device", "show", dev), "\n")
	return len(fields) == 3 && allowedUplink(fields[0], fields[1], fields[2], allowed)
}

// A Tailscale peer can move between direct and relay transports. The peer's
// last direct endpoint or the system default route cannot prove which uplink
// carries the next packet. Allow this narrowly scoped TUN case only if every
// other potentially usable link is an approved, explicitly unmetered physical
// connection. Ambiguous, unmanaged and additional VPN links fail closed.
// This is a periodically sampled policy, not a kernel-level egress guard.
func approvedTailnet(run func(string, ...string) string, ip string, allowed []string) bool {
	dest, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	var status struct {
		BackendState string
		Self         struct{ TailscaleIPs []netip.Addr }
		Peer         map[string]struct{ TailscaleIPs []netip.Addr }
	}
	if json.Unmarshal([]byte(run("tailscale", "status", "--json")), &status) != nil || status.BackendState != "Running" {
		return false
	}
	peer := false
	for _, p := range status.Peer {
		if slices.Contains(p.TailscaleIPs, dest) {
			peer = true
			break
		}
	}
	if !peer { // Do not extend approval to exit nodes or subnet routes.
		return false
	}
	var links []struct {
		Name      string   `json:"ifname"`
		Flags     []string `json:"flags"`
		State     string   `json:"operstate"`
		LinkType  string   `json:"link_type"`
		Addresses []struct {
			Local netip.Addr `json:"local"`
		} `json:"addr_info"`
	}
	if json.Unmarshal([]byte(run("ip", "-j", "address", "show", "up")), &links) != nil || len(links) == 0 {
		return false
	}
	physical, tunnel := false, false
	seen := map[string]bool{}
	for _, l := range links {
		if l.Name == "" || seen[l.Name] || !slices.Contains(l.Flags, "UP") {
			return false
		}
		seen[l.Name] = true
		if slices.Contains(l.Flags, "LOOPBACK") {
			continue
		}
		if l.Name == "tailscale0" {
			for _, a := range l.Addresses {
				if a.Local.IsValid() && slices.Contains(status.Self.TailscaleIPs, a.Local) {
					tunnel = true
				}
			}
			continue
		}
		// A disconnected Ethernet port may be administratively up. Ignore
		// only a positively down link without carrier or assigned addresses.
		// Ethernet gadgets can retain addresses while explicitly reporting
		// NO-CARRIER. They cannot carry packets until carrier returns; the
		// periodic policy check will then require approval for that link.
		if l.State == "DOWN" && !slices.Contains(l.Flags, "LOWER_UP") &&
			(len(l.Addresses) == 0 || l.LinkType == "ether" && slices.Contains(l.Flags, "NO-CARRIER")) {
			continue
		}
		if !approvedPhysical(run, l.Name, allowed) {
			return false
		}
		physical = true
	}
	return tunnel && physical
}

func allowedUplink(kind, uuid, metered string, allowed []string) bool {
	return (kind == "wifi" || kind == "ethernet") && metered == "no" && uuid != "" && slices.Contains(allowed, uuid)
}

func approvedDial(lifetime context.Context, allowed []string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			dest := ip.IP.String()
			dev := approvedInterface(ctx, dest, allowed)
			if dev == "" {
				continue
			}
			d := net.Dialer{Timeout: 5 * time.Second, Control: func(_, _ string, raw syscall.RawConn) error {
				var bind error
				if err := raw.Control(func(fd uintptr) { bind = unix.BindToDevice(int(fd), dev) }); err != nil {
					return err
				}
				return bind
			}}
			conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(dest, port))
			if err != nil {
				return nil, err
			}
			if approvedInterface(ctx, dest, allowed) != dev {
				conn.Close()
				return nil, errors.New("approved route changed during connect")
			}
			go monitorApprovedRoute(lifetime, conn, func() bool {
				return approvedInterface(lifetime, dest, allowed) == dev
			})
			return conn, nil
		}
		return nil, errors.New("no approved unmetered route")
	}
}

// The transfer owns a fresh connection for one part. Close it on a failed
// policy sample or request cancellation; the next part must dial afresh.
func monitorApprovedRoute(ctx context.Context, conn net.Conn, approved func() bool) {
	defer conn.Close()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !approved() {
				return
			}
		}
	}
}
