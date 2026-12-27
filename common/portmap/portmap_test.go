package portmap_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/portmap"
)

type mockPacketConn struct {
	local  netip.AddrPort
	in     chan mockDatagram
	onSend func(payload []byte, dst M.Socksaddr)
	closed atomic.Bool
	done   chan struct{}
}

type mockDatagram struct {
	src  M.Socksaddr
	data []byte
}

func newMockPacketConn(local netip.AddrPort, onSend func([]byte, M.Socksaddr)) *mockPacketConn {
	return &mockPacketConn{
		local:  local,
		in:     make(chan mockDatagram, 16),
		onSend: onSend,
		done:   make(chan struct{}),
	}
}

func (c *mockPacketConn) deliver(src M.Socksaddr, data []byte) {
	if c.closed.Load() {
		return
	}
	select {
	case c.in <- mockDatagram{src: src, data: bytes.Clone(data)}:
	case <-c.done:
	}
}

func (c *mockPacketConn) ReadPacket(buffer *buf.Buffer) (M.Socksaddr, error) {
	select {
	case pkt := <-c.in:
		buffer.Write(pkt.data)
		return pkt.src, nil
	case <-c.done:
		return M.Socksaddr{}, net.ErrClosed
	}
}

func (c *mockPacketConn) WritePacket(buffer *buf.Buffer, destination M.Socksaddr) error {
	defer buffer.Release()
	if c.closed.Load() {
		return net.ErrClosed
	}
	if c.onSend != nil {
		c.onSend(bytes.Clone(buffer.Bytes()), destination)
	}
	return nil
}

func (c *mockPacketConn) Close() error {
	if !c.closed.Swap(true) {
		close(c.done)
	}
	return nil
}

func (c *mockPacketConn) LocalAddr() net.Addr {
	return net.UDPAddrFromAddrPort(c.local)
}

func (c *mockPacketConn) SetDeadline(time.Time) error      { return nil }
func (c *mockPacketConn) SetReadDeadline(time.Time) error  { return nil }
func (c *mockPacketConn) SetWriteDeadline(time.Time) error { return nil }

type mockDialer struct {
	target string
	dialed atomic.Int32
}

func (d *mockDialer) DialContext(ctx context.Context, network string, destination M.Socksaddr) (net.Conn, error) {
	d.dialed.Add(1)
	var dialer net.Dialer
	return dialer.DialContext(ctx, "tcp", d.target)
}

func (d *mockDialer) ListenPacket(context.Context, M.Socksaddr) (net.PacketConn, error) {
	return nil, io.ErrUnexpectedEOF
}

func TestPCPMappingAndRelease(t *testing.T) {
	t.Parallel()

	gateway := netip.MustParseAddr("192.168.1.1")
	local := netip.MustParseAddrPort("192.168.1.42:51820")
	external := netip.MustParseAddrPort("198.51.100.25:44000")

	var releaseReceived atomic.Bool
	var conn *mockPacketConn
	conn = newMockPacketConn(netip.MustParseAddrPort("192.168.1.42:55555"), func(payload []byte, dst M.Socksaddr) {
		if dst.Port != 5351 || len(payload) != 60 || payload[0] != 2 || payload[1] != 1 {
			return
		}
		lifetime := binary.BigEndian.Uint32(payload[4:8])
		if lifetime == 0 {
			releaseReceived.Store(true)
			return
		}
		resp := make([]byte, 60)
		resp[0] = 2
		resp[1] = 1 | 0x80
		resp[3] = 0
		binary.BigEndian.PutUint32(resp[4:8], 3600)
		binary.BigEndian.PutUint32(resp[8:12], 100)
		copy(resp[24:36], payload[24:36])
		resp[36] = 17
		copy(resp[40:42], payload[40:42])
		binary.BigEndian.PutUint16(resp[42:44], external.Port())
		ip16 := external.Addr().As16()
		copy(resp[44:60], ip16[:])
		conn.deliver(dst, resp)
	})

	client := portmap.NewClient(portmap.Options{
		Local:      local,
		Gateway:    gateway,
		PacketConn: conn,
	})
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	select {
	case <-client.Changes():
		m := client.Mapping()
		if m.Protocol != portmap.PCP {
			t.Fatalf("expected PCP protocol, got %v", m.Protocol)
		}
		if m.Address != external {
			t.Fatalf("expected external %v, got %v", external, m.Address)
		}
		if m.InternalPort != local.Port() {
			t.Fatalf("expected internal port %d, got %d", local.Port(), m.InternalPort)
		}
	case <-time.After(3 * time.Second):
		client.Close()
		t.Fatal("timed out waiting for PCP mapping")
	}

	client.Close()

	if !releaseReceived.Load() {
		t.Fatal("expected PCP release packet with lifetime 0 on shutdown")
	}
}

