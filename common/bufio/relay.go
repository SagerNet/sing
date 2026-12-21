package bufio

import (
	"context"
	"net"
	"sync"

	"github.com/sagernet/sing/common"
	N "github.com/sagernet/sing/common/network"
)

type ConnRelay struct {
	source      net.Conn
	destination net.Conn
	onClose     N.CloseHandlerFunc

	access     sync.Mutex
	halfClosed bool
	pending    int
	closed     bool
	stop       func()
	err        error
}

func NewConnRelay(source, destination net.Conn, onClose N.CloseHandlerFunc) *ConnRelay {
	return &ConnRelay{
		source:      source,
		destination: destination,
		onClose:     onClose,
		pending:     2,
	}
}

func (r *ConnRelay) Finish(download bool, err error) error {
	defer r.done()
	if err != nil {
		r.Close(err)
		return err
	}
	source, destination := r.source, r.destination
	if download {
		source, destination = destination, source
	}
	writer, duplex := N.UnwrapWriteCloser(destination)
	if !duplex {
		r.Close(nil)
		return nil
	}
	err = writer.CloseWrite()
	if err != nil {
		r.Close(err)
		return err
	}
	r.access.Lock()
	watch := !r.halfClosed && !r.closed
	r.halfClosed = true
	r.access.Unlock()
	if watch {
		r.watch(source)
	} else {
		r.Close(nil)
	}
	return nil
}

func (r *ConnRelay) watch(source net.Conn) {
	stop := N.NotifyClose(source, func() { r.Close(nil) })
	if stop == nil {
		return
	}
	r.access.Lock()
	closed := r.closed
	if !closed {
		r.stop = stop
	}
	r.access.Unlock()
	if closed {
		stop()
	}
}

func (r *ConnRelay) Close(err error) {
	r.access.Lock()
	if r.closed {
		r.access.Unlock()
		return
	}
	r.closed = true
	r.pending++
	r.err = err
	stop := r.stop
	r.access.Unlock()
	if stop != nil {
		stop()
	}
	common.Close(r.source, r.destination)
	r.done()
}

func (r *ConnRelay) done() {
	r.access.Lock()
	r.pending--
	last := r.pending == 0
	r.access.Unlock()
	if last && r.onClose != nil {
		r.onClose(r.err)
	}
}

func CopyConn(ctx context.Context, source, destination net.Conn) error {
	done := make(chan error, 1)
	relay := NewConnRelay(source, destination, func(err error) { done <- err })
	stop := context.AfterFunc(ctx, func() { relay.Close(ctx.Err()) })
	defer stop()
	go func() {
		_, err := Copy(destination, source)
		relay.Finish(false, err)
	}()
	_, err := Copy(source, destination)
	relay.Finish(true, err)
	return <-done
}
