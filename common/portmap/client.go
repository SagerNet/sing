package portmap

import (
	"bytes"
	"context"
	"crypto/rand"
	random "math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	E "github.com/sagernet/sing/common/exceptions"
	"github.com/sagernet/sing/common/logger"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

type Protocol uint8

const (
	PCP Protocol = iota + 1
	PMP
	UPnP
)

func (p Protocol) String() string {
	switch p {
	case PCP:
		return "PCP"
	case PMP:
		return "NAT-PMP"
	case UPnP:
		return "UPnP"
	default:
		return "unknown"
	}
}

type Mapping struct {
	Address      netip.AddrPort
	InternalPort uint16
	Protocol     Protocol
}

type portRetries struct {
	rejected [3]uint16
	count    int
}

func (r *portRetries) next(port uint16) uint16 {
	if r.count == len(r.rejected) {
		return 0
	}
	r.rejected[r.count] = port
	r.count++
	for {
		port = uint16(10000 + random.IntN(1<<16-10000))
		if !slices.Contains(r.rejected[:], port) {
			return port
		}
	}
}

type Options struct {
	Context     context.Context
	Logger      logger.Logger
	Local       netip.AddrPort
	Gateway     netip.Addr
	PacketConn  N.PacketConn
	Dialer      N.Dialer
	Description string
	Lifetime    time.Duration
	Timeout     time.Duration
	DisableUPnP bool
	Multicast   bool
}

type Client struct {
	ctx         context.Context
	cancel      context.CancelFunc
	wait        sync.WaitGroup
	logger      logger.Logger
	local       netip.AddrPort
	gateway     M.Socksaddr
	socket      N.PacketConn
	dialer      N.Dialer
	description string
	lifetime    uint32
	timeout     time.Duration
	disableUPnP bool
	multicast   bool

	current     common.TypedValue[Mapping]
	changes     chan struct{}
	initialDone chan struct{}
	initialErr  error
	responses   chan []byte
	ssdp        chan discoveryResponse
	nonce       [12]byte
	lastEpoch   uint32
	lastEpochAt time.Time
	service     *gatewayService
}

func NewClient(options Options) *Client {
	if options.Context == nil {
		options.Context = context.Background()
	}
	if options.Logger == nil {
		options.Logger = logger.NOP()
	}
	if options.Lifetime <= 0 {
		options.Lifetime = 2 * time.Hour
	}
	if options.Timeout <= 0 {
		options.Timeout = 10 * time.Second
	}
	ctx, cancel := context.WithCancel(options.Context)
	return &Client{
		ctx:         ctx,
		cancel:      cancel,
		logger:      options.Logger,
		local:       netip.AddrPortFrom(options.Local.Addr().Unmap(), options.Local.Port()),
		gateway:     M.Socksaddr{Addr: options.Gateway.Unmap(), Port: 5351},
		socket:      options.PacketConn,
		dialer:      options.Dialer,
		description: options.Description,
		lifetime:    uint32(max(1, options.Lifetime/time.Second)),
		timeout:     options.Timeout,
		disableUPnP: options.DisableUPnP,
		multicast:   options.Multicast,
		changes:     make(chan struct{}, 1),
		initialDone: make(chan struct{}),
		responses:   make(chan []byte, 4),
		ssdp:        make(chan discoveryResponse, 4),
	}
}

func (c *Client) Start() error {
	if c.socket == nil {
		var socket net.PacketConn
		var err error
		if c.dialer != nil {
			socket, err = c.dialer.ListenPacket(c.ctx, c.gateway)
		} else {
			socket, err = net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(c.local.Addr(), 0)))
		}
		if err != nil {
			c.initialErr = E.Cause(err, "listen for port mapping")
			close(c.initialDone)
			c.cancel()
			return c.initialErr
		}
		c.socket = bufio.NewPacketConn(socket)
	}
	if c.dialer == nil {
		c.dialer = N.SystemDialer
	}
	rand.Read(c.nonce[:])
	c.wait.Go(c.read)
	c.wait.Go(c.loop)
	return nil
}

