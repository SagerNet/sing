package network

import (
	"net"
	"net/netip"

	"github.com/sagernet/sing/common/buf"
)

type UDPSocket interface {
	LocalAddr() net.Addr
	Close() error
	WriteToUDPAddrPort(packet []byte, destination netip.AddrPort) (int, error)
	// SendBatch borrows the buffers until it returns.
	SendBatch(packets []*buf.Buffer, destination netip.AddrPort) error
	// Receive lends writable packets to handle until it returns, and reads until an error.
	Receive(handle func([]PacketBuffer)) error
}

type UDPSocketCreator interface {
	CreateUDPSocket(maxPacketSize int) UDPSocket
}
