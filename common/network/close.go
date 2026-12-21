package network

import (
	"net"

	"github.com/sagernet/sing/common"
)

type CloseNotifier interface {
	NotifyClose(callback func())
}

func NotifyClose(conn net.Conn, callback func()) (stop func()) {
	if notifier, loaded := common.Cast[CloseNotifier](conn); loaded {
		notifier.NotifyClose(callback)
		return nil
	}
	switch socket := common.Top(conn).(type) {
	case *net.TCPConn:
		return notifySocketClose(socket, callback)
	case *net.UnixConn:
		if socket.LocalAddr().Network() == "unix" {
			return notifySocketClose(socket, callback)
		}
	}
	if _, duplex := common.Cast[WriteCloser](conn); !duplex {
		callback()
	}
	return nil
}
