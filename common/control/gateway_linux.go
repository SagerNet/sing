package control

import (
	"encoding/binary"
	"net/netip"
	"syscall"
	"unsafe"
)

func GatewayAddresses(interfaceIndex int) []netip.Addr {
	rib, err := syscall.NetlinkRIB(syscall.RTM_GETROUTE, syscall.AF_UNSPEC)
	if err != nil {
		return nil
	}
	messages, err := syscall.ParseNetlinkMessage(rib)
	if err != nil {
		return nil
	}
	var gateways []netip.Addr
	for _, message := range messages {
		if message.Header.Type != syscall.RTM_NEWROUTE || len(message.Data) < syscall.SizeofRtMsg {
			continue
		}
		route := (*syscall.RtMsg)(unsafe.Pointer(&message.Data[0]))
		if route.Dst_len != 0 {
			continue
		}
		attributes, err := syscall.ParseNetlinkRouteAttr(&message)
		if err != nil {
			continue
		}
		var gateway netip.Addr
		var index int
		for _, attribute := range attributes {
			switch attribute.Attr.Type {
			case syscall.RTA_OIF:
				index = int(binary.NativeEndian.Uint32(attribute.Value))
			case syscall.RTA_GATEWAY:
				gateway, _ = netip.AddrFromSlice(attribute.Value)
			}
		}
		if index == interfaceIndex && gateway.IsValid() {
			gateways = append(gateways, gateway.Unmap())
		}
	}
	return gateways
}
