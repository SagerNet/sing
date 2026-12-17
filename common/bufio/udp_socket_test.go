package bufio

import (
	"bytes"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"

	"github.com/stretchr/testify/require"
)

func TestUDPSocket(t *testing.T) {
	t.Parallel()
	for _, network := range []string{"udp4", "udp6"} {
		for _, mode := range []string{"native", "connected", "wrapped"} {
			t.Run(network+"/"+mode, func(t *testing.T) {
				t.Parallel()
				server := listenPacketBatchUDP(t, network)
				var client *net.UDPConn
				if mode == "connected" {
					var err error
					client, err = net.DialUDP(network, nil, server.LocalAddr().(*net.UDPAddr))
					require.NoError(t, err)
					t.Cleanup(func() { client.Close() })
					require.NoError(t, client.SetDeadline(time.Now().Add(3*time.Second)))
				} else {
					client = listenPacketBatchUDP(t, network)
				}
				wrap := func(conn net.PacketConn) N.UDPSocket {
					if mode == "wrapped" {
						conn = struct{ net.PacketConn }{conn}
					}
					return NewUDPSocket(conn, 1500)
				}
				a, b := wrap(client), wrap(server)
				payloads := [][]byte{{1}, {}, bytes.Repeat([]byte{2}, 1500), bytes.Repeat([]byte{3}, 1500), {4}}
				buffers := testBuffersBytes(payloads...)
				defer buf.ReleaseMulti(buffers)
				exchange := func(src, dst N.UDPSocket, receiver *net.UDPConn) {
					t.Helper()
					destination := M.AddrPortFromNet(dst.LocalAddr())
					require.NoError(t, src.SendBatch(buffers, destination))
					n, err := src.WriteToUDPAddrPort([]byte("end"), destination)
					require.NoError(t, err)
					require.Equal(t, 3, n)
					for index, buffer := range buffers {
						require.True(t, bytes.Equal(payloads[index], buffer.Bytes()))
					}
					wants := append(payloads, []byte("end"))
					offset := 0
					err = dst.Receive(func(packets []N.PacketBuffer) {
						require.NotEmpty(t, packets)
						for _, packet := range packets {
							require.Equal(t, M.SocksaddrFromNet(src.LocalAddr()).Unwrap(), packet.Destination)
							require.True(t, bytes.Equal(wants[offset], packet.Buffer.Bytes()))
							clear(packet.Buffer.Bytes())
							offset++
						}
						if offset == len(wants) {
							require.NoError(t, receiver.SetReadDeadline(time.Now()))
						}
					})
					require.ErrorIs(t, err, os.ErrDeadlineExceeded)
					require.Equal(t, len(wants), offset)
				}
				exchange(a, b, server)
				exchange(b, a, client)
				require.NoError(t, a.Close())
				require.ErrorIs(t, a.SendBatch(buffers, M.AddrPortFromNet(b.LocalAddr())), net.ErrClosed)
				for index, buffer := range buffers {
					require.True(t, bytes.Equal(payloads[index], buffer.Bytes()))
				}
			})
		}
	}
}

func TestUDPSocketReceiveSize(t *testing.T) {
	t.Parallel()
	for _, size := range []int{1500, 9000} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			t.Parallel()
			sender := listenPacketBatchUDP(t, "udp4")
			receiver := &testUDPSocketConn{PacketConn: listenPacketBatchUDP(t, "udp4")}
			socket := NewUDPSocket(receiver, size)
			payloads := [][]byte{{1}, bytes.Repeat([]byte{2}, size-1), bytes.Repeat([]byte{3}, size)}
			for _, payload := range payloads {
				_, err := sender.WriteTo(payload, socket.LocalAddr())
				require.NoError(t, err)
			}
			index := 0
			err := socket.Receive(func(packets []N.PacketBuffer) {
				for _, packet := range packets {
					if index == len(payloads)-1 {
						require.NoError(t, socket.Close())
					}
					require.Equal(t, payloads[index], packet.Buffer.Bytes())
					index++
				}
			})
			require.ErrorIs(t, err, net.ErrClosed)
			require.Equal(t, len(payloads), index)
			require.EqualValues(t, 2*size, receiver.readBytes)
		})
	}
}

type testUDPSocketConn struct {
	net.PacketConn
	readBytes int64
}

func (c *testUDPSocketConn) CreateUDPSocket(maxPacketSize int) N.UDPSocket {
	counter := NewCounterPacketConn(NewPacketConn(c.PacketConn), []N.CountFunc{func(n int64) { c.readBytes += n }}, nil)
	return NewUDPSocket(NewNetPacketConn(counter), maxPacketSize)
}
