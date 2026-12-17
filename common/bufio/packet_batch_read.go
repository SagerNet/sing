//go:build linux || netbsd || darwin

package bufio

import (
	"io"
	"net"
	"slices"
	"syscall"
	"unsafe"

	"github.com/sagernet/sing/common/buf"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"golang.org/x/sys/unix"
)

func (w *syscallPacketBatchReadWaiter) WaitReadPackets() (buffers []*buf.Buffer, destinations []M.Socksaddr, err error) {
	err = w.read()
	if err != nil {
		return
	}
	buffers = make([]*buf.Buffer, w.readN)
	destinations = make([]M.Socksaddr, w.readN)
	for i := 0; i < w.readN; i++ {
		buffers[i] = w.buffers[i]
		w.buffers[i] = nil
		destinations[i] = w.destinations[i]
	}
	w.readN = 0
	return
}

func (w *syscallPacketBatchReadWaiter) WaitReadConnectedPackets() (buffers []*buf.Buffer, destination M.Socksaddr, err error) {
	err = w.read()
	if err != nil {
		return
	}
	buffers = make([]*buf.Buffer, w.readN)
	for i := 0; i < w.readN; i++ {
		buffers[i] = w.buffers[i]
		w.buffers[i] = nil
	}
	w.readN = 0
	destination = w.destination
	return
}

func (w *syscallPacketBatchReadWaiter) read() error {
	w.readErr = nil
	w.probe = w.released
	err := w.rawConn.Read(w.readFunc)
	if err == nil && w.readErr != nil {
		if w.readErr == io.EOF {
			err = io.EOF
		} else {
			err = E.Cause(w.readErr, "raw read")
		}
	}
	if err != nil {
		w.releaseBuffers()
		return err
	}
	clear(w.iovecs)
	clear(w.msgvec)
	return nil
}

func (w *syscallPacketBatchReadWaiter) releaseBuffers() {
	clear(w.iovecs)
	clear(w.msgvec)
	buf.ReleaseMulti(w.buffers)
	clear(w.buffers)
	w.readN = 0
	w.released = true
}

// XNU returns 0 for a zero-length recvfrom on an empty socket (observed on
// macOS 27).
func peekPacket(fd int, buffer *[1]byte) syscall.Errno {
	for {
		//nolint:staticcheck
		_, _, errno := unix.Syscall6(unix.SYS_RECVFROM, uintptr(fd), uintptr(unsafe.Pointer(&buffer[0])), 1, unix.MSG_PEEK, 0, 0)
		if errno != syscall.EINTR {
			return errno
		}
	}
}

func newSyscallUDPReceiver(conn *net.UDPConn, options N.ReadWaitOptions) udpReceiver {
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return nil
	}
	reader := &syscallPacketBatchReadWaiter{rawConn: rawConn}
	if remote := conn.RemoteAddr(); remote != nil {
		reader.connected = true
		reader.destination = M.SocksaddrFromNet(remote).Unwrap()
	}
	reader.enableGRO(&options)
	reader.InitializeReadWaiter(options)
	return reader.receive
}

func (w *syscallPacketBatchReadWaiter) receive(handle func([]N.PacketBuffer)) error {
	defer w.releaseBuffers()
	packets := make([]N.PacketBuffer, 0, DefaultPacketReadBatchSize)
	flush := func() {
		handle(packets)
		clear(packets)
		packets = packets[:0]
	}
	emit := func(buffer *buf.Buffer, source M.Socksaddr) {
		packets = append(packets, N.PacketBuffer{Buffer: buffer, Destination: source})
		if len(packets) == cap(packets) {
			flush()
		}
	}
	for {
		err := w.read()
		if err != nil {
			return err
		}
		for index, buffer := range w.buffers[:w.readN] {
			source := w.destination
			if !w.connected {
				source = w.destinations[index]
			}
			segmentSize := w.groSegmentSize(index)
			if segmentSize == 0 || segmentSize >= buffer.Len() {
				emit(buffer, source)
			} else {
				for segment := range slices.Chunk(buffer.Bytes(), segmentSize) {
					emit(buf.As(segment), source)
				}
			}
		}
		if len(packets) > 0 {
			flush()
		}
		for _, buffer := range w.buffers[:w.readN] {
			buffer.Reset()
		}
	}
}
