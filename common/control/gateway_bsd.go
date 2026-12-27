//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package control

import (
	"net/netip"
	"syscall"
)

func GatewayAddresses(interfaceIndex int) []netip.Addr {
	rib, err := syscall.RouteRIB(syscall.NET_RT_FLAGS, syscall.RTF_GATEWAY)
	if err != nil {
		return nil
	}
	messages, err := syscall.ParseRoutingMessage(rib)
	if err != nil {
		return nil
	}
	var gateways []netip.Addr
	for _, message := range messages {
		route, ok := message.(*syscall.RouteMessage)
		if !ok || int(route.Header.Index) != interfaceIndex || route.Header.Flags&syscall.RTF_GATEWAY == 0 {
			continue
		}
		addresses, err := syscall.ParseRoutingSockaddr(route)
		if err != nil || !routeAddress(addresses[syscall.RTAX_DST]).IsUnspecified() {
			continue
		}
		gateway := routeAddress(addresses[syscall.RTAX_GATEWAY])
		if gateway.IsValid() {
			gateways = append(gateways, gateway)
		}
	}
	return gateways
}

func routeAddress(address syscall.Sockaddr) netip.Addr {
	switch address := address.(type) {
	case *syscall.SockaddrInet4:
		return netip.AddrFrom4(address.Addr)
	case *syscall.SockaddrInet6:
		ip := netip.AddrFrom16(address.Addr)
		if ip.IsLinkLocalUnicast() {
			// BSD embeds the scope ID in the second word of a link-local route address.
			octets := address.Addr
			octets[2], octets[3] = 0, 0
			ip = netip.AddrFrom16(octets)
		}
		return ip
	default:
		return netip.Addr{}
	}
}
