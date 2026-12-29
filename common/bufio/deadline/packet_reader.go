package deadline

import (
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type TimeoutPacketReader interface {
	N.NetPacketReader
	SetReadDeadline(t time.Time) error
}

type PacketReader interface {
	TimeoutPacketReader
	N.WithUpstreamReader
	N.ReaderWithUpstream
	io.Closer
}

type packetReader struct {
	TimeoutPacketReader
	access            sync.Mutex
	deadlineAccess    sync.Mutex
	deadline          time.Time
	reading           bool
	inDirectRead      bool
	forwardedDeadline bool
	closed            bool
	result            *packetReadResult
	ready             chan struct{}
	closeChan         chan struct{}
	pipeDeadline      pipeDeadline
}

type packetReadResult struct {
	buffer      *buf.Buffer
	destination M.Socksaddr
	err         error
}

func NewPacketReader(timeoutReader TimeoutPacketReader) PacketReader {
	return &packetReader{
		TimeoutPacketReader: timeoutReader,
		ready:               make(chan struct{}, 1),
		closeChan:           make(chan struct{}),
		pipeDeadline:        makePipeDeadline(),
	}
}

// Deprecated: use NewPacketReader instead.
func NewFallbackPacketReader(timeoutReader TimeoutPacketReader) PacketReader {
	return NewPacketReader(timeoutReader)
}

func (r *packetReader) ReadFrom(p []byte) (n int, addr net.Addr, err error) {
	buffer := buf.With(p)
	destination, err := r.ReadPacket(buffer)
	if err != nil {
		return
	}
	n = buffer.Len()
	if buffer.Start() > 0 {
		copy(p, buffer.Bytes())
	}
	if destination.IsValid() {
		if destination.IsDomain() {
			addr = destination
		} else {
			addr = destination.UDPAddr()
		}
	}
	return
}

func (r *packetReader) ReadPacket(buffer *buf.Buffer) (destination M.Socksaddr, err error) {
	r.access.Lock()
	if r.closed {
		r.access.Unlock()
		return M.Socksaddr{}, net.ErrClosed
	}
	if r.result != nil {
		result := r.result
		r.result = nil
		select {
		case <-r.ready:
		default:
		}
		r.access.Unlock()
		return copyPacketResult(result, buffer)
	}
	if !r.reading && r.deadline.IsZero() {
		r.inDirectRead = true
		r.access.Unlock()
		destination, err = r.TimeoutPacketReader.ReadPacket(buffer)
		r.access.Lock()
		r.inDirectRead = false
		clearForwarded := r.forwardedDeadline
		r.forwardedDeadline = false
		r.access.Unlock()
		if clearForwarded {
			r.deadlineAccess.Lock()
			r.access.Lock()
			shouldClear := !r.inDirectRead && !r.closed
			r.access.Unlock()
			if shouldClear {
				_ = r.TimeoutPacketReader.SetReadDeadline(time.Time{})
			}
			r.deadlineAccess.Unlock()
		}
		return destination, err
	}
	deadlineChan := r.pipeDeadline.wait()
	select {
	case <-deadlineChan:
		r.access.Unlock()
		return M.Socksaddr{}, os.ErrDeadlineExceeded
	default:
	}
	if !r.reading {
		r.reading = true
		go r.pipeReadPacket(max(buffer.FreeLen(), buf.UDPBufferSize))
	}
	r.access.Unlock()

	for {
		select {
		case <-r.ready:
			r.access.Lock()
			if r.closed {
				r.access.Unlock()
				return M.Socksaddr{}, net.ErrClosed
			}
			if r.result != nil {
				result := r.result
				r.result = nil
				r.access.Unlock()
				return copyPacketResult(result, buffer)
			}
			deadlineChan = r.pipeDeadline.wait()
			r.access.Unlock()
		case <-deadlineChan:
			return M.Socksaddr{}, os.ErrDeadlineExceeded
		case <-r.closeChan:
			return M.Socksaddr{}, net.ErrClosed
		}
	}
}

func (r *packetReader) pipeReadPacket(bufferSize int) {
	buffer := buf.NewSize(bufferSize)
	destination, err := r.TimeoutPacketReader.ReadPacket(buffer)
	if err != nil {
		buffer.Release()
		buffer = nil
	}
	r.access.Lock()
	r.reading = false
	if r.closed {
		r.access.Unlock()
		if buffer != nil {
			buffer.Release()
		}
		return
	}
	r.result = &packetReadResult{
		buffer:      buffer,
		destination: destination,
		err:         err,
	}
	select {
	case r.ready <- struct{}{}:
	default:
	}
	r.access.Unlock()
}

func copyPacketResult(result *packetReadResult, buffer *buf.Buffer) (M.Socksaddr, error) {
	if result.buffer != nil {
		_, _ = buffer.Write(result.buffer.Bytes())
		result.buffer.Release()
	}
	return result.destination, result.err
}

func (r *packetReader) SetReadDeadline(t time.Time) error {
	r.access.Lock()
	if r.closed {
		r.access.Unlock()
		return net.ErrClosed
	}
	r.deadline = t
	r.pipeDeadline.set(t)
	forward := r.inDirectRead
	if forward {
		r.forwardedDeadline = true
	}
	r.access.Unlock()
	if forward {
		r.deadlineAccess.Lock()
		r.access.Lock()
		shouldForward := r.inDirectRead && !r.closed
		latest := r.deadline
		r.access.Unlock()
		if shouldForward {
			_ = r.TimeoutPacketReader.SetReadDeadline(latest)
		}
		r.deadlineAccess.Unlock()
	}
	return nil
}

func (r *packetReader) ReaderReplaceable() bool {
	r.access.Lock()
	defer r.access.Unlock()
	return !r.closed && !r.reading && !r.inDirectRead && r.result == nil && r.deadline.IsZero()
}

func (r *packetReader) UpstreamReader() any {
	return r.TimeoutPacketReader
}

func (r *packetReader) Close() error {
	r.access.Lock()
	if r.closed {
		r.access.Unlock()
		return nil
	}
	r.closed = true
	close(r.closeChan)
	r.pipeDeadline.set(time.Time{})
	result := r.result
	r.result = nil
	r.access.Unlock()
	if result != nil && result.buffer != nil {
		result.buffer.Release()
	}
	return nil
}
