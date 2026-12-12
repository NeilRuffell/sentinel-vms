//go:build !linux

package remote

import (
	"context"
	"errors"
	"net"
)

func approvedDial(context.Context, []string) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("onboard archive needs Linux network identification")
	}
}
