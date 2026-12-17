package bufio_test

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"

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
	payloads := [][]byte{[]byte("start"), bytes.Repeat([]byte{1}, mtu), bytes.Repeat([]byte{2}, mtu), []byte("last")}
	_, err = sender.Write(payloads[0])
	require.NoError(t, err)
	require.NoError(t, receiver.SetReadDeadline(time.Now().Add(3*time.Second)))
	source := M.SocksaddrFromNet(sender.LocalAddr()).Unwrap()
	received := 0
	err = bufio.ReadPacketBatches(bufio.NewPacketConn(receiver), mtu, func(packets []N.PacketBuffer) {
		for _, packet := range packets {
			require.Equal(t, source, packet.Destination)
			require.Equal(t, payloads[received], packet.Buffer.Bytes())
			received++
			switch received {
			case 1:
				_, err := sender.Write(bytes.Join(payloads[1:], nil))
				require.NoError(t, err)
			case len(payloads):
				require.NoError(t, receiver.Close())
			}
		}
	})
	require.ErrorIs(t, err, net.ErrClosed)
	require.Equal(t, len(payloads), received)
}