func TestPCPFallbackToNATPMP(t *testing.T) {
	t.Parallel()

	gateway := netip.MustParseAddr("192.168.1.1")
	local := netip.MustParseAddrPort("192.168.1.42:51820")
	external := netip.MustParseAddrPort("198.51.100.77:51820")

	var releaseReceived atomic.Bool
	var conn *mockPacketConn
	conn = newMockPacketConn(netip.MustParseAddrPort("192.168.1.42:55556"), func(payload []byte, dst M.Socksaddr) {
		if dst.Port != 5351 || len(payload) < 2 {
			return
		}
		if payload[0] == 2 {
			// Respond with NAT-PMP version 0 UNSUPP_VERSION (1).
			resp := make([]byte, 12)
			resp[0] = 0
			resp[1] = payload[1] | 0x80
			binary.BigEndian.PutUint16(resp[2:4], 1)
			conn.deliver(dst, resp)
			return
		}
		if payload[0] == 0 && payload[1] == 0 {
			resp := make([]byte, 12)
			resp[0] = 0
			resp[1] = 0x80
			ip4 := external.Addr().As4()
			copy(resp[8:12], ip4[:])
			conn.deliver(dst, resp)
			return
		}
		if payload[0] == 0 && payload[1] == 1 && len(payload) == 12 {
			lifetime := binary.BigEndian.Uint32(payload[8:12])
			if lifetime == 0 {
				releaseReceived.Store(true)
				return
			}
			resp := make([]byte, 16)
			resp[0] = 0
			resp[1] = 1 | 0x80
			copy(resp[8:10], payload[4:6])
			binary.BigEndian.PutUint16(resp[10:12], external.Port())
			binary.BigEndian.PutUint32(resp[12:16], 7200)
			conn.deliver(dst, resp)
		}
	})

	client := portmap.NewClient(portmap.Options{
		Local:      local,
		Gateway:    gateway,
		PacketConn: conn,
	})
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := client.WaitInitial(ctx); err != nil {
		t.Fatal(err)
	}
	m := client.Mapping()
	if m.Protocol != portmap.PMP {
		t.Fatalf("expected NAT-PMP protocol, got %v", m.Protocol)
	}
	if m.Address != external {
		t.Fatalf("expected external %v, got %v", external, m.Address)
	}

	client.Close()

	if !releaseReceived.Load() {
		t.Fatal("expected NAT-PMP release packet with lifetime 0 on shutdown")
	}
}

