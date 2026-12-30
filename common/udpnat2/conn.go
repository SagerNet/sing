package udpnat

import (
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/canceler"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/pipe"
)

type Conn interface {
	N.PacketConn
	SetHandler(handler N.UDPHandlerEx)
	canceler.PacketConn
}

var _ Conn = (*natConn)(nil)
var (
	_ N.PacketBatchReadWaitCreator = (*natConn)(nil)
	_ N.PacketBatchWriteCreator    = (*natConn)(nil)
	_ N.PacketBatchWriter          = (*natPacketBatchWriter)(nil)
)

type natConn struct {
	service         *Service
	writer          N.PacketWriter
	localAddr       M.Socksaddr
	handlerAccess   sync.RWMutex
	handler         N.UDPHandlerEx
	readWaitOptions N.ReadWaitOptions
	queueAccess     sync.Mutex
	queue           []N.PacketBuffer
	queueHead       int
	queueBytes      int
	queueClosed     bool
	queueSignal     chan struct{}
	closeOnce       sync.Once
	doneChan        chan struct{}
	readDeadline    pipe.Deadline
}

func (c *natConn) newPacket(bufferSlices [][]byte, destination M.Socksaddr) {
	var dataLen int
	for _, bufferSlice := range bufferSlices {
		dataLen += len(bufferSlice)
	}
	c.handlerAccess.RLock()
	handler := c.handler
	buffer := c.readWaitOptions.NewBufferSize(dataLen)
	for _, bufferSlice := range bufferSlices {
		buffer.Write(bufferSlice)
	}
	c.readWaitOptions.PostReturn(buffer)
	if handler == nil {
		c.enqueue(buffer, destination)
	}
	c.handlerAccess.RUnlock()
	if handler != nil {
		handler.NewPacketEx(buffer, destination)
	}
}

func (c *natConn) enqueue(buffer *buf.Buffer, destination M.Socksaddr) {
	size := buffer.Cap() + queuedPacketOverhead
	c.queueAccess.Lock()
	if c.queueClosed || c.queueBytes > 0 && c.queueBytes+size > sessionQueueBytes || !c.service.reserveQueue(size) {
		c.queueAccess.Unlock()
		buffer.Release()
		return
	}
	if c.queueHead > 0 && len(c.queue) == cap(c.queue) && c.queueHead*2 >= len(c.queue) {
		remaining := copy(c.queue, c.queue[c.queueHead:])
		clear(c.queue[remaining:])
		c.queue = c.queue[:remaining]
		c.queueHead = 0
	}
	c.queue = append(c.queue, N.PacketBuffer{Buffer: buffer, Destination: destination})
	c.queueBytes += size
	c.queueAccess.Unlock()
	select {
	case c.queueSignal <- struct{}{}:
	default:
	}
}

func (c *natConn) dequeueLocked() N.PacketBuffer {
	packet := c.queue[c.queueHead]
	c.queue[c.queueHead] = N.PacketBuffer{}
	c.queueHead++
	if c.queueHead == len(c.queue) {
		if cap(c.queue) > 256 {
			c.queue = nil
		} else {
			c.queue = c.queue[:0]
		}
		c.queueHead = 0
	}
	size := packet.Buffer.Cap() + queuedPacketOverhead
	c.queueBytes -= size
	c.service.queueBytes.Add(-int64(size))
	return packet
}

func (c *natConn) lockQueue() error {
	for {
		c.queueAccess.Lock()
		if c.queueHead < len(c.queue) {
			return nil
		}
		c.queueAccess.Unlock()
		select {
		case <-c.queueSignal:
		case <-c.doneChan:
			return io.ErrClosedPipe
		case <-c.readDeadline.Wait():
			return os.ErrDeadlineExceeded
		}
	}
}

func (c *natConn) ReadPacket(buffer *buf.Buffer) (addr M.Socksaddr, err error) {
	err = c.lockQueue()
	if err != nil {
		return
	}
	packet := c.dequeueLocked()
	c.queueAccess.Unlock()
	if packet.Buffer.Len() > buffer.FreeLen() {
		err = io.ErrShortBuffer
	} else {
		_, err = buffer.Write(packet.Buffer.Bytes())
	}
	packet.Buffer.Release()
	return packet.Destination, err
}

