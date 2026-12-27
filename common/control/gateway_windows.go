package control

import (
	"net/netip"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func GatewayAddresses(interfaceIndex int) []netip.Addr {
	bufferSize := uint32(15000)
	var buffer []byte
	for {
		buffer = make([]byte, bufferSize)
		const flags = windows.GAA_FLAG_INCLUDE_GATEWAYS |
			windows.GAA_FLAG_SKIP_ANYCAST |
			windows.GAA_FLAG_SKIP_MULTICAST |
			windows.GAA_FLAG_SKIP_DNS_SERVER
		err := windows.GetAdaptersAddresses(syscall.AF_UNSPEC, flags, 0, (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])), &bufferSize)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW || bufferSize <= uint32(len(buffer)) {
			return nil
		}
	}
	var gateways []netip.Addr
	for adapter := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buffer[0])); adapter != nil; adapter = adapter.Next {
		if int(adapter.IfIndex) != interfaceIndex && int(adapter.Ipv6IfIndex) != interfaceIndex {
			continue
		}
		for gatewayAddress := adapter.FirstGatewayAddress; gatewayAddress != nil; gatewayAddress = gatewayAddress.Next {
			gateway, valid := netip.AddrFromSlice(gatewayAddress.Address.IP())
			if valid {
				gateways = append(gateways, gateway.Unmap().WithZone(""))
			}
		}
	}
	return gateways
}
