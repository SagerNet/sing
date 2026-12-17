//go:build !linux

package bufio

import N "github.com/sagernet/sing/common/network"

func createGROPacketBatchReadWaiter(reader N.PacketReader) (N.PacketBatchReadWaiter, bool) {
	return nil, false
}
