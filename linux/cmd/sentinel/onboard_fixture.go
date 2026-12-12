package main

import (
	"errors"
	"net"
	"net/url"
)

// The original managed onboard recorder is retained only for disposable
// loopback integration fixtures. It must never be the external Pi agent.
func checkManagedOnboardFixture(enabled bool, listen, management, video string) error {
	if !enabled {
		return errors.New("managed onboard mode is test-only; use the external mobile agent when available")
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("managed onboard fixture requires a loopback listener")
	}
	for _, endpoint := range []struct{ raw, scheme string }{{management, "https"}, {video, "http"}} {
		u, err := url.Parse(endpoint.raw)
		if err != nil || u.Scheme != endpoint.scheme || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("managed onboard fixture requires explicit loopback management and video origins")
		}
	}
	return nil
}