func (c *Client) WaitInitial(ctx context.Context) error {
	select {
	case <-c.initialDone:
		return c.initialErr
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		select {
		case <-c.initialDone:
			return c.initialErr
		default:
			return c.ctx.Err()
		}
	}
}

func (c *Client) Close() error {
	c.cancel()
	c.wait.Wait()
	return nil
}

func (c *Client) Mapping() Mapping {
	return c.current.Load()
}

func (c *Client) Changes() <-chan struct{} {
	return c.changes
}

func (c *Client) read() {
	buffer := buf.NewSize(4096)
	defer buffer.Release()
	for {
		buffer.Reset()
		source, err := c.socket.ReadPacket(buffer)
		if err != nil {
			return
		}
		address := source.Addr.Unmap()
		packet := buffer.Bytes()
		switch {
		case source.Port == c.gateway.Port && address == c.gateway.Addr && len(packet) >= 8 && (packet[0] == 0 || packet[0] == 2):
			select {
			case c.responses <- bytes.Clone(packet):
			default:
			}
		case !c.disableUPnP && (address == c.gateway.Addr || c.multicast && !c.gateway.Addr.IsValid()) && bytes.HasPrefix(packet, []byte("HTTP/")):
			select {
			case c.ssdp <- discoveryResponse{address, bytes.Clone(packet)}:
			default:
			}
		}
	}
}

func (c *Client) loop() {
	defer close(c.changes)
	defer c.socket.Close()
	var current Mapping
	var expires time.Time
	defer func() {
		switch current.Protocol {
		case UPnP:
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), time.Second)
			defer cancel()
			err := c.service.deleteMapping(ctx, current.Address.Port())
			if err != nil {
				c.logger.Trace("delete UPnP mapping: ", err)
			}
		case PCP, PMP:
			c.socket.WritePacket(buf.As(c.request(current, 0)), c.gateway)
		}
		c.current.Store(Mapping{})
	}()
	for initial := true; c.ctx.Err() == nil; initial = false {
		ctx, cancel := context.WithTimeout(c.ctx, c.timeout)
		next, lifetime := c.renew(ctx, current)
		if initial && !next.Address.IsValid() {
			c.initialErr = ctx.Err()
			if c.initialErr == nil {
				c.initialErr = E.New("no UDP port mapping available")
			}
		}
		cancel()
		var delay time.Duration
		switch {
		case lifetime > 0:
			expires = time.Now().Add(lifetime)
			delay = lifetime/2 + random.N(lifetime/8)
		case next.Address.IsValid():
			expires = time.Time{}
			delay = time.Hour
		case time.Now().Before(expires):
			next = current
			delay = min(time.Minute, time.Until(expires))
		default:
			c.service = nil
			delay = time.Minute
		}
		if current != next {
			if next.Address.IsValid() {
				c.logger.Debug(next.Protocol, " mapped UDP ", c.local, " to ", next.Address)
			} else {
				c.logger.Debug(current.Protocol, " mapping expired: ", current.Address)
			}
			current = next
			c.current.Store(current)
			select {
			case c.changes <- struct{}{}:
			default:
			}
		}
		if initial {
			close(c.initialDone)
		}
		if !c.waitForRenewal(current.Protocol, delay) {
			return
		}
	}
}

func (c *Client) waitForRenewal(protocol Protocol, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	var health <-chan time.Time
	if protocol == PCP && delay > time.Minute {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		health = ticker.C
	}
	for {
		select {
		case <-c.ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-health:
			if c.checkPCPServerRestart(c.ctx) {
				c.logger.Debug("PCP server restarted")
				return true
			}
		}
	}
}

func (c *Client) renew(ctx context.Context, current Mapping) (Mapping, time.Duration) {
	switch current.Protocol {
	case UPnP:
		return c.renewUPnP(ctx, current.Address.Port())
	case PMP:
		return c.renewPMP(ctx, current.Address)
	}
	if c.gateway.Addr.Is4() {
		mapping, lifetime := c.renewPCP(ctx, current.Address)
		if lifetime > 0 || current.Protocol == PCP {
			return mapping, lifetime
		}
	}
	if !c.disableUPnP && ctx.Err() == nil {
		return c.renewUPnP(ctx, c.local.Port())
	}
	return Mapping{}, 0
}