func startMockIGDServer(t *testing.T, externalIP string, handler func(action, body string) (int, string)) (netip.AddrPort, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock IGD: %v", err)
	}
	addr := listener.Addr().(*net.TCPAddr).AddrPort()
	mux := http.NewServeMux()
	mux.HandleFunc("/rootDesc.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		io.WriteString(w, `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <specVersion><major>1</major><minor>0</minor></specVersion>
  <device>
    <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:2</deviceType>
    <friendlyName>MockRouter</friendlyName>
    <deviceList>
      <device>
        <deviceType>urn:schemas-upnp-org:device:WANDevice:2</deviceType>
        <deviceList>
          <device>
            <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:2</deviceType>
            <serviceList>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:2</serviceType>
                <serviceId>urn:upnp-org:serviceId:WANIPConn1</serviceId>
                <SCPDURL>/scpd.xml</SCPDURL>
                <controlURL>/ctl/IPConn</controlURL>
                <eventSubURL>/evt/IPConn</eventSubURL>
              </service>
            </serviceList>
          </device>
        </deviceList>
      </device>
    </deviceList>
  </device>
</root>`)
	})
	mux.HandleFunc("/ctl/IPConn", func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		action := r.Header.Get("SOAPACTION")
		if strings.Contains(action, "GetExternalIPAddress") {
			w.Header().Set("Content-Type", "text/xml")
			fmt.Fprintf(w, `<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">
  <s:Body>
    <u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:2">
      <NewExternalIPAddress>%s</NewExternalIPAddress>
    </u:GetExternalIPAddressResponse>
  </s:Body>
</s:Envelope>`, externalIP)
			return
		}
		status, respBody := handler(action, string(raw))
		w.Header().Set("Content-Type", "text/xml")
		w.WriteHeader(status)
		io.WriteString(w, respBody)
	})
	server := &http.Server{Handler: mux}
	go server.Serve(listener)
	return addr, func() {
		server.Close()
		listener.Close()
	}
}

func soapFaultXML(code int, desc string) string {
	return fmt.Sprintf(`<?xml version="1.0"?>
<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/">
  <s:Body>
    <s:Fault>
      <faultcode>s:Client</faultcode>
      <faultstring>UPnPError</faultstring>
      <detail>
        <UPnPError xmlns="urn:schemas-upnp-org:control-1-0">
          <errorCode>%d</errorCode>
          <errorDescription>%s</errorDescription>
        </UPnPError>
      </detail>
    </s:Fault>
  </s:Body>
</s:Envelope>`, code, desc)
}

func TestUPnPConflictAndPermanentLease(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		conflict718  bool
		permanent725 bool
		wantPort     uint16
	}{
		{name: "standard", wantPort: 51820},
		{name: "conflict_718_fallback", conflict718: true, wantPort: 60123},
		{name: "permanent_lease_725", permanent725: true, wantPort: 51820},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gateway := netip.MustParseAddr("192.168.1.1")
			local := netip.MustParseAddrPort("192.168.1.42:51820")
			var deleted atomic.Bool
			var sawZeroLease atomic.Bool

			srvAddr, stopSrv := startMockIGDServer(t, "198.51.100.88", func(action, body string) (int, string) {
				switch {
				case strings.Contains(action, "AddPortMapping"):
					if tc.conflict718 {
						return http.StatusInternalServerError, soapFaultXML(718, "ConflictInMappingEntry")
					}
					if tc.permanent725 && !strings.Contains(body, "<NewLeaseDuration>0</NewLeaseDuration>") {
						return http.StatusInternalServerError, soapFaultXML(725, "OnlyPermanentLeasesSupported")
					}
					if strings.Contains(body, "<NewLeaseDuration>0</NewLeaseDuration>") {
						sawZeroLease.Store(true)
					}
					return http.StatusOK, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddPortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:2"/></s:Body></s:Envelope>`
				case strings.Contains(action, "AddAnyPortMapping"):
					return http.StatusOK, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:AddAnyPortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:2"><NewReservedPort>60123</NewReservedPort></u:AddAnyPortMappingResponse></s:Body></s:Envelope>`
				case strings.Contains(action, "DeletePortMapping"):
					deleted.Store(true)
					return http.StatusOK, `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:DeletePortMappingResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:2"/></s:Body></s:Envelope>`
				default:
					return http.StatusNotFound, ""
				}
			})
			defer stopSrv()

			var conn *mockPacketConn
			conn = newMockPacketConn(netip.MustParseAddrPort("192.168.1.42:55557"), func(payload []byte, dst M.Socksaddr) {
				if dst.Port == 1900 && bytes.HasPrefix(payload, []byte("M-SEARCH")) {
					resp := fmt.Sprintf("HTTP/1.1 200 OK\r\nLOCATION: http://%s:%d/rootDesc.xml\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n", gateway, srvAddr.Port())
					conn.deliver(dst, []byte(resp))
				}
			})

			dialer := &mockDialer{target: srvAddr.String()}
			client := portmap.NewClient(portmap.Options{
				Local:      local,
				Gateway:    gateway,
				PacketConn: conn,
				Dialer:     dialer,
			})
			if err := client.Start(); err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			if err := client.WaitInitial(ctx); err != nil {
				t.Fatal(err)
			}
			m := client.Mapping()
			if m.Protocol != portmap.UPnP {
				t.Fatalf("expected UPnP, got %v", m.Protocol)
			}
			want := netip.AddrPortFrom(netip.MustParseAddr("198.51.100.88"), tc.wantPort)
			if m.Address != want {
				t.Fatalf("expected %v, got %v", want, m.Address)
			}
			if tc.permanent725 && !sawZeroLease.Load() {
				t.Fatal("expected retry with NewLeaseDuration=0")
			}

			client.Close()

			if !deleted.Load() {
				t.Fatal("expected DeletePortMapping on shutdown")
			}
		})
	}
}

