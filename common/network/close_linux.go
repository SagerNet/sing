package network

import "golang.org/x/sys/unix"

func socketClosed(fd uintptr) bool {
	poll := []unix.PollFd{{Fd: int32(fd)}}
	for {
		_, err := unix.Poll(poll, 0)
		if err != unix.EINTR {
			return poll[0].Revents&(unix.POLLHUP|unix.POLLERR) != 0
		}
	}
}
