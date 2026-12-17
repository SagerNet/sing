package bufio

import (
	"encoding/binary"
	"syscall"
	"unsafe"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"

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

func (w *syscallPacketBatchReadWaiter) configureGRO(enabled bool) bool {
	if enabled == (w.controls != nil) {
		return enabled
	}
	value := 0
	if enabled {
		value = 1
	}
	err := control.Raw(w.rawConn, func(fd uintptr) error {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_UDP, unix.UDP_GRO, value)
	})
	if err != nil {
		return w.controls != nil
	}
	return enabled
}

func (w *syscallPacketBatchReadWaiter) WaitReadPackets() ([]*buf.Buffer, []M.Socksaddr, error) {
	if w.controls == nil {
		return w.readPackets()
	}
	if w.readIndex == w.readN {
		w.readIndex = 0
		if err := w.read(); err != nil {
			return nil, nil, err
		}
	}
	var segmentSizes [DefaultBatchSize]int
	count := 0
	for i := w.readIndex; i < w.readN && count < w.options.BatchSize; i++ {
		segmentSize := groSegmentSize(w.controls[i])
		segmentSizes[i] = segmentSize
		if segmentSize == 0 || w.buffers[i].Len() <= segmentSize {
			count++
		} else {
			count += (w.buffers[i].Len() + segmentSize - 1) / segmentSize
		}
	}
	count = min(count, w.options.BatchSize)
	buffers := make([]*buf.Buffer, count)
	destinations := make([]M.Socksaddr, count)
	for i := range buffers {
		packet := w.buffers[w.readIndex]
		destinations[i] = w.destinations[w.readIndex]
		segmentSize := segmentSizes[w.readIndex]
		if segmentSize > 0 && packet.Len() > segmentSize {
			segment := w.options.NewBufferSize(segmentSize)
			copy(segment.Extend(segmentSize), packet.To(segmentSize))
			w.options.PostReturn(segment)
			buffers[i] = segment
			packet.Advance(segmentSize)
		} else {
			buffers[i] = packet
			w.buffers[w.readIndex] = nil
			w.readIndex++
		}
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
