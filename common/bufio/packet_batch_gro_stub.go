//go:build darwin || netbsd

package bufio

import N "github.com/sagernet/sing/common/network"

func (w *syscallPacketBatchReadWaiter) enableGRO(options *N.ReadWaitOptions) {
}

func (w *syscallPacketBatchReadWaiter) groSegmentSize(index int) int {
	return 0
}
