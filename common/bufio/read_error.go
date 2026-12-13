package bufio

import (
	std_bufio "bufio"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	E "github.com/sagernet/sing/common/exceptions"
)

type ReadErrorWatcher struct {
	access  sync.Mutex
	conn    net.Conn
	done    chan struct{}
	stopped bool
	err     error
}

func (w *ReadErrorWatcher) Watch(conn net.Conn, reader *std_bufio.Reader, interrupt io.Closer) {
	w.access.Lock()
	if w.stopped || reader.Buffered() > 0 || conn.SetReadDeadline(time.Time{}) != nil {
		w.access.Unlock()
		return
	}
	w.conn = conn
	w.done = make(chan struct{})
	w.access.Unlock()
	defer close(w.done)
	_, err := reader.Peek(1)
	if err != nil && !errors.Is(err, io.EOF) && !E.IsTimeout(err) {
		w.err = err
		interrupt.Close()
	}
}

func (w *ReadErrorWatcher) Stop() error {
	w.access.Lock()
	defer w.access.Unlock()
	if !w.stopped {
		w.stopped = true
		if w.done != nil {
			w.conn.SetReadDeadline(time.Now())
			<-w.done
			w.conn.SetReadDeadline(time.Time{})
		}
	}
	return w.err
}
