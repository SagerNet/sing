package bufio

import (
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func NewPacketBatchReadWaiter(reader N.PacketReader) N.PacketBatchReadWaiter {
	if waiter, created := CreatePacketBatchReadWaiter(reader); created {
		return waiter
	}
	return &fallbackPacketBatchReadWaiter{reader: reader}
}

type fallbackPacketBatchReadWaiter struct {
	reader  N.PacketReader
	options N.ReadWaitOptions
}

func (w *fallbackPacketBatchReadWaiter) InitializeReadWaiter(options N.ReadWaitOptions) bool {
	w.options = options
	return false
}

func (w *fallbackPacketBatchReadWaiter) WaitReadPackets() ([]*buf.Buffer, []M.Socksaddr, error) {
	buffer := w.options.NewPacketBuffer()
	destination, err := w.reader.ReadPacket(buffer)
	if err != nil {
		buffer.Release()
		return nil, nil, err
	}
	w.options.PostReturn(buffer)
	return []*buf.Buffer{buffer}, []M.Socksaddr{destination}, nil
}

func CreatePacketBatchWriter(writer N.PacketWriter) (N.PacketBatchWriter, bool) {
	if batchCreator, isBatchCreator := writer.(N.PacketBatchWriteCreator); isBatchCreator {
		return batchCreator.CreatePacketBatchWriter()
	}
	if batchWriter, isBatchWriter := writer.(N.PacketBatchWriter); isBatchWriter {
		return batchWriter, true
	}
	if batchWriter, created := createSyscallPacketBatchWriter(writer); created {
		return batchWriter, true
	}
	if u, ok := writer.(N.WriterWithUpstream); ok && u.WriterReplaceable() {
		if u, ok := writer.(N.WithUpstreamWriter); ok {
			return CreatePacketBatchWriter(u.UpstreamWriter().(N.PacketWriter))
		}
		if u, ok := writer.(common.WithUpstream); ok {
			return CreatePacketBatchWriter(u.Upstream().(N.PacketWriter))
		}
	}
	return nil, false
}

func CreateConnectedPacketBatchWriter(writer N.PacketWriter) (N.ConnectedPacketBatchWriter, bool) {
	if batchCreator, isBatchCreator := writer.(N.ConnectedPacketBatchWriteCreator); isBatchCreator {
		return batchCreator.CreateConnectedPacketBatchWriter()
	}
	if batchWriter, isBatchWriter := writer.(N.ConnectedPacketBatchWriter); isBatchWriter {
		return batchWriter, true
	}
	if batchWriter, created := createSyscallConnectedPacketBatchWriter(writer); created {
		return batchWriter, true
	}
	if u, ok := writer.(N.WriterWithUpstream); !ok || !u.WriterReplaceable() {
		return nil, false
	}
	if u, ok := writer.(N.WithUpstreamWriter); ok {
		return CreateConnectedPacketBatchWriter(u.UpstreamWriter().(N.PacketWriter))
	}
	if u, ok := writer.(common.WithUpstream); ok {
		return CreateConnectedPacketBatchWriter(u.Upstream().(N.PacketWriter))
	}
	return nil, false
}

func NewPacketBatchWriter(writer N.PacketWriter) N.PacketBatchWriter {
	if batchWriter, created := CreatePacketBatchWriter(writer); created {
		return batchWriter
	}
	return &fallbackPacketBatchWriter{writer}
}

func NewConnectedPacketBatchWriter(writer N.PacketWriter) N.ConnectedPacketBatchWriter {
	if batchWriter, created := CreateConnectedPacketBatchWriter(writer); created {
		return batchWriter
	}
	return &fallbackConnectedPacketBatchWriter{writer}
}

type fallbackPacketBatchWriter struct {
	writer N.PacketWriter
}

func (w *fallbackPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, destinations []M.Socksaddr) error {
	var messageTooLongErr error
	for index, buffer := range buffers {
		err := w.writer.WritePacket(buffer, destinations[index])
		if err != nil {
			buffer.Leak()
			if N.IsPacketTooBig(err) {
				messageTooLongErr = err
				continue
			}
			buf.ReleaseMulti(buffers[index+1:])
			return err
		}
	}
	return messageTooLongErr
}

type fallbackConnectedPacketBatchWriter struct {
	writer N.PacketWriter
}

func (w *fallbackConnectedPacketBatchWriter) WriteConnectedPacketBatch(buffers []*buf.Buffer) error {
	var messageTooLongErr error
	for index, buffer := range buffers {
		err := w.writer.WritePacket(buffer, M.Socksaddr{})
		if err != nil {
			buffer.Leak()
			if N.IsPacketTooBig(err) {
				messageTooLongErr = err
				continue
			}
			buf.ReleaseMulti(buffers[index+1:])
			return err
		}
	}
	return messageTooLongErr
}
