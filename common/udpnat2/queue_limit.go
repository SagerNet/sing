package udpnat

import (
	"runtime"
	"unsafe"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	N "github.com/sagernet/sing/common/network"
)

const queuedPacketOverhead = int(unsafe.Sizeof(buf.Buffer{}) + unsafe.Sizeof(N.PacketBuffer{}))

var sessionQueueBytes, serviceQueueBytes = func() (int, int64) {
	if common.LowMemory || runtime.GOOS == "ios" {
		return 64 * 1024, 4 * 1024 * 1024
	}
	return 208 * 1024, 16 * 1024 * 1024
}()
