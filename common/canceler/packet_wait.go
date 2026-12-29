package canceler

import (
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

var (
	_ N.PacketReadWaitCreator               = (*TimerPacketConn)(nil)
	_ N.PacketBatchReadWaitCreator          = (*TimerPacketConn)(nil)
	_ N.ConnectedPacketBatchReadWaitCreator = (*TimerPacketConn)(nil)
	_ N.PacketBatchWriteCreator             = (*TimerPacketConn)(nil)
	_ N.ConnectedPacketBatchWriteCreator    = (*TimerPacketConn)(nil)
)

type timerPacketReadWaiter struct {
	instance   *Instance
	readWaiter N.PacketReadWaiter
}

func (c *TimerPacketConn) CreateReadWaiter() (N.PacketReadWaiter, bool) {
	readWaiter, isReadWaiter := bufio.CreatePacketReadWaiter(c.PacketConn)
	if !isReadWaiter {
		return nil, false
	}
	return &timerPacketReadWaiter{c.instance, readWaiter}, true
}

func (w *timerPacketReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	return w.readWaiter.InitializeReadWaiter(options)
}

func (w *timerPacketReadWaiter) WaitReadPacket() (buffer *buf.Buffer, destination M.Socksaddr, err error) {
	buffer, destination, err = w.readWaiter.WaitReadPacket()
	if err == nil {
		w.instance.Update()
	}
	return
}

func (w *timerPacketReadWaiter) Upstream() any {
	return w.readWaiter
}

type timerPacketBatchReadWaiter struct {
	instance   *Instance
	readWaiter N.PacketBatchReadWaiter
}

func (c *TimerPacketConn) CreatePacketBatchReadWaiter() (N.PacketBatchReadWaiter, bool) {
	readWaiter, isReadWaiter := bufio.CreatePacketBatchReadWaiter(c.PacketConn)
	if !isReadWaiter {
		return nil, false
	}
	return &timerPacketBatchReadWaiter{c.instance, readWaiter}, true
}

func (w *timerPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	return w.readWaiter.InitializeReadWaiter(options)
}

func (w *timerPacketBatchReadWaiter) WaitReadPackets() (buffers []*buf.Buffer, destinations []M.Socksaddr, err error) {
	buffers, destinations, err = w.readWaiter.WaitReadPackets()
	if err == nil {
		w.instance.Update()
	}
	return
}

func (w *timerPacketBatchReadWaiter) Upstream() any {
	return w.readWaiter
}

type timerConnectedPacketBatchReadWaiter struct {
	instance   *Instance
	readWaiter N.ConnectedPacketBatchReadWaiter
}

func (c *TimerPacketConn) CreateConnectedPacketBatchReadWaiter() (N.ConnectedPacketBatchReadWaiter, bool) {
	readWaiter, isReadWaiter := bufio.CreateConnectedPacketBatchReadWaiter(c.PacketConn)
	if !isReadWaiter {
		return nil, false
	}
	return &timerConnectedPacketBatchReadWaiter{c.instance, readWaiter}, true
}

func (w *timerConnectedPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	return w.readWaiter.InitializeReadWaiter(options)
}

func (w *timerConnectedPacketBatchReadWaiter) WaitReadConnectedPackets() (buffers []*buf.Buffer, destination M.Socksaddr, err error) {
	buffers, destination, err = w.readWaiter.WaitReadConnectedPackets()
	if err == nil {
		w.instance.Update()
	}
	return
}

func (w *timerConnectedPacketBatchReadWaiter) Upstream() any {
	return w.readWaiter
}

type timerPacketBatchWriter struct {
	instance *Instance
	writer   N.PacketBatchWriter
}

func (c *TimerPacketConn) CreatePacketBatchWriter() (N.PacketBatchWriter, bool) {
	writer, created := bufio.CreatePacketBatchWriter(c.PacketConn)
	if !created {
		return nil, false
	}
	return &timerPacketBatchWriter{c.instance, writer}, true
}

func (w *timerPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	err := w.writer.WritePacketBatch(buffers, destinations)
	if err == nil {
		w.instance.Update()
	}
	return err
}

func (w *timerPacketBatchWriter) Upstream() any {
	return w.writer
}

type timerConnectedPacketBatchWriter struct {
	instance *Instance
	writer   N.ConnectedPacketBatchWriter
}

func (c *TimerPacketConn) CreateConnectedPacketBatchWriter() (N.ConnectedPacketBatchWriter, bool) {
	writer, created := bufio.CreateConnectedPacketBatchWriter(c.PacketConn)
	if !created {
		return nil, false
	}
	return &timerConnectedPacketBatchWriter{c.instance, writer}, true
}

func (w *timerConnectedPacketBatchWriter) WriteConnectedPacketBatch(buffers []*buf.Buffer) error {
	err := w.writer.WriteConnectedPacketBatch(buffers)
	if err == nil {
		w.instance.Update()
	}
	return err
}

func (w *timerConnectedPacketBatchWriter) Upstream() any {
	return w.writer
}
