package portmap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/control"
	E "github.com/sagernet/sing/common/exceptions"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
)

const (
	wanIP2  = "urn:schemas-upnp-org:service:WANIPConnection:2"
	wanIP1  = "urn:schemas-upnp-org:service:WANIPConnection:1"
	wanPPP1 = "urn:schemas-upnp-org:service:WANPPPConnection:1"
)

type discoveryResponse struct {
	source netip.Addr
	packet []byte
}

type gatewayDevice struct {
	Services []struct {
		Type       string `xml:"serviceType"`
		ControlURL string `xml:"controlURL"`
	} `xml:"serviceList>service"`
	Devices []gatewayDevice `xml:"deviceList>device"`
}

func (d *gatewayDevice) controlURL(serviceType string) string {
	for _, service := range d.Services {
		if service.Type == serviceType && service.ControlURL != "" {
			return strings.TrimSpace(service.ControlURL)
		}
	}
	for _, child := range d.Devices {
		if path := child.controlURL(serviceType); path != "" {
			return path
		}
	}
	return ""
}

type gatewayService struct {
	client      *http.Client
	serviceType string
	controlURL  string
}

func (c *Client) discoverUPnP(ctx context.Context) *gatewayService {
	var destinations []M.Socksaddr
	if c.gateway.Addr.Is4() && !c.gateway.Addr.IsUnspecified() {
		destinations = append(destinations, M.SocksaddrFrom(c.gateway.Addr, 1900))
	}
	if local := c.local.Addr(); c.multicast && local.Is4() && !local.IsUnspecified() {
		var err error
		if conn, ok := common.Cast[syscall.Conn](c.socket); ok {
			err = control.Conn(conn, func(fd uintptr) error {
				return setMulticastInterface(fd, local.As4())
			})
		} else if M.SocksaddrFromNet(c.socket.LocalAddr()).Addr.Unmap() != local {
			err = E.New("socket not bound to ", local)
		}
		if err != nil {
			c.logger.Trace("set UPnP multicast interface: ", err)
		} else {
			destinations = append(destinations, M.SocksaddrFrom(netip.AddrFrom4([4]byte{239, 255, 255, 250}), 1900))
		}
	}
	for _, version := range []string{"1", "2"} {
		var sent bool
		for _, destination := range destinations {
			search := "M-SEARCH * HTTP/1.1\r\nHOST: " + destination.String() + "\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:" + version + "\r\n\r\n"
			if err := c.socket.WritePacket(buf.As([]byte(search)), destination); err != nil {
				c.logger.Trace("send UPnP discovery: ", err)
				continue
			}
			sent = true
		}
		if !sent {
			return nil
		}
		timer := time.NewTimer(time.Second)
	collect:
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
				break collect
			case response := <-c.ssdp:
				service, err := c.readDevice(ctx, response)
				if err != nil {
					c.logger.Trace("read UPnP device: ", err)
					continue
				}
				timer.Stop()
				return service
			}
		}
	}
	return nil
}

func (c *Client) readDevice(ctx context.Context, response discoveryResponse) (*gatewayService, error) {
	discovery, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(response.packet)), nil)
	if err != nil {
		return nil, err
	}
	discovery.Body.Close()
	if discovery.StatusCode != http.StatusOK {
		return nil, E.New("SSDP status ", discovery.Status)
	}
	location, err := url.Parse(discovery.Header.Get("Location"))
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				destination := M.ParseSocksaddr(address)
				if destination.Addr.Unmap() != response.source {
					return nil, E.New("unexpected UPnP gateway ", address)
				}
				return c.dialer.DialContext(ctx, N.NetworkTCP, destination)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, location.String(), nil)
	if err != nil {
		return nil, err
	}
	result, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer result.Body.Close()
	if result.StatusCode != http.StatusOK {
		return nil, E.New("device description status ", result.Status)
	}
	var root struct {
		URLBase string
		Device  gatewayDevice `xml:"device"`
	}
	err = xml.NewDecoder(io.LimitReader(result.Body, 1<<20)).Decode(&root)
	if err != nil {
		return nil, err
	}
	if root.URLBase != "" {
		location, err = location.Parse(strings.TrimSpace(root.URLBase))
		if err != nil {
			return nil, err
		}
	}
	for _, serviceType := range []string{wanIP2, wanIP1, wanPPP1} {
		if path := root.Device.controlURL(serviceType); path != "" {
			controlURL, err := location.Parse(path)
			if err != nil {
				return nil, err
			}
			return &gatewayService{client, serviceType, controlURL.String()}, nil
		}
	}
	return nil, E.New("missing UPnP WAN service")
}

func (c *Client) renewUPnP(ctx context.Context, port uint16) (Mapping, time.Duration) {
	if c.service == nil {
		c.service = c.discoverUPnP(ctx)
		if c.service == nil {
			return Mapping{}, 0
		}
	}
	result, err := c.service.call(ctx, "GetExternalIPAddress", nil)
	if err != nil {
		c.logger.Trace("get UPnP external address: ", err)
		return Mapping{}, 0
	}
	address, err := netip.ParseAddr(strings.TrimSpace(result.ExternalIP))
	if err != nil || !address.Is4() || !address.IsGlobalUnicast() {
		c.logger.Trace("unusable UPnP external address ", result.ExternalIP)
		return Mapping{}, 0
	}
	args := mappingRequest{
		ExternalPort: port,
		Protocol:     "UDP",
		mappingParameters: &mappingParameters{
			InternalPort:   c.local.Port(),
			InternalClient: c.local.Addr().String(),
			Enabled:        1,
			Description:    c.description,
			Lifetime:       c.lifetime,
		},
	}
	action := "AddPortMapping"
	var retries portRetries
	for {
		result, err = c.service.call(ctx, action, &args)
		if err == nil {
			if action == "AddAnyPortMapping" {
				args.ExternalPort = result.ReservedPort
				if args.ExternalPort == 0 {
					return Mapping{}, 0
				}
			}
			return Mapping{Address: netip.AddrPortFrom(address, args.ExternalPort), InternalPort: c.local.Port(), Protocol: UPnP}, time.Duration(args.Lifetime) * time.Second
		}
		switch {
		case result.ErrorCode == 725 && args.Lifetime != 0:
			args.Lifetime = 0
			continue
		case result.ErrorCode == 718 && action == "AddPortMapping" && c.service.serviceType == wanIP2 && retries.count == 0:
			action = "AddAnyPortMapping"
			continue
		case result.ErrorCode == 718 || result.ErrorCode == 729 || action == "AddAnyPortMapping":
			if next := retries.next(args.ExternalPort); next != 0 && ctx.Err() == nil {
				args.ExternalPort = next
				action = "AddPortMapping"
				continue
			}
		}
		c.logger.Trace("add UPnP mapping: ", err)
		return Mapping{}, 0
	}
}

func (s *gatewayService) deleteMapping(ctx context.Context, port uint16) error {
	_, err := s.call(ctx, "DeletePortMapping", &mappingRequest{ExternalPort: port, Protocol: "UDP"})
	return err
}
