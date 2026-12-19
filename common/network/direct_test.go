package network

import (
	"testing"

	"github.com/sagernet/sing/common/buf"

	"github.com/stretchr/testify/require"
)

// A UoT connection reserves two bytes of front headroom for its length field.
// The read buffer took those two bytes out of the datagram instead of adding
// them, so a 16 KiB reply arrived as 16,382 bytes with a valid and shorter
// length field.
func TestNewPacketBufferKeepsTheWholeDatagram(t *testing.T) {
	options := ReadWaitOptions{FrontHeadroom: 2}
	buffer := options.NewPacketBuffer()
	defer buffer.Release()
	require.Equal(t, buf.UDPBufferSize, buffer.FreeLen())
}

func TestNewBufferKeepsTheWholeStream(t *testing.T) {
	options := ReadWaitOptions{FrontHeadroom: 2, RearHeadroom: 4}
	buffer := options.NewBuffer()
	defer buffer.Release()
	require.Equal(t, buf.BufferSize, buffer.FreeLen())
}
