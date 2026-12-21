package network

import (
	"sync"
	"syscall"
	"time"

	E "github.com/sagernet/sing/common/exceptions"
	"github.com/sagernet/sing/common/internal/winsock"
)

// AFD does not report a reset following a TCP FIN.
const tcpCloseCheckInterval = 30 * time.Second

func notifySocketClose(conn syscall.Conn, callback func()) func() {
	rawConn, err := conn.SyscallConn()
	if err != nil {
		if E.IsClosed(err) {
			callback()
		}
		return nil
	}
	var access sync.Mutex
	var timer *time.Timer
	var check func()
	check = func() {
		access.Lock()
		notify := callback
		if notify == nil {
			access.Unlock()
			return
		}
		var info *winsock.TcpInfoV0
		var queryErr error
		err := rawConn.Control(func(fd uintptr) {
			info, queryErr = winsock.GetTcpInfo(fd)
		})
		if info != nil && info.State != 0 {
			if timer == nil {
				timer = time.AfterFunc(tcpCloseCheckInterval, check)
			} else {
				timer.Reset(tcpCloseCheckInterval)
			}
			access.Unlock()
			return
		}
		access.Unlock()
		if info != nil || E.IsClosed(err) || E.IsClosed(queryErr) {
			notify()
		}
	}
	check()
	if timer == nil {
		return nil
	}
	return func() {
		access.Lock()
		callback = nil
		timer.Stop()
		access.Unlock()
	}
}
