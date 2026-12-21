// Copyright 2010 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package pipe

import (
	"io"
	"net"
	"os"
	"sync"
	"time"

	N "github.com/sagernet/sing/common/network"
)

// Deadline is an abstraction for handling timeouts.
type Deadline struct {
	mu     sync.Mutex // Guards timer and cancel
	timer  *time.Timer
	cancel chan struct{} // Must be non-nil
}

func MakeDeadline() Deadline {
	return Deadline{cancel: make(chan struct{})}
}

// Set sets the point in time when the deadline will time out.
// A timeout event is signaled by closing the channel returned by waiter.
// Once a timeout has occurred, the deadline can be refreshed by specifying a
// t value in the future.
//
// A zero value for t prevents timeout.
func (d *Deadline) Set(t time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.timer != nil && !d.timer.Stop() {
		<-d.cancel // Wait for the timer callback to finish and close cancel
	}
	d.timer = nil

	// Time is zero, then there is no deadline.
	closed := isClosedChan(d.cancel)
	if t.IsZero() {
		if closed {
			d.cancel = make(chan struct{})
		}
		return
	}

	// Time in the future, setup a timer to cancel in the future.
	if dur := time.Until(t); dur > 0 {
		if closed {
			d.cancel = make(chan struct{})
		}
		cancel := d.cancel
		d.timer = time.AfterFunc(dur, func() {
			close(cancel)
		})
		return
	}

	// Time in the past, so close immediately.
	if !closed {
		close(d.cancel)
	}
}

// Wait returns a channel that is closed when the deadline is exceeded.
func (d *Deadline) Wait() chan struct{} {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cancel
}

func isClosedChan(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

type pipeState struct {
	mu        sync.Mutex
	callbacks []func()
}

type pipe struct {
	wrMu sync.Mutex // Serialize Write operations

	// Used by local Read to interact with remote Write.
	// Successful receive on rdRx is always followed by send on rdTx.
	rdRx <-chan []byte
	rdTx chan<- int

	// Used by local Write to interact with remote Read.
	// Successful send on wrTx is always followed by receive on wrRx.
	wrTx chan<- []byte
	wrRx <-chan int

	state  *pipeState
	rdDone chan struct{}
	wrDone chan struct{}
	closed bool

	readDeadline  Deadline
	writeDeadline Deadline

	readWaitOptions N.ReadWaitOptions
}

// Pipe creates a synchronous, in-memory, full duplex
// network connection; both ends implement the Conn interface.
// Reads on one end are matched with writes on the other,
// copying data directly between the two; there is no internal
// buffering.
func Pipe() (net.Conn, net.Conn) {
	cb1 := make(chan []byte)
	cb2 := make(chan []byte)
	cn1 := make(chan int)
	cn2 := make(chan int)
	state := new(pipeState)
	done1 := make(chan struct{})
	done2 := make(chan struct{})

	p1 := &pipe{
		rdRx: cb1, rdTx: cn1,
		wrTx: cb2, wrRx: cn2,
		state: state, rdDone: done1, wrDone: done2,
		readDeadline:  MakeDeadline(),
		writeDeadline: MakeDeadline(),
	}
	p2 := &pipe{
		rdRx: cb2, rdTx: cn2,
		wrTx: cb1, wrRx: cn1,
		state: state, rdDone: done2, wrDone: done1,
		readDeadline:  MakeDeadline(),
		writeDeadline: MakeDeadline(),
	}
	return p1, p2
}

func (*pipe) LocalAddr() net.Addr  { return pipeAddr{} }
func (*pipe) RemoteAddr() net.Addr { return pipeAddr{} }

func (p *pipe) Read(b []byte) (int, error) {
	data, err := p.receive()
	if err != nil {
		return 0, err
	}
	n := copy(b, data)
	p.rdTx <- n
	return n, nil
}

func (p *pipe) receive() ([]byte, error) {
	if isClosedChan(p.rdDone) {
		return nil, p.readError()
	}
	deadline := p.readDeadline.Wait()
	if !isClosedChan(deadline) {
		select {
		case data := <-p.rdRx:
			return data, nil
		case <-p.rdDone:
			return nil, p.readError()
		case <-deadline:
		}
	}
	return nil, &net.OpError{Op: "read", Net: "pipe", Err: os.ErrDeadlineExceeded}
}

func (p *pipe) readError() error {
	p.state.mu.Lock()
	defer p.state.mu.Unlock()
	if p.closed {
		return io.ErrClosedPipe
	}
	return io.EOF
}

func (p *pipe) Write(b []byte) (int, error) {
	n, err := p.write(b)
	if err != nil && err != io.ErrClosedPipe {
		err = &net.OpError{Op: "write", Net: "pipe", Err: err}
	}
	return n, err
}

func (p *pipe) write(b []byte) (n int, err error) {
	switch {
	case isClosedChan(p.wrDone):
		return 0, io.ErrClosedPipe
	case isClosedChan(p.writeDeadline.Wait()):
		return 0, os.ErrDeadlineExceeded
	}

	p.wrMu.Lock() // Ensure entirety of b is written together
	defer p.wrMu.Unlock()
	for once := true; once || len(b) > 0; once = false {
		select {
		case p.wrTx <- b:
			nw := <-p.wrRx
			b = b[nw:]
			n += nw
		case <-p.wrDone:
			return n, io.ErrClosedPipe
		case <-p.writeDeadline.Wait():
			return n, os.ErrDeadlineExceeded
		}
	}
	return n, nil
}

func (p *pipe) SetDeadline(t time.Time) error {
	if isClosedChan(p.rdDone) && isClosedChan(p.wrDone) {
		return io.ErrClosedPipe
	}
	p.readDeadline.Set(t)
	p.writeDeadline.Set(t)
	return nil
}

func (p *pipe) SetReadDeadline(t time.Time) error {
	if isClosedChan(p.rdDone) {
		return io.ErrClosedPipe
	}
	p.readDeadline.Set(t)
	return nil
}

func (p *pipe) SetWriteDeadline(t time.Time) error {
	if isClosedChan(p.wrDone) {
		return io.ErrClosedPipe
	}
	p.writeDeadline.Set(t)
	return nil
}

func (p *pipe) NotifyClose(callback func()) {
	p.state.mu.Lock()
	if isClosedChan(p.rdDone) && isClosedChan(p.wrDone) {
		p.state.mu.Unlock()
		callback()
		return
	}
	p.state.callbacks = append(p.state.callbacks, callback)
	p.state.mu.Unlock()
}

func (p *pipe) CloseWrite() error {
	return p.shutdown(false)
}

func (p *pipe) Close() error {
	return p.shutdown(true)
}

func (p *pipe) shutdown(full bool) error {
	p.state.mu.Lock()
	if full {
		p.closed = true
		if !isClosedChan(p.rdDone) {
			close(p.rdDone)
		}
	}
	if !isClosedChan(p.wrDone) {
		close(p.wrDone)
	}
	if !isClosedChan(p.rdDone) {
		p.state.mu.Unlock()
		return nil
	}
	callbacks := p.state.callbacks
	p.state.callbacks = nil
	p.state.mu.Unlock()
	for _, callback := range callbacks {
		callback()
	}
	return nil
}