func (c *natConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	err := c.writer.WritePacket(buffer, destination)
	if err == nil {
		c.service.cache.GetAndRefresh(c.localAddr.AddrPort())
	}
	return err
}

func (c *natConn) CreatePacketBatchWriter() (N.PacketBatchWriter, bool) {
	writer, created := bufio.CreatePacketBatchWriter(c.writer)
	if !created {
		return nil, false
	}
	return &natPacketBatchWriter{conn: c, writer: writer}, true
}

type natPacketBatchWriter struct {
	conn   *natConn
	writer N.PacketBatchWriter
}

func (w *natPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	err := w.writer.WritePacketBatch(buffers, destinations)
	if err == nil {
		w.conn.service.cache.GetAndRefresh(w.conn.localAddr.AddrPort())
	}
	return err
}

func (w *natPacketBatchWriter) Upstream() any {
	return w.conn
}

func (c *natConn) InitializeReadWaiter(options N.ReadWaitOptions) (needCopy bool) {
	c.handlerAccess.Lock()
	defer c.handlerAccess.Unlock()
	c.readWaitOptions = options
	return false
}

func (c *natConn) WaitReadPacket() (buffer *buf.Buffer, destination M.Socksaddr, err error) {
	err = c.lockQueue()
	if err != nil {
		return
	}
	packet := c.dequeueLocked()
	c.queueAccess.Unlock()
	return c.readWaitOptions.Copy(packet.Buffer), packet.Destination, nil
}

func (c *natConn) CreatePacketBatchReadWaiter() (N.PacketBatchReadWaiter, bool) {
	return c, true
}

func (c *natConn) WaitReadPackets() (buffers []*buf.Buffer, destinations []M.Socksaddr, err error) {
	err = c.lockQueue()
	if err != nil {
		return
	}
	count := min(max(c.readWaitOptions.BatchSize, 1), len(c.queue)-c.queueHead)
	buffers = make([]*buf.Buffer, count)
	destinations = make([]M.Socksaddr, count)
	for index := range buffers {
		packet := c.dequeueLocked()
		buffers[index] = packet.Buffer
		destinations[index] = packet.Destination
	}
	c.queueAccess.Unlock()
	for index, buffer := range buffers {
		buffers[index] = c.readWaitOptions.Copy(buffer)
	}
	return
}

func (c *natConn) SetHandler(handler N.UDPHandlerEx) {
	c.handlerAccess.Lock()
	c.handler = handler
	c.readWaitOptions = N.NewReadWaitOptions(nil, handler)
	c.handlerAccess.Unlock()
	for _, packet := range c.drainQueue(false) {
		handler.NewPacketEx(packet.Buffer, packet.Destination)
	}
}

func (c *natConn) drainQueue(closeQueue bool) []N.PacketBuffer {
	c.queueAccess.Lock()
	defer c.queueAccess.Unlock()
	if closeQueue {
		c.queueClosed = true
	}
	packets := make([]N.PacketBuffer, 0, len(c.queue)-c.queueHead)
	for c.queueHead < len(c.queue) {
		packets = append(packets, c.dequeueLocked())
	}
	return packets
}

func (c *natConn) Timeout() time.Duration {
	rawConn, lifetime, loaded := c.service.cache.PeekWithLifetime(c.localAddr.AddrPort())
	if !loaded || rawConn != c {
		return 0
	}
	return time.Until(lifetime)
}

func (c *natConn) SetTimeout(timeout time.Duration) bool {
	return c.service.cache.UpdateLifetime(c.localAddr.AddrPort(), c, timeout)
}

func (c *natConn) Close() error {
	c.closeOnce.Do(func() {
		close(c.doneChan)
		for _, packet := range c.drainQueue(true) {
			packet.Buffer.Release()
		}
		common.Close(c.handler)
	})
	return nil
}

func (c *natConn) LocalAddr() net.Addr {
	return c.localAddr
}

func (c *natConn) RemoteAddr() net.Addr {
	return M.Socksaddr{}
}

func (c *natConn) SetDeadline(t time.Time) error {
	return os.ErrInvalid
}

func (c *natConn) SetReadDeadline(t time.Time) error {
	c.readDeadline.Set(t)
	return nil
}

func (c *natConn) SetWriteDeadline(t time.Time) error {
	return os.ErrInvalid
}

func (c *natConn) Upstream() any {
	return c.writer
}
