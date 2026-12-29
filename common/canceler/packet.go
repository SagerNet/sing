package canceler

import (
	"context"
	"sync"
	"time"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type PacketConn interface {
	N.PacketConn
	Timeout() time.Duration
	SetTimeout(timeout time.Duration) bool
}

type TimerPacketConn struct {
	N.PacketConn
	instance  *Instance
	closeOnce sync.Once
	closeErr  error
}

func NewPacketConn(ctx context.Context, conn N.PacketConn, timeout time.Duration) (context.Context, N.PacketConn) {
	if timeoutConn, isTimeoutConn := common.Cast[PacketConn](conn); isTimeoutConn {
		oldTimeout := timeoutConn.Timeout()
		if oldTimeout > 0 && timeout >= oldTimeout {
			return ctx, conn
		}
		if timeoutConn.SetTimeout(timeout) {
			return ctx, conn
		}
	}
	return NewTimerPacketConn(ctx, conn, timeout)
}

func NewTimerPacketConn(ctx context.Context, conn N.PacketConn, timeout time.Duration) (context.Context, PacketConn) {
	childCtx, cancel := context.WithCancelCause(ctx)
	packetConn := &TimerPacketConn{
		PacketConn: conn,
	}
	packetConn.instance = newInstance(ctx, cancel, timeout, func() {
		_ = packetConn.closeConn()
	})
	return childCtx, packetConn
}

// Deprecated: use NewPacketConn or NewTimerPacketConn instead.
func NewTimeoutPacketConn(ctx context.Context, conn N.PacketConn, timeout time.Duration) (context.Context, PacketConn) {
	return NewTimerPacketConn(ctx, conn, timeout)
}

func (c *TimerPacketConn) ReadPacket(buffer *buf.Buffer) (destination M.Socksaddr, err error) {
	destination, err = c.PacketConn.ReadPacket(buffer)
	if err == nil {
		c.instance.Update()
	}
	return
}

func (c *TimerPacketConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	err := c.PacketConn.WritePacket(buffer, destination)
	if err == nil {
		c.instance.Update()
	}
	return err
}

func (c *TimerPacketConn) Timeout() time.Duration {
	return c.instance.Timeout()
}

func (c *TimerPacketConn) SetTimeout(timeout time.Duration) bool {
	return c.instance.SetTimeout(timeout)
}

func (c *TimerPacketConn) closeConn() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.PacketConn.Close()
	})
	return c.closeErr
}

func (c *TimerPacketConn) Close() error {
	_ = c.instance.Close()
	return c.closeConn()
}

func (c *TimerPacketConn) Upstream() any {
	return c.PacketConn
}