func TestUPnPRejectsOffGatewayLocation(t *testing.T) {
	t.Parallel()

	gateway := netip.MustParseAddr("192.168.1.1")
	local := netip.MustParseAddrPort("192.168.1.42:51820")

	srvAddr, stopSrv := startMockIGDServer(t, "198.51.100.88", func(action, body string) (int, string) {
		return http.StatusOK, ""
	})
	defer stopSrv()

	var conn *mockPacketConn
	conn = newMockPacketConn(netip.MustParseAddrPort("192.168.1.42:55559"), func(payload []byte, dst M.Socksaddr) {
		if dst.Port == 5351 {
			response := make([]byte, 24)
			response[0], response[1], response[3] = 2, 0x81, 4
			conn.deliver(dst, response)
		}
		if dst.Port == 1900 && bytes.HasPrefix(payload, []byte("M-SEARCH")) {
			// Point Location to a different host than gateway to verify SSRF rejection.
			resp := fmt.Sprintf("HTTP/1.1 200 OK\r\nLOCATION: http://10.0.0.99:%d/rootDesc.xml\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n", srvAddr.Port())
			conn.deliver(dst, []byte(resp))
		}
	})

	dialer := &mockDialer{target: srvAddr.String()}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	client := portmap.NewClient(portmap.Options{
		Local:      local,
		Gateway:    gateway,
		PacketConn: conn,
		Dialer:     dialer,
	})
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	canceled, stop := context.WithCancel(ctx)
	stop()
	if err := client.WaitInitial(canceled); err != context.Canceled {
		t.Fatalf("expected canceled wait, got %v", err)
	}
	initialErr := client.WaitInitial(ctx)
	if initialErr == nil || ctx.Err() != nil {
		t.Fatalf("expected mapping failure, got %v", initialErr)
	}
	client.Close()
	if err := client.WaitInitial(ctx); err != initialErr {
		t.Fatalf("expected initial error %v after close, got %v", initialErr, err)
	}

	if dialer.dialed.Load() != 0 {
		t.Fatalf("expected SSRF dial to off-gateway host to be blocked, got %d dials", dialer.dialed.Load())
	}
	select {
	case _, ok := <-client.Changes():
		if ok {
			t.Fatalf("unexpected mapping from off-gateway UPnP location: %+v", client.Mapping())
		}
	default:
	}
}
