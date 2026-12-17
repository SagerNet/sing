package bufio_test

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestSegmentedUDP(t *testing.T) {
	t.Parallel()
	receiver, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	defer receiver.Close()
	sender, err := net.DialUDP("udp4", nil, receiver.LocalAddr().(*net.UDPAddr))
	require.NoError(t, err)
	defer sender.Close()
	const mtu = 512
	err = control.Conn(sender, func(fd uintptr) error {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_UDP, unix.UDP_SEGMENT, mtu)
	})
	if errors.Is(err, unix.ENOPROTOOPT) {
		t.Skip("UDP segmentation is unavailable")
	}
	require.NoError(t, err)
	options := N.ReadWaitOptions{MTU: mtu, BatchSize: 2, FrontHeadroom: 16, RearHeadroom: 32, UDPGRO: true}
	reader := bufio.NewPacketBatchReadWaiter(bufio.NewPacketConn(receiver))
	reader.InitializeReadWaiter(options)
	payloads := [][]byte{bytes.Repeat([]byte{1}, mtu), bytes.Repeat([]byte{2}, mtu), []byte("last")}
	_, err = sender.Write(bytes.Join(payloads, nil))
	require.NoError(t, err)
	require.NoError(t, receiver.SetReadDeadline(time.Now().Add(3*time.Second)))
	source := M.SocksaddrFromNet(sender.LocalAddr()).Unwrap()
	var received []*buf.Buffer
	for len(received) < len(payloads) {
		buffers, destinations, err := reader.WaitReadPackets()
		require.NoError(t, err)
		require.LessOrEqual(t, len(buffers), options.BatchSize)
		for _, destination := range destinations {
			require.Equal(t, source, destination)
		}
		received = append(received, buffers...)
	}
	defer buf.ReleaseMulti(received)
	require.Equal(t, payloads, buf.ToSliceMulti(received))
	for _, buffer := range received {
		buffer.ExtendHeader(options.FrontHeadroom)
		buffer.Extend(options.RearHeadroom)
	}
}
