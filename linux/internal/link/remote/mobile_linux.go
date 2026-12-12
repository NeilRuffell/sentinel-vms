package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net"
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
	// Only a positively identified, explicitly unmetered physical uplink.
	// A VPN route alone says nothing about the underlying network.
	fields := strings.Split(run("nmcli", "-g", "GENERAL.TYPE,GENERAL.CON-UUID,GENERAL.METERED", "device", "show", dev), "\n")
	if len(fields) != 3 || !allowedUplink(fields[0], fields[1], fields[2], allowed) {
		return ""
	}
	return dev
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
			go func() {
				tick := time.NewTicker(500 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-lifetime.Done():
						return
					case <-tick.C:
						if approvedInterface(lifetime, dest, allowed) != dev {
							conn.Close()
							return
						}
					}
				}
			}()
			return conn, nil
		}
		return nil, errors.New("no approved unmetered route")
	}
}
