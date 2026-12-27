package portmap

import (
	"context"
	"encoding/binary"
	"net/netip"
	"time"

	"github.com/sagernet/sing/common/buf"
)

func (c *Client) renewPCP(ctx context.Context, previous netip.AddrPort) (Mapping, time.Duration) {
	response := c.exchangeMapping(ctx, PCP, previous)
	if len(response) == 0 {
		return Mapping{}, 0
	}
	if response[0] == 0 {
		c.logger.Trace("gateway does not support PCP, trying NAT-PMP")
		return c.renewPMP(ctx, previous)
	}
	if len(response) < 60 || response[3] != 0 || [12]byte(response[24:36]) != c.nonce || response[36] != 17 || binary.BigEndian.Uint16(response[40:42]) != c.local.Port() {
		c.logger.Trace("unusable PCP mapping response, result code ", response[3])
		return Mapping{}, 0
	}
	lifetime := binary.BigEndian.Uint32(response[4:8])
	epoch := binary.BigEndian.Uint32(response[8:12])
	port := binary.BigEndian.Uint16(response[42:44])
	address := netip.AddrFrom16([16]byte(response[44:60])).Unmap()
	if lifetime == 0 || port == 0 || !address.IsGlobalUnicast() {
		c.logger.Trace("unusable PCP mapping ", address, " port ", port, " lifetime ", lifetime)
		return Mapping{}, 0
	}
	c.recordEpoch(epoch)
	return Mapping{
		Address:      netip.AddrPortFrom(address, port),
		InternalPort: c.local.Port(),
		Protocol:     PCP,
	}, time.Duration(lifetime) * time.Second
}

func (c *Client) checkPCPServerRestart(ctx context.Context) bool {
	request := make([]byte, 24)
	request[0] = 2
	request[1] = 0
	clientIP := c.local.Addr().As16()
	copy(request[8:24], clientIP[:])
	response := c.exchange(ctx, request)
	if len(response) < 24 || response[0] != 2 || response[3] != 0 {
		return false
	}
	epoch := binary.BigEndian.Uint32(response[8:12])
	restarted := c.epochRestarted(epoch)
	c.recordEpoch(epoch)
	return restarted
}

func (c *Client) recordEpoch(epoch uint32) {
	c.lastEpoch = epoch
	c.lastEpochAt = time.Now()
}

func (c *Client) epochRestarted(epoch uint32) bool {
	if c.lastEpochAt.IsZero() {
		return false
	}
	clientDelta := time.Since(c.lastEpochAt).Seconds()
	serverDelta := int64(epoch) - int64(c.lastEpoch)
	if serverDelta < 0 {
		return true
	}
	if float64(serverDelta)+2 < clientDelta-clientDelta/16 {
		return true
	}
	if clientDelta+2 < float64(serverDelta)-float64(serverDelta)/16 {
		return true
	}
	return false
}

func (c *Client) renewPMP(ctx context.Context, previous netip.AddrPort) (Mapping, time.Duration) {
	external := c.exchange(ctx, []byte{0, 0})
	if len(external) < 12 || binary.BigEndian.Uint16(external[2:4]) != 0 {
		if len(external) >= 4 {
			c.logger.Trace("unusable NAT-PMP address response, result code ", binary.BigEndian.Uint16(external[2:4]))
		}
		return Mapping{}, 0
	}
	address := netip.AddrFrom4([4]byte(external[8:12]))
	if !address.IsGlobalUnicast() {
		c.logger.Trace("unusable NAT-PMP address ", address)
		return Mapping{}, 0
	}
	response := c.exchangeMapping(ctx, PMP, previous)
	if len(response) < 16 || binary.BigEndian.Uint16(response[2:4]) != 0 || binary.BigEndian.Uint16(response[8:10]) != c.local.Port() {
		if len(response) >= 4 {
			c.logger.Trace("unusable NAT-PMP mapping response, result code ", binary.BigEndian.Uint16(response[2:4]))
		}
		return Mapping{}, 0
	}
	port := binary.BigEndian.Uint16(response[10:12])
	lifetime := binary.BigEndian.Uint32(response[12:16])
	if lifetime == 0 || port == 0 {
		c.logger.Trace("unusable NAT-PMP mapping port ", port, " lifetime ", lifetime)
		return Mapping{}, 0
	}
	return Mapping{
		Address:      netip.AddrPortFrom(address, port),
		InternalPort: c.local.Port(),
		Protocol:     PMP,
	}, time.Duration(lifetime) * time.Second
}

func (c *Client) exchangeMapping(ctx context.Context, protocol Protocol, external netip.AddrPort) []byte {
	if !external.IsValid() {
		external = netip.AddrPortFrom(netip.IPv4Unspecified(), c.local.Port())
	}
	var retries portRetries
	for {
		response := c.exchange(ctx, c.request(Mapping{Address: external, Protocol: protocol}, c.lifetime))
		if len(response) == 0 || ctx.Err() != nil {
			return response
		}
		portRejected := response[0] == 2 && (response[3] == 8 || response[3] == 11) ||
			response[0] == 0 && binary.BigEndian.Uint16(response[2:4]) == 4
		if !portRejected {
			return response
		}
		port := retries.next(external.Port())
		if port == 0 {
			return response
		}
		external = netip.AddrPortFrom(external.Addr(), port)
	}
}

func (c *Client) request(mapping Mapping, lifetime uint32) []byte {
	external := mapping.Address
	if mapping.Protocol == PMP {
		request := make([]byte, 12)
		request[1] = 1
		binary.BigEndian.PutUint16(request[4:6], c.local.Port())
		if lifetime > 0 {
			binary.BigEndian.PutUint16(request[6:8], external.Port())
		}
		binary.BigEndian.PutUint32(request[8:12], lifetime)
		return request
	}
	request := make([]byte, 60)
	request[0], request[1] = 2, 1
	binary.BigEndian.PutUint32(request[4:8], lifetime)
	clientIP := c.local.Addr().As16()
	copy(request[8:24], clientIP[:])
	copy(request[24:36], c.nonce[:])
	request[36] = 17
	binary.BigEndian.PutUint16(request[40:42], c.local.Port())
	if lifetime > 0 {
		binary.BigEndian.PutUint16(request[42:44], external.Port())
		ip := external.Addr().As16()
		copy(request[44:60], ip[:])
	} else {
		ip := netip.IPv4Unspecified().As16()
		if external.Addr().Is6() {
			ip = netip.IPv6Unspecified().As16()
		}
		copy(request[44:60], ip[:])
	}
	return request
}

func (c *Client) exchange(ctx context.Context, request []byte) []byte {
	protocol := PCP
	if request[0] == 0 {
		protocol = PMP
	}
	c.logger.Trace("sending ", protocol, " request to ", c.gateway, " opcode ", request[1])
retry:
	for timeout := 250 * time.Millisecond; timeout <= time.Second; timeout *= 2 {
		if err := c.socket.WritePacket(buf.As(request), c.gateway); err != nil {
			c.logger.Trace("send ", protocol, " request: ", err)
			return nil
		}
		timer := time.NewTimer(timeout)
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
				continue retry
			case response := <-c.responses:
				if response[0] == request[0] && response[1] == request[1]|0x80 {
					timer.Stop()
					return response
				}
				if request[0] == 2 && response[0] == 0 && binary.BigEndian.Uint16(response[2:4]) == 1 {
					timer.Stop()
					return response
				}
			}
		}
	}
	c.logger.Trace("no ", protocol, " response from ", c.gateway)
	return nil
}
