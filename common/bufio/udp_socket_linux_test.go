package bufio

import (
	"bytes"
	"errors"
	"net"
	"testing"

	"github.com/sagernet/sing/common/control"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestUDPSocketSegmentation(t *testing.T) {
	t.Parallel()
	for _, network := range []string{"udp4", "udp6"} {
		t.Run(network, func(t *testing.T) {
			t.Parallel()
			const segmentSize = 512
			sender := listenPacketBatchUDP(t, network)
			receiver := listenPacketBatchUDP(t, network)
			err := control.Conn(sender, func(fd uintptr) error {
				return unix.SetsockoptInt(int(fd), unix.IPPROTO_UDP, unix.UDP_SEGMENT, segmentSize)
			})
			if errors.Is(err, unix.ENOPROTOOPT) {
				t.Skip("UDP segmentation is unavailable")
			}
			require.NoError(t, err)
			socket := NewUDPSocket(receiver, segmentSize)
			var payloads [][]byte
			for range 3 {
				start := len(payloads)
				for range 32 {
					payloads = append(payloads, bytes.Repeat([]byte{byte(len(payloads))}, segmentSize))
				}
				payloads = append(payloads, []byte("last"))
				_, err = sender.WriteTo(bytes.Join(payloads[start:], nil), socket.LocalAddr())
				require.NoError(t, err)
			}
			received := 0
			err = socket.Receive(func(packets []N.PacketBuffer) {
				require.NotEmpty(t, packets)
				require.LessOrEqual(t, len(packets), DefaultPacketReadBatchSize)
				for _, packet := range packets {
					require.Equal(t, M.SocksaddrFromNet(sender.LocalAddr()).Unwrap(), packet.Destination)
					require.Equal(t, payloads[received], packet.Buffer.Bytes())
					clear(packet.Buffer.Bytes())
					received++
				}
				if received == len(payloads) {
					require.NoError(t, socket.Close())
				}
			})
			require.ErrorIs(t, err, net.ErrClosed)
			require.Equal(t, len(payloads), received)
		})
	}
}
