package canceler

import (
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func (c *TimerPacketConn) CreatePacketBatchReadWaiter() (N.PacketBatchReadWaiter, bool) {
	readWaiter, isReadWaiter := bufio.CreatePacketBatchReadWaiter(c.PacketConn)
	if !isReadWaiter {
		return nil, false
	}
	return &timerPacketBatchReadWaiter{c, readWaiter}, true
}

type timerPacketBatchReadWaiter struct {
	conn       *TimerPacketConn
	readWaiter N.PacketBatchReadWaiter
}

func (w *timerPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	return w.readWaiter.InitializeReadWaiter(options)
}

func (w *timerPacketBatchReadWaiter) WaitReadPackets() (buffers []*buf.Buffer, destinations []M.Socksaddr, err error) {
	buffers, destinations, err = w.readWaiter.WaitReadPackets()
	if err == nil {
		w.conn.instance.Update()
	}
	return
}

func (w *timerPacketBatchReadWaiter) Upstream() any { return w.readWaiter }

func (c *TimerPacketConn) CreatePacketBatchWriter() (N.PacketBatchWriter, bool) {
	writer, isWriter := bufio.CreatePacketBatchWriter(c.PacketConn)
	if !isWriter {
		return nil, false
	}
	return &timerPacketBatchWriter{c, writer}, true
}

type timerPacketBatchWriter struct {
	conn   *TimerPacketConn
	writer N.PacketBatchWriter
}

func (w *timerPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	err := w.writer.WritePacketBatch(buffers, destinations)
	if err == nil {
		w.conn.instance.Update()
	}
	return err
}

func (w *timerPacketBatchWriter) Upstream() any { return w.writer }

func (c *TimeoutPacketConn) CreatePacketBatchReadWaiter() (N.PacketBatchReadWaiter, bool) {
	readWaiter, isReadWaiter := bufio.CreatePacketBatchReadWaiter(c.PacketConn)
	if !isReadWaiter {
		return nil, false
	}
	return &timeoutPacketBatchReadWaiter{c, readWaiter}, true
}

type timeoutPacketBatchReadWaiter struct {
	conn       *TimeoutPacketConn
	readWaiter N.PacketBatchReadWaiter
}

func (w *timeoutPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	return w.readWaiter.InitializeReadWaiter(options)
}

func (w *timeoutPacketBatchReadWaiter) WaitReadPackets() (buffers []*buf.Buffer, destinations []M.Socksaddr, err error) {
	for {
		err = w.conn.setReadDeadline()
		if err != nil {
			return
		}
		buffers, destinations, err = w.readWaiter.WaitReadPackets()
		if err == nil {
			w.conn.updateActive()
			return
		} else if !E.IsTimeout(err) || w.conn.handleReadTimeout(err) {
			return
		}
	}
}

func (w *timeoutPacketBatchReadWaiter) Upstream() any { return w.readWaiter }

func (c *TimeoutPacketConn) CreatePacketBatchWriter() (N.PacketBatchWriter, bool) {
	writer, isWriter := bufio.CreatePacketBatchWriter(c.PacketConn)
	if !isWriter {
		return nil, false
	}
	return &timeoutPacketBatchWriter{c, writer}, true
}

type timeoutPacketBatchWriter struct {
	conn   *TimeoutPacketConn
	writer N.PacketBatchWriter
}

func (w *timeoutPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	err := w.writer.WritePacketBatch(buffers, destinations)
	if err == nil {
		w.conn.updateActive()
	}
	return err
}

func (w *timeoutPacketBatchWriter) Upstream() any { return w.writer }

var (
	_ N.PacketBatchReadWaitCreator = (*TimerPacketConn)(nil)
	_ N.PacketBatchWriteCreator    = (*TimerPacketConn)(nil)
	_ N.PacketBatchReadWaiter      = (*timerPacketBatchReadWaiter)(nil)
	_ N.PacketBatchWriter          = (*timerPacketBatchWriter)(nil)
	_ N.PacketBatchReadWaitCreator = (*TimeoutPacketConn)(nil)
	_ N.PacketBatchWriteCreator    = (*TimeoutPacketConn)(nil)
	_ N.PacketBatchReadWaiter      = (*timeoutPacketBatchReadWaiter)(nil)
	_ N.PacketBatchWriter          = (*timeoutPacketBatchWriter)(nil)
)
