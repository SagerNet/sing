package uot

import (
	"encoding/binary"
	"io"
	"net"
	"sync"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

var (
	_ N.NetPacketConn              = (*Conn)(nil)
	_ N.PacketReadWaiter           = (*Conn)(nil)
	_ N.PacketBatchWriter          = (*Conn)(nil)
	_ N.ConnectedPacketBatchWriter = (*Conn)(nil)
	_ N.FrontHeadroom              = (*Conn)(nil)
)

type Conn struct {
	net.Conn
	isConnect       bool
	destination     M.Socksaddr
	writer          N.VectorisedWriter
	readWaitOptions N.ReadWaitOptions
	writeAccess     sync.Mutex
}

func NewConn(conn net.Conn, request Request) *Conn {
	return &Conn{
		Conn:        conn,
		isConnect:   request.IsConnect,
		destination: request.Destination,
	}
}

func (c *Conn) Read(p []byte) (n int, err error) {
	n, _, err = c.ReadFrom(p)
	return
}

func (c *Conn) Write(p []byte) (n int, err error) {
	return c.WriteTo(p, c.destination)
}

func (c *Conn) RemoteAddr() net.Addr {
	return c.destination
}

func (c *Conn) ReadFrom(p []byte) (n int, addr net.Addr, err error) {
	var destination M.Socksaddr
	if c.isConnect {
		destination = c.destination
	} else {
		destination, err = AddrParser.ReadAddrPort(c.Conn)
		if err != nil {
			return
		}
	}
	var length uint16
	err = binary.Read(c.Conn, binary.BigEndian, &length)
	if err != nil {
		return
	}
	if len(p) < int(length) {
		err = E.Cause(io.ErrShortBuffer, "UoT read")
		return
	}
	n, err = io.ReadFull(c.Conn, p[:length])
	if err == nil {
		addr = destination.UDPAddr()
	}
	return
}

func (c *Conn) WriteTo(p []byte, addr net.Addr) (n int, err error) {
	destination := M.SocksaddrFromNet(addr)
	headerLen := c.headerLen(destination)
	buffer := buf.NewSize(headerLen + len(p))
	buffer.Resize(headerLen, 0)
	common.Must1(buffer.Write(p))
	err = c.WritePacket(buffer, destination)
	if err != nil {
		return
	}
	return len(p), nil
}

func (c *Conn) ReadPacket(buffer *buf.Buffer) (destination M.Socksaddr, err error) {
	if c.isConnect {
		destination = c.destination
	} else {
		destination, err = AddrParser.ReadAddrPort(c.Conn)
		if err != nil {
			return
		}
	}
	var length uint16
	err = binary.Read(c.Conn, binary.BigEndian, &length)
	if err != nil {
		return
	}
	_, err = buffer.ReadFullFrom(c.Conn, int(length))
	if err != nil {
		return M.Socksaddr{}, E.Cause(err, "UoT read")
	}
	return
}

func (c *Conn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	err := c.encodePacket(buffer, destination)
	if err != nil {
		buffer.Release()
		return err
	}
	c.writeAccess.Lock()
	defer c.writeAccess.Unlock()
	return c.writeVectorised([]*buf.Buffer{buffer})
}

func (c *Conn) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	for index, buffer := range buffers {
		err := c.encodePacket(buffer, destinations[index])
		if err != nil {
			buf.ReleaseMulti(buffers)
			return err
		}
	}
	c.writeAccess.Lock()
	defer c.writeAccess.Unlock()
	return c.writeVectorised(buffers)
}

func (c *Conn) WriteConnectedPacketBatch(buffers []*buf.Buffer) error {
	for _, buffer := range buffers {
		err := c.encodePacket(buffer, c.destination)
		if err != nil {
			buf.ReleaseMulti(buffers)
			return err
		}
	}
	c.writeAccess.Lock()
	defer c.writeAccess.Unlock()
	return c.writeVectorised(buffers)
}

func (c *Conn) headerLen(destination M.Socksaddr) int {
	if c.isConnect {
		return 2
	}
	return 2 + AddrParser.AddrPortLen(destination)
}

func (c *Conn) encodePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	payloadLen := buffer.Len()
	header := buf.With(buffer.ExtendHeader(c.headerLen(destination)))
	if !c.isConnect {
		err := AddrParser.WriteAddrPort(header, destination)
		if err != nil {
			return err
		}
	}
	binary.BigEndian.PutUint16(header.Extend(2), uint16(payloadLen))
	return nil
}

func (c *Conn) writeVectorised(buffers []*buf.Buffer) error {
	if c.writer == nil {
		c.writer = bufio.NewVectorisedWriter(c.Conn)
	}
	return c.writer.WriteVectorised(buffers)
}

func (c *Conn) FrontHeadroom() int {
	if c.isConnect {
		return 2
	}
	return 2 + M.MaxSocksaddrLength
}

func (c *Conn) NeedAdditionalReadDeadline() bool {
	return true
}

func (c *Conn) Upstream() any {
	return c.Conn
}
