package bufio

import (
	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

func ReadPacketBatches(reader N.PacketReader, mtu int, handle func([]N.PacketBuffer)) error {
	type batchReader interface {
		ReadPacketBatches(mtu int, handle func([]N.PacketBuffer)) error
	}
	if source, ok := reader.(batchReader); ok {
		return source.ReadPacketBatches(mtu, handle)
	}
	options := N.ReadWaitOptions{MTU: mtu, ReadOverhead: N.CalculateReaderOverhead(reader), BatchSize: DefaultPacketReadBatchSize}
	var read func([]N.PacketBuffer) ([]*buf.Buffer, error)
	if waiter, created := CreatePacketBatchReadWaiter(reader); created {
		if source, ok := waiter.(batchReader); ok {
			return source.ReadPacketBatches(mtu, handle)
		}
		waiter.InitializeReadWaiter(options)
		read = func(packets []N.PacketBuffer) ([]*buf.Buffer, error) {
			buffers, sources, err := waiter.WaitReadPackets()
			for i, buffer := range buffers {
				packets[i] = N.PacketBuffer{Buffer: buffer, Destination: sources[i].Unwrap()}
			}
			return buffers, err
		}
	} else if waiter, created := CreateConnectedPacketBatchReadWaiter(reader); created {
		if source, ok := waiter.(batchReader); ok {
			return source.ReadPacketBatches(mtu, handle)
		}
		waiter.InitializeReadWaiter(options)
		read = func(packets []N.PacketBuffer) ([]*buf.Buffer, error) {
			buffers, source, err := waiter.WaitReadConnectedPackets()
			for i, buffer := range buffers {
				packets[i] = N.PacketBuffer{Buffer: buffer, Destination: source.Unwrap()}
			}
			return buffers, err
		}
	} else {
		buffer := options.NewPacketBuffer()
		defer buffer.Release()
		var packet [1]N.PacketBuffer
		for {
			buffer.Reset()
			source, err := reader.ReadPacket(buffer)
			if err != nil {
				return err
			}
			packet[0] = N.PacketBuffer{Buffer: buffer, Destination: source.Unwrap()}
			handle(packet[:])
		}
	}
	packets := make([]N.PacketBuffer, options.BatchSize)
	for {
		buffers, err := read(packets)
		if err != nil {
			return err
		}
		handle(packets[:len(buffers)])
		clear(packets[:len(buffers)])
		buf.ReleaseMulti(buffers)
	}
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
	if conn, ok := N.CastPacketWriter[*ExtendedUDPConn](writer); ok && conn.RemoteAddr() != nil {
		return &connectedPacketBatchWriter{NewConnectedPacketBatchWriter(NewUnbindPacketConn(conn.UDPConn))}
	}
	return &fallbackPacketBatchWriter{writer}
}

type connectedPacketBatchWriter struct {
	N.ConnectedPacketBatchWriter
}

func (w *connectedPacketBatchWriter) WritePacketBatch(buffers []*buf.Buffer, _ []M.Socksaddr) error {
	return w.WriteConnectedPacketBatch(buffers)
}

func (w *connectedPacketBatchWriter) SendPacketBatch(packets []*buf.Buffer, _ M.Socksaddr) error {
	return w.WriteConnectedPacketBatch(common.Map(packets, func(packet *buf.Buffer) *buf.Buffer {
		return buf.As(packet.Bytes())
	}))
}

func SendPacketBatch(writer N.PacketBatchWriter, packets []*buf.Buffer, destination M.Socksaddr) error {
	if sender, ok := writer.(interface {
		SendPacketBatch([]*buf.Buffer, M.Socksaddr) error
	}); ok {
		return sender.SendPacketBatch(packets, destination)
	}
	options := N.ReadWaitOptions{FrontHeadroom: N.CalculateFrontHeadroom(writer), RearHeadroom: N.CalculateRearHeadroom(writer)}
	buffers := make([]*buf.Buffer, len(packets))
	destinations := make([]M.Socksaddr, len(packets))
	for i, packet := range packets {
		buffer := options.NewBufferSize(packet.Len())
		buffer.Write(packet.Bytes())
		options.PostReturn(buffer)
		buffers[i] = buffer
		destinations[i] = destination
	}
	return writer.WritePacketBatch(buffers, destinations)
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

func (w *fallbackPacketBatchWriter) SendPacketBatch(packets []*buf.Buffer, destination M.Socksaddr) error {
	for _, packet := range packets {
		_, err := WritePacketBuffer(w.writer, buf.As(packet.Bytes()), destination)
		if err != nil {
			return err
		}
	}
	return nil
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
