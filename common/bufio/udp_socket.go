package bufio

import (
	"net"
	"net/netip"

	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type udpSender func([]*buf.Buffer, netip.AddrPort) error

type udpReceiver func(func([]N.PacketBuffer)) error

type udpSocket struct {
	conn      net.PacketConn
	connected *net.UDPConn
	send      udpSender
	receive   udpReceiver
}

func NewUDPSocket(conn net.PacketConn, maxPacketSize int) N.UDPSocket {
	if creator, loaded := conn.(N.UDPSocketCreator); loaded {
		return creator.CreateUDPSocket(maxPacketSize)
	}
	socket := &udpSocket{conn: conn}
	packetConn := NewPacketConn(conn)
	if writer, loaded := N.CastPacketWriter[*ExtendedUDPConn](packetConn); loaded {
		if writer.RemoteAddr() != nil {
			socket.connected = writer.UDPConn
		}
		socket.send = newSyscallUDPSender(writer.UDPConn)
	}
	options := N.ReadWaitOptions{MTU: maxPacketSize, BatchSize: DefaultPacketReadBatchSize}
	if reader, loaded := N.CastPacketReader[*ExtendedUDPConn](packetConn); loaded {
		socket.receive = newSyscallUDPReceiver(reader.UDPConn, options)
	}
	if socket.receive == nil {
		socket.receive = newUDPReceiver(conn, packetConn, options)
	}
	return socket
}

func (s *udpSocket) LocalAddr() net.Addr {
	return s.conn.LocalAddr()
}

func (s *udpSocket) Close() error {
	return s.conn.Close()
}

func (s *udpSocket) WriteToUDPAddrPort(packet []byte, destination netip.AddrPort) (int, error) {
	if s.connected != nil {
		return s.connected.Write(packet)
	}
	if conn, loaded := s.conn.(interface {
		WriteToUDPAddrPort([]byte, netip.AddrPort) (int, error)
	}); loaded {
		return conn.WriteToUDPAddrPort(packet, destination)
	}
	return s.conn.WriteTo(packet, net.UDPAddrFromAddrPort(destination))
}

func (s *udpSocket) SendBatch(packets []*buf.Buffer, destination netip.AddrPort) error {
	if len(packets) > 1 && s.send != nil {
		return s.send(packets, destination)
	}
	for _, packet := range packets {
		_, err := s.WriteToUDPAddrPort(packet.Bytes(), destination)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *udpSocket) Receive(handle func([]N.PacketBuffer)) error {
	return s.receive(handle)
}

func newUDPReceiver(conn net.PacketConn, packetConn N.NetPacketConn, options N.ReadWaitOptions) udpReceiver {
	var read func([]N.PacketBuffer) ([]*buf.Buffer, error)
	if reader, loaded := CreatePacketBatchReadWaiter(packetConn); loaded {
		reader.InitializeReadWaiter(options)
		read = func(packets []N.PacketBuffer) ([]*buf.Buffer, error) {
			buffers, sources, err := reader.WaitReadPackets()
			for index, buffer := range buffers {
				packets[index] = N.PacketBuffer{Buffer: buffer, Destination: sources[index].Unwrap()}
			}
			return buffers, err
		}
	} else if reader, loaded := CreateConnectedPacketBatchReadWaiter(packetConn); loaded {
		reader.InitializeReadWaiter(options)
		read = func(packets []N.PacketBuffer) ([]*buf.Buffer, error) {
			buffers, source, err := reader.WaitReadConnectedPackets()
			for index, buffer := range buffers {
				packets[index] = N.PacketBuffer{Buffer: buffer, Destination: source.Unwrap()}
			}
			return buffers, err
		}
	} else {
		return newSingleUDPReceiver(conn, options)
	}
	return func(handle func([]N.PacketBuffer)) error {
		packets := make([]N.PacketBuffer, options.BatchSize)
		for {
			buffers, err := read(packets)
			if err != nil {
				return err
			}
			handle(packets[:len(buffers)])
			clear(packets[:len(buffers)])
			buf.ReleaseMulti(buffers)
		}
	}
}

func newSingleUDPReceiver(conn net.PacketConn, options N.ReadWaitOptions) udpReceiver {
	reader, _ := conn.(interface {
		ReadFromUDPAddrPort([]byte) (int, netip.AddrPort, error)
	})
	return func(handle func([]N.PacketBuffer)) error {
		buffer := options.NewPacketBuffer()
		defer buffer.Release()
		var packets [1]N.PacketBuffer
		for {
			buffer.Reset()
			var source M.Socksaddr
			if reader != nil {
				size, address, err := reader.ReadFromUDPAddrPort(buffer.FreeBytes())
				if err != nil {
					return err
				}
				buffer.Truncate(size)
				source = M.SocksaddrFromNetIP(address)
			} else {
				_, address, err := buffer.ReadPacketFrom(conn)
				if err != nil {
					return err
				}
				source = M.SocksaddrFromNet(address)
			}
			packets[0] = N.PacketBuffer{Buffer: buffer, Destination: source.Unwrap()}
			handle(packets[:])
		}
	}
}
