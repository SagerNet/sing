package udpnat

import (
	"context"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type testCountingHandler struct {
	delivered *atomic.Int64
}

func (h testCountingHandler) NewPacketEx(buffer *buf.Buffer, _ M.Socksaddr) {
	h.delivered.Add(1)
	buffer.Release()
}

type testPushConnectionHandler struct {
	delivered *atomic.Int64
}

func (h testPushConnectionHandler) NewPacketConnectionEx(_ context.Context, conn N.PacketConn, _ M.Socksaddr, _ M.Socksaddr, _ N.CloseHandlerFunc) {
	conn.(*natConn).SetHandler(testCountingHandler{h.delivered})
}

func TestServiceDeliversFirstPacket(t *testing.T) {
	t.Parallel()

	var delivered atomic.Int64
	prepare := func(M.Socksaddr, M.Socksaddr, any) (bool, context.Context, N.PacketWriter, N.CloseHandlerFunc) {
		return true, context.Background(), testPacketWriter{}, nil
	}
	service := New(testPushConnectionHandler{&delivered}, prepare, time.Minute, false)
	const flows = 100000
	destination := M.ParseSocksaddr("1.1.1.1:53")
	for i := 0; i < flows; i++ {
		source := M.SocksaddrFromNetIP(netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)}), 1024))
		service.NewPacket([][]byte{[]byte("a")}, source, destination, nil)
		if i%1000 == 999 {
			service.Purge()
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for delivered.Load() < flows && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if lost := flows - delivered.Load(); lost != 0 {
		t.Fatalf("%d of %d first packets lost", lost, flows)
	}
}
