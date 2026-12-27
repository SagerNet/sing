package canceler

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"github.com/stretchr/testify/require"
)

func newUDPPacketConn(t *testing.T) (*net.UDPConn, *net.UDPConn) {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	client, err := net.DialUDP("udp4", nil, server.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	t.Cleanup(func() {
		server.Close()
		client.Close()
	})
	return server, client
}

func TestTimeoutPacketConnBatch(t *testing.T) {
	server, client := newUDPPacketConn(t)
	conn := bufio.NewPacketConn(server)
	ctx, wrapped := NewTimeoutPacketConn(context.Background(), conn, 200*time.Millisecond)
	readWaiter, created := wrapped.(N.PacketBatchReadWaitCreator).CreatePacketBatchReadWaiter()
	if !created {
		t.Skip("batch packet reads unavailable")
	}
	require.NotNil(t, readWaiter)
	writer, created := wrapped.(N.PacketBatchWriteCreator).CreatePacketBatchWriter()
	require.True(t, created)
	require.NotNil(t, writer)
	needCopy := readWaiter.InitializeReadWaiter(N.ReadWaitOptions{BatchSize: 2})
	require.False(t, needCopy)

	for _, payload := range []string{"first", "second"} {
		_, err := client.Write([]byte(payload))
		require.NoError(t, err)
	}
	buffers, destinations, err := readWaiter.WaitReadPackets()
	require.NoError(t, err)
	require.Len(t, buffers, 2)
	require.Len(t, destinations, 2)
	for _, buffer := range buffers {
		buffer.Release()
	}

	dest := M.SocksaddrFromNet(client.LocalAddr())
	require.NoError(t, writer.WritePacketBatch([]*buf.Buffer{buf.As([]byte("reply"))}, []M.Socksaddr{dest}))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(time.Second)))
	reply := make([]byte, 16)
	n, err := client.Read(reply)
	require.NoError(t, err)
	require.Equal(t, "reply", string(reply[:n]))

	select {
	case <-ctx.Done():
		t.Fatal("context canceled while active")
	default:
	}

	_, _, err = readWaiter.WaitReadPackets()
	require.Error(t, err)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle timeout not applied")
	}
	require.True(t, errors.Is(context.Cause(ctx), os.ErrDeadlineExceeded))
}

func TestTimerPacketConnBatch(t *testing.T) {
	server, client := newUDPPacketConn(t)
	ctx, cancel := context.WithCancelCause(context.Background())
	t.Cleanup(func() { cancel(net.ErrClosed) })
	conn := &TimerPacketConn{
		PacketConn: bufio.NewPacketConn(server),
		instance:   New(ctx, cancel, 200*time.Millisecond),
	}
	readWaiter, created := conn.CreatePacketBatchReadWaiter()
	if !created {
		t.Skip("batch packet reads unavailable")
	}
	require.NotNil(t, readWaiter)
	writer, created := conn.CreatePacketBatchWriter()
	require.True(t, created)
	require.NotNil(t, writer)
	needCopy := readWaiter.InitializeReadWaiter(N.ReadWaitOptions{BatchSize: 2})
	require.False(t, needCopy)

	for _, payload := range []string{"first", "second"} {
		_, err := client.Write([]byte(payload))
		require.NoError(t, err)
	}
	buffers, destinations, err := readWaiter.WaitReadPackets()
	require.NoError(t, err)
	require.Len(t, buffers, 2)
	require.Len(t, destinations, 2)
	for _, buffer := range buffers {
		buffer.Release()
	}

	dest := M.SocksaddrFromNet(client.LocalAddr())
	require.NoError(t, writer.WritePacketBatch([]*buf.Buffer{buf.As([]byte("reply"))}, []M.Socksaddr{dest}))
	require.NoError(t, client.SetReadDeadline(time.Now().Add(time.Second)))
	reply := make([]byte, 16)
	n, err := client.Read(reply)
	require.NoError(t, err)
	require.Equal(t, "reply", string(reply[:n]))

	select {
	case <-ctx.Done():
		t.Fatal("context canceled while active")
	default:
	}

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("idle timeout not applied")
	}
	require.True(t, errors.Is(context.Cause(ctx), os.ErrDeadlineExceeded))
}
