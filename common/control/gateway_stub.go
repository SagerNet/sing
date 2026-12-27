//go:build !linux && !windows && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package control

import "net/netip"

func GatewayAddresses(interfaceIndex int) []netip.Addr {
	return nil
}
