//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package network

import "golang.org/x/sys/unix"

func socketClosed(fd uintptr) bool {
	_, err := unix.Getpeername(int(fd))
	// XNU returns EINVAL after a reset in CLOSE_WAIT.
	return err == unix.ENOTCONN || err == unix.EINVAL
}
