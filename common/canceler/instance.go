package canceler

import (
	"context"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type Instance struct {
	cancelFunc   context.CancelCauseFunc
	onTimeout    func()
	startTime    time.Time
	lastActive   atomic.Int64
	closed       atomic.Bool
	access       sync.Mutex
	timer        *time.Timer
	stopCtxWatch func() bool
	timeout      time.Duration
}

func New(ctx context.Context, cancelFunc context.CancelCauseFunc, timeout time.Duration) *Instance {
	return newInstance(ctx, cancelFunc, timeout, nil)
}

func newInstance(ctx context.Context, cancelFunc context.CancelCauseFunc, timeout time.Duration, onTimeout func()) *Instance {
	instance := &Instance{
		cancelFunc: cancelFunc,
		onTimeout:  onTimeout,
		startTime:  time.Now(),
		timeout:    timeout,
	}
	if ctx.Err() != nil {
		instance.closed.Store(true)
		cancelFunc(context.Cause(ctx))
		return instance
	}
	if timeout <= 0 {
		instance.closed.Store(true)
		cancelFunc(os.ErrDeadlineExceeded)
		if onTimeout != nil {
			onTimeout()
		}
		return instance
	}
	instance.access.Lock()
	instance.timer = time.AfterFunc(timeout, instance.checkTimeout)
	instance.stopCtxWatch = context.AfterFunc(ctx, func() {
		instance.CloseWithError(context.Cause(ctx))
	})
	instance.access.Unlock()
	return instance
}

func (i *Instance) Update() bool {
	if i.closed.Load() {
		return false
	}
	i.lastActive.Store(int64(time.Since(i.startTime)))
	return true
}

func (i *Instance) Timeout() time.Duration {
	i.access.Lock()
	defer i.access.Unlock()
	return i.timeout
}

func (i *Instance) SetTimeout(timeout time.Duration) bool {
	i.access.Lock()
	if i.closed.Load() {
		i.access.Unlock()
		return false
	}
	i.timeout = timeout
	lastActive := time.Duration(i.lastActive.Load())
	remaining := timeout - max(time.Since(i.startTime)-lastActive, 0)
	if remaining > 0 {
		i.timer.Reset(remaining)
		i.access.Unlock()
		return true
	}
	i.closeLocked(os.ErrDeadlineExceeded, true)
	return true
}

func (i *Instance) checkTimeout() {
	i.access.Lock()
	if i.closed.Load() {
		i.access.Unlock()
		return
	}
	lastActive := time.Duration(i.lastActive.Load())
	remaining := i.timeout - max(time.Since(i.startTime)-lastActive, 0)
	if remaining > 0 {
		i.timer.Reset(remaining)
		i.access.Unlock()
		return
	}
	i.closeLocked(os.ErrDeadlineExceeded, true)
}

func (i *Instance) Close() error {
	i.CloseWithError(net.ErrClosed)
	return nil
}

func (i *Instance) CloseWithError(err error) {
	i.access.Lock()
	if i.closed.Load() {
		i.access.Unlock()
		return
	}
	i.closeLocked(err, false)
}

func (i *Instance) closeLocked(err error, timeout bool) {
	i.closed.Store(true)
	if i.timer != nil {
		i.timer.Stop()
	}
	stopCtxWatch := i.stopCtxWatch
	i.stopCtxWatch = nil
	i.access.Unlock()
	if stopCtxWatch != nil {
		stopCtxWatch()
	}
	i.cancelFunc(err)
	if timeout && i.onTimeout != nil {
		i.onTimeout()
	}
}
