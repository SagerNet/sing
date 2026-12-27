package portmap

import (
	"context"
	"net"
	"net/netip"

	"github.com/sagernet/sing/common/control"
	E "github.com/sagernet/sing/common/exceptions"
)

type Route struct {
	InterfaceName  string
	InterfaceIndex int
	Local          netip.AddrPort
	Gateway        netip.Addr
}

func SelectGateway(ctx context.Context, interfaces []control.Interface, preferred *control.Interface, port uint16, gateways func(context.Context, int) ([]netip.Addr, error)) (Route, error) {
	for _, first := range []bool{true, false} {
		for _, iif := range interfaces {
			if (preferred != nil && iif.Index == preferred.Index) != first || iif.Flags&net.FlagUp == 0 || iif.Flags&net.FlagLoopback != 0 {
				continue
			}
			candidates, err := gateways(ctx, iif.Index)
			if err != nil {
				return Route{}, err
			}
			for _, gateway := range candidates {
				if !gateway.Is4() || gateway.IsUnspecified() {
					continue
				}
				for _, prefix := range iif.Addresses {
					if prefix.Addr().Is4() && prefix.Contains(gateway) {
						return Route{
							InterfaceName:  iif.Name,
							InterfaceIndex: iif.Index,
							Local:          netip.AddrPortFrom(prefix.Addr(), port),
							Gateway:        gateway,
						}, nil
					}
				}
			}
		}
	}
	return Route{}, E.New("no IPv4 gateway for UDP listener")
}
