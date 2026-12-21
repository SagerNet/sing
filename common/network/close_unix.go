//go:build linux || darwin || dragonfly || freebsd || netbsd || openbsd

package network

import (
	"syscall"

	E "github.com/sagernet/sing/common/exceptions"
)

func notifySocketClose(conn syscall.Conn, callback func()) func() {
	rawConn, err := conn.SyscallConn()
	if err != nil {
		if E.IsClosed(err) {
			callback()
		}
		return nil
	}
	go func() {
		err := rawConn.Read(socketClosed)
		if err == nil || E.IsClosed(err) {
			callback()
		}
	}()
	return nil
}
