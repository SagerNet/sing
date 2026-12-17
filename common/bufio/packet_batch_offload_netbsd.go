package bufio

import "syscall"

type syscallPacketBatchOffload struct{}

func (o *syscallPacketBatchOffload) reset() {}

func (o *syscallPacketBatchOffload) send(descriptor int, messages []mmsghdr, flags int) (int, syscall.Errno) {
	return sendmmsg(descriptor, messages, flags)
}

func (w *syscallPacketBatchReadWaiter) configureGRO(enabled bool) bool {
	return false
}
