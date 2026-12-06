package udpnat

import (
	"context"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func TestNatConnPacketBatchReadWaiter(t *testing.T) {
	t.Parallel()

	handler := make(testConnectionHandler, 1)
	service := New(handler, testPrepare(testPacketWriter{}), time.Minute, false)
	source := M.ParseSocksaddr("10.0.0.1:1000")
	service.NewPacket([][]byte{[]byte("a")}, source, M.ParseSocksaddr("1.1.1.1:53"), nil)
	service.NewPacket([][]byte{[]byte("bb")}, source, M.ParseSocksaddr("2.2.2.2:53"), nil)
	service.NewPacket([][]byte{[]byte("ccc")}, source, M.ParseSocksaddr("3.3.3.3:53"), nil)
	conn := <-handler

	readWaiter, created := bufio.CreatePacketBatchReadWaiter(conn)
	if !created {
		t.Fatal("CreatePacketBatchReadWaiter returned false")
	}
	readWaiter.InitializeReadWaiter(N.ReadWaitOptions{BatchSize: 2})
	buffers, destinations, err := readWaiter.WaitReadPackets()
	if err != nil {
		t.Fatal(err)
	}
	defer buf.ReleaseMulti(buffers)
	if len(buffers) != 2 {
		t.Fatalf("batch size mismatch: %d", len(buffers))
	}
	if string(buffers[0].Bytes()) != "a" || string(buffers[1].Bytes()) != "bb" {
		t.Fatalf("unexpected buffers: %q %q", buffers[0].Bytes(), buffers[1].Bytes())
	}
	if destinations[0] != M.ParseSocksaddr("1.1.1.1:53") || destinations[1] != M.ParseSocksaddr("2.2.2.2:53") {
		t.Fatalf("unexpected destinations: %v", destinations)
	}
}

func TestNatConnPacketBatchWriterCreator(t *testing.T) {
	t.Parallel()

	writer := &testPacketBatchWriter{}
	handler := make(testConnectionHandler, 1)
	service := New(handler, testPrepare(writer), time.Minute, false)
	service.NewPacket([][]byte{[]byte("a")}, M.ParseSocksaddr("10.0.0.1:1000"), M.ParseSocksaddr("1.1.1.1:53"), nil)
	conn := <-handler
	batchWriter, created := bufio.CreatePacketBatchWriter(conn)
	if !created {
		t.Fatal("CreatePacketBatchWriter returned false")
	}
	err := batchWriter.WritePacketBatch([]*buf.Buffer{
		buf.As([]byte("a")).ToOwned(),
		buf.As([]byte("bb")).ToOwned(),
	}, []M.Socksaddr{
		M.ParseSocksaddr("1.1.1.1:53"),
		M.ParseSocksaddr("2.2.2.2:53"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if writer.count != 2 {
		t.Fatalf("unexpected write count: %d", writer.count)
	}
}

type testConnectionHandler chan N.PacketConn

func (h testConnectionHandler) NewPacketConnectionEx(ctx context.Context, conn N.PacketConn, source M.Socksaddr, destination M.Socksaddr, onClose N.CloseHandlerFunc) {
	h <- conn
}

func testPrepare(writer N.PacketWriter) PrepareFunc {
	return func(source M.Socksaddr, destination M.Socksaddr, userData any) (bool, context.Context, N.PacketWriter, N.CloseHandlerFunc) {
		return true, context.Background(), writer, nil
	}
}

type testPacketWriter struct{}

func (testPacketWriter) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	buffer.Release()
	return nil
}

type testPacketBatchWriter struct {
	count int
}

func (w *testPacketBatchWriter) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	buffer.Release()
	w.count++
	return nil
}

func (w *testPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	defer buf.ReleaseMulti(buffers)
	w.count += len(buffers)
	return nil
}
