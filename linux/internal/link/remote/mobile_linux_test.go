package remote

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestMobileUplink(t *testing.T) {
	for _, c := range []struct {
		kind, id, metered string
		approved          bool
	}{
		{"wifi", "known", "no", true}, {"ethernet", "known", "no", true},
		{"wifi", "known", "yes", false}, {"wifi", "known", "unknown", false}, {"wifi", "known", "no (guessed)", false}, {"wifi", "other", "no", false}, {"vpn", "known", "no", false}, {"gsm", "known", "no", false},
	} {
		if got := allowedUplink(c.kind, c.id, c.metered, []string{"known"}); got != c.approved {
			t.Errorf("%v got %t", c, got)
		}
	}
}

func TestMobileTailnetRoute(t *testing.T) {
	const peer = "100.90.0.2"
	const status = `{"BackendState":"Running","Self":{"TailscaleIPs":["100.90.0.1"]},"Peer":{"p":{"TailscaleIPs":["100.90.0.2","fd7a:115c:a1e0::2"]}}}`
	const tunnel = `{"ifname":"tailscale0","flags":["UP","LOWER_UP"],"operstate":"UNKNOWN","addr_info":[{"local":"100.90.0.1"}]}`
	const wifi = `{"ifname":"wlan0","flags":["UP","LOWER_UP"],"operstate":"UP","addr_info":[{"local":"192.168.1.10"}]}`
	const eth = `{"ifname":"eth0","flags":["UP","LOWER_UP"],"operstate":"UP","addr_info":[{"local":"10.1.1.10"}]}`
	const down = `{"ifname":"eth0","flags":["UP"],"operstate":"DOWN","addr_info":[]}`
	const otherVPN = `{"ifname":"wg0","flags":["UP","LOWER_UP"],"operstate":"UNKNOWN","addr_info":[{"local":"10.2.0.2"}]}`
	const loop = `{"ifname":"lo","flags":["UP","LOOPBACK","LOWER_UP"],"operstate":"UNKNOWN"}`
	list := func(links ...string) string { return "[" + strings.Join(links, ",") + "]" }
	for _, tc := range []struct {
		name, dest, route, state, links, wlan, ethernet, want string
	}{
		{"direct wifi", peer, "wlan0", "", "", "wifi\nknown\nno", "", "wlan0"},
		{"direct metered", peer, "wlan0", "", "", "wifi\nknown\nyes", "", ""},
		{"tunnel approved wifi", peer, "tailscale0", status, list(loop, tunnel, wifi, down), "wifi\nknown\nno", "", "tailscale0"},
		{"tunnel IPv6 peer", "fd7a:115c:a1e0::2", "tailscale0", status, list(tunnel, wifi), "wifi\nknown\nno", "", "tailscale0"},
		{"tunnel metered hotspot", peer, "tailscale0", status, list(tunnel, wifi), "wifi\nknown\nyes", "", ""},
		{"tunnel guessed metering", peer, "tailscale0", status, list(tunnel, wifi), "wifi\nknown\nno (guessed)", "", ""},
		{"tunnel unknown profile", peer, "tailscale0", status, list(tunnel, wifi), "wifi\nother\nno", "", ""},
		{"tunnel unknown uplink", peer, "tailscale0", status, list(tunnel, wifi, eth), "wifi\nknown\nno", "", ""},
		{"tunnel second metered uplink", peer, "tailscale0", status, list(tunnel, wifi, eth), "wifi\nknown\nno", "ethernet\nknown\nyes", ""},
		{"tunnel two approved uplinks", peer, "tailscale0", status, list(tunnel, wifi, eth), "wifi\nknown\nno", "ethernet\nknown\nno", "tailscale0"},
		{"tunnel additional VPN", peer, "tailscale0", status, list(tunnel, wifi, otherVPN), "wifi\nknown\nno", "", ""},
		{"no physical uplink", peer, "tailscale0", status, list(tunnel, down), "", "", ""},
		{"no tunnel address", peer, "tailscale0", status, list(wifi), "wifi\nknown\nno", "", ""},
		{"status unavailable", peer, "tailscale0", "", list(tunnel, wifi), "wifi\nknown\nno", "", ""},
		{"daemon stopped", peer, "tailscale0", strings.Replace(status, "Running", "Stopped", 1), list(tunnel, wifi), "wifi\nknown\nno", "", ""},
		{"unrecognized peer", "100.90.0.3", "tailscale0", status, list(tunnel, wifi), "wifi\nknown\nno", "", ""},
		{"subnet route", "192.168.50.2", "tailscale0", status, list(tunnel, wifi), "wifi\nknown\nno", "", ""},
		{"invalid interface JSON", peer, "tailscale0", status, "{", "wifi\nknown\nno", "", ""},
		{"duplicate link", peer, "tailscale0", status, list(tunnel, wifi, wifi), "wifi\nknown\nno", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(cmd string, args ...string) string {
				switch cmd + " " + strings.Join(args, " ") {
				case "ip -j route get " + tc.dest:
					return `[{"dev":"` + tc.route + `"}]`
				case "tailscale status --json":
					return tc.state
				case "ip -j address show up":
					return tc.links
				case "nmcli -g GENERAL.TYPE,GENERAL.CON-UUID,GENERAL.METERED device show wlan0":
					return tc.wlan
				case "nmcli -g GENERAL.TYPE,GENERAL.CON-UUID,GENERAL.METERED device show eth0":
					return tc.ethernet
				default:
					return ""
				}
			}
			if got := approvedRoute(run, tc.dest, []string{"known"}); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

// A route-policy failure after a connection is established must close the
// transport. Use a real in-memory connection without touching host routes.
func TestMobileRouteMonitor(t *testing.T) {
	for _, cancelOnly := range []bool{false, true} {
		name := "route denied"
		if cancelOnly {
			name = "request canceled"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			var allowed atomic.Bool
			allowed.Store(true)
			checked := make(chan struct{}, 1)
			done := make(chan struct{})
			go func() {
				defer close(done)
				monitorApprovedRoute(ctx, client, func() bool {
					v := allowed.Load()
					select {
					case checked <- struct{}{}:
					default:
					}
					return v
				})
			}()
			select {
			case <-checked:
			case <-time.After(3 * time.Second):
				t.Fatal("no initial approval check")
			}
			if cancelOnly {
				cancel()
			} else {
				allowed.Store(false)
			}
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("monitor did not close transport")
			}
			if _, err := server.Write([]byte{1}); err == nil {
				t.Fatal("closed transport accepted bytes")
			}
		})
	}
}
