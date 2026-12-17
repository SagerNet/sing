package bufio

import (
	"encoding/binary"
	"syscall"
	"unsafe"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"golang.org/x/sys/unix"
)

type syscallPacketBatchOffload struct {
	disabled bool
	messages []mmsghdr
	controls [][24]byte
	counts   []int
}

func (o *syscallPacketBatchOffload) reset() {
	clear(o.messages[:cap(o.messages)])
}

func (o *syscallPacketBatchOffload) send(descriptor int, messages []mmsghdr, flags int) (int, syscall.Errno) {
	if o.disabled || len(messages) < 2 {
		return sendmmsg(descriptor, messages, flags)
	}
	o.messages = growSlice(o.messages, len(messages))
	o.controls = growSlice(o.controls, len(messages))
	o.counts = growSlice(o.counts, len(messages))
	messageCount := 0
	for start := 0; start < len(messages); {
		first := messages[start].msgHdr
		end := start + 1
		if first.Iovlen == 1 && first.Iov.Len > 0 {
			segmentSize := int(first.Iov.Len)
			length := segmentSize
			for end < len(messages) && end-start < 64 {
				next := messages[end].msgHdr
				if next.Iovlen != 1 || next.Iov.Len == 0 || int(next.Iov.Len) > segmentSize || length+int(next.Iov.Len) > 65507 || next.Namelen != first.Namelen {
					break
				}
				if first.Name != nil && *(*unix.RawSockaddrAny)(unsafe.Pointer(first.Name)) != *(*unix.RawSockaddrAny)(unsafe.Pointer(next.Name)) {
					break
				}
				length += int(next.Iov.Len)
				end++
				if int(next.Iov.Len) < segmentSize {
					break
				}
			}
			if end-start > 1 {
				controlData := o.controls[messageCount][:unix.CmsgSpace(2)]
				clear(controlData)
				header := (*unix.Cmsghdr)(unsafe.Pointer(&controlData[0]))
				header.Level = unix.IPPROTO_UDP
				header.Type = unix.UDP_SEGMENT
				header.SetLen(unix.CmsgLen(2))
				binary.NativeEndian.PutUint16(controlData[unix.CmsgLen(0):], uint16(segmentSize))
				first.Control = &controlData[0]
				first.SetControllen(len(controlData))
				first.SetIovlen(end - start)
			}
		}
		o.messages[messageCount] = mmsghdr{msgHdr: first}
		o.counts[messageCount] = end - start
		messageCount++
		start = end
	}
	if messageCount == len(messages) {
		return sendmmsg(descriptor, messages, flags)
	}
	count, errno := sendmmsg(descriptor, o.messages[:messageCount], flags)
	if errno != 0 {
		switch errno {
		case unix.EINVAL, unix.EIO, unix.ENOPROTOOPT, unix.EOPNOTSUPP:
			o.disabled = true
			return sendmmsg(descriptor, messages, flags)
		case unix.EMSGSIZE:
			return sendmmsg(descriptor, messages, flags)
		}
		return 0, errno
	}
	sent := 0
	for index := range count {
		sent += o.counts[index]
	}
	return sent, 0
}

type groPacketBatchReadWaiter struct {
	reader  syscallPacketBatchReadWaiter
	options N.ReadWaitOptions
	index   int
}

func createGROPacketBatchReadWaiter(reader N.PacketReader) (N.PacketBatchReadWaiter, bool) {
	conn, ok := N.CastPacketReader[*ExtendedUDPConn](reader)
	if !ok {
		return nil, false
	}
	rawConn, err := conn.SyscallConn()
	if err != nil {
		return nil, false
	}
	err = control.Raw(rawConn, func(fd uintptr) error {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_UDP, unix.UDP_GRO, 1)
	})
	if err != nil {
		return nil, false
	}
	return &groPacketBatchReadWaiter{reader: syscallPacketBatchReadWaiter{rawConn: rawConn}}, true
}

func (w *groPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) bool {
	if options.BatchSize <= 0 {
		options.BatchSize = DefaultPacketReadBatchSize
	}
	w.index = 0
	w.options = options
	options.BatchSize = min(options.BatchSize, DefaultBatchSize)
	w.reader.controls = make([][]byte, options.BatchSize)
	for i := range w.reader.controls {
		w.reader.controls[i] = make([]byte, 128)
	}
	return w.reader.InitializeReadWaiter(options)
}

func (w *groPacketBatchReadWaiter) WaitReadPackets() ([]*buf.Buffer, []M.Socksaddr, error) {
	r := &w.reader
	if w.index == r.readN {
		w.index = 0
		if err := r.read(); err != nil {
			return nil, nil, err
		}
	}
	buffers := make([]*buf.Buffer, 0, r.readN-w.index)
	destinations := make([]M.Socksaddr, 0, cap(buffers))
	for w.index < r.readN && len(buffers) < w.options.BatchSize {
		packet := r.buffers[w.index]
		destination := r.destinations[w.index]
		segmentSize := groSegmentSize(r.controls[w.index])
		if segmentSize == 0 {
			buffers = append(buffers, packet)
			destinations = append(destinations, destination)
		} else {
			for !packet.IsEmpty() {
				if len(buffers) == w.options.BatchSize {
					return buffers, destinations, nil
				}
				size := min(segmentSize, packet.Len())
				segment := w.options.NewBufferSize(size)
				copy(segment.Extend(size), packet.To(size))
				w.options.PostReturn(segment)
				buffers = append(buffers, segment)
				destinations = append(destinations, destination)
				packet.Advance(size)
			}
			packet.Release()
		}
		r.buffers[w.index] = nil
		w.index++
	}
	return buffers, destinations, nil
}

func groSegmentSize(data []byte) int {
	for len(data) >= unix.CmsgLen(0) {
		header, value, rest, err := unix.ParseOneSocketControlMessage(data)
		if err != nil {
			break
		}
		if header.Level == unix.IPPROTO_UDP && header.Type == unix.UDP_GRO && len(value) >= 4 {
			return int(binary.NativeEndian.Uint32(value))
		}
		data = rest
	}
	return 0
}
