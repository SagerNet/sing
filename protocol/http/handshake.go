package http

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/sagernet/sing/common"
	"github.com/sagernet/sing/common/auth"
	"github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	E "github.com/sagernet/sing/common/exceptions"
	F "github.com/sagernet/sing/common/format"
	M "github.com/sagernet/sing/common/metadata"
	N "github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/pipe"
)

func HandleConnectionEx(
	ctx context.Context,
	conn net.Conn,
	reader *Reader,
	authenticator *auth.Authenticator,
	handler N.TCPConnectionHandlerEx,
	source M.Socksaddr,
	onClose N.CloseHandlerFunc,
) error {
	for {
		request, err := reader.ReadRequest()
		if err != nil {
			if errors.Is(err, errHeaderTooLarge) {
				_, writeErr := io.WriteString(conn, "HTTP/1.1 431 Request Header Fields Too Large\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n431 Request Header Fields Too Large")
				return E.Errors(err, writeErr)
			}
			return E.Cause(err, "read http request")
		}
		if authenticator != nil {
			username, password, authOk := ParseBasicAuth(request.Header.Get("Proxy-Authorization"))
			authOk = authOk && authenticator.Verify(username, password)
			if authOk {
				ctx = auth.ContextWithUser(ctx, username)
			} else {
				keepAlive := !(request.ProtoMajor == 1 && request.ProtoMinor == 0) && strings.TrimSpace(strings.ToLower(request.Header.Get("Proxy-Connection"))) == "keep-alive" && request.ContentLength == 0
				// Since no one else is using the library, use a fixed realm until rewritten
				headers := []string{"Proxy-Authenticate", `Basic realm="sing-box", charset="UTF-8"`}
				if !keepAlive {
					headers = append(headers, "Connection", "close")
				}
				err = responseWith(request, http.StatusProxyAuthRequired, headers...).Write(conn)
				if err != nil {
					return err
				}
				if keepAlive {
					continue
				}
				authorization := request.Header.Get("Proxy-Authorization")
				switch {
				case username != "":
					return E.New("http: authentication failed, username=", username, ", password=", password)
				case authorization != "":
					return E.New("http: authentication failed, Proxy-Authorization=", authorization)
				default:
					return E.New("http: authentication failed, no Proxy-Authorization header")
				}
			}
		}

		if sourceAddress := SourceAddress(request); sourceAddress.IsValid() {
			source = sourceAddress
		}

		if request.Method == "CONNECT" {
			destination := M.ParseSocksaddrHostPortStr(request.URL.Hostname(), request.URL.Port()).Unwrap()
			if destination.Port == 0 {
				switch request.URL.Scheme {
				case "https", "wss":
					destination.Port = 443
				default:
					destination.Port = 80
				}
			}
			_, err = conn.Write([]byte(F.ToString("HTTP/", request.ProtoMajor, ".", request.ProtoMinor, " 200 Connection established\r\n\r\n")))
			if err != nil {
				return E.Cause(err, "write http response")
			}
			var requestConn net.Conn
			if reader.Buffered() > 0 {
				buffer := buf.NewSize(reader.Buffered())
				_, err = buffer.ReadFullFrom(reader, reader.Buffered())
				if err != nil {
					return err
				}
				requestConn = bufio.NewCachedConn(conn, buffer)
			} else {
				requestConn = conn
			}
			handler.NewConnectionEx(ctx, requestConn, source, destination, onClose)
			return nil
		} else if strings.ToLower(request.Header.Get("Connection")) == "upgrade" {
			destination := M.ParseSocksaddrHostPortStr(request.URL.Hostname(), request.URL.Port()).Unwrap()
			if destination.Port == 0 {
				switch request.URL.Scheme {
				case "https", "wss":
					destination.Port = 443
				default:
					destination.Port = 80
				}
			}
			serverConn, clientConn := pipe.Pipe()
			go func() {
				handler.NewConnectionEx(ctx, clientConn, source, destination, func(it error) {
					if it != nil {
						common.Close(serverConn, clientConn)
					}
				})
			}()
			err = request.Write(serverConn)
			if err != nil {
				return E.Cause(err, "http: write upgrade request")
			}
			if reader.Buffered() > 0 {
				_, err = io.CopyN(serverConn, reader, int64(reader.Buffered()))
				if err != nil {
					return err
				}
			}
			return bufio.CopyConn(ctx, conn, serverConn)
		} else {
			err = handleHTTPConnection(ctx, handler, conn, reader, request, source)
			if err != nil {
				return err
			}
		}
	}
}

func handleHTTPConnection(
	ctx context.Context,
	handler N.TCPConnectionHandlerEx,
	conn net.Conn,
	reader *Reader,
	request *http.Request,
	source M.Socksaddr,
) error {
	keepAlive := request.ProtoAtLeast(1, 1) && strings.TrimSpace(strings.ToLower(request.Header.Get("Proxy-Connection"))) == "keep-alive"
	request.RequestURI = ""

	removeHopByHopHeaders(request.Header)
	removeExtraHTTPHostPort(request)

	if hostStr := request.Header.Get("Host"); hostStr != "" {
		if hostStr != request.URL.Host {
			request.Host = hostStr
		}
	}

	if request.URL.Scheme == "" || request.URL.Host == "" {
		return responseWith(request, http.StatusBadRequest).Write(conn)
	}

	var body *requestBody
	if request.Body != http.NoBody {
		body = &requestBody{body: request.Body}
		request.Body = body
	}

	var watcher bufio.ReadErrorWatcher
	var innerErr common.TypedValue[error]
	httpClient := &http.Client{
		Transport: &http.Transport{
			DisableCompression: true,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				input, output := pipe.Pipe()
				if body == nil {
					go watcher.Watch(conn, reader.Reader, output)
				} else {
					body.onReadEnd = func(err error) {
						if err == io.EOF {
							go watcher.Watch(conn, reader.Reader, output)
						} else {
							output.Close()
						}
					}
				}
				go handler.NewConnectionEx(ctx, output, source, M.ParseSocksaddr(address).Unwrap(), innerErr.Store)
				return input, nil
			},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer httpClient.CloseIdleConnections()

	requestCtx, cancel := context.WithCancel(ctx)
	response, err := httpClient.Do(request.WithContext(requestCtx))
	if err != nil {
		cancel()
		if readErr := watcher.Stop(); readErr != nil {
			return readErr
		}
		return E.Errors(innerErr.Load(), err, responseWith(request, http.StatusBadGateway).Write(conn))
	}

	removeHopByHopHeaders(response.Header)

	response.Proto, response.ProtoMajor, response.ProtoMinor = "HTTP/1.1", 1, 1
	if response.ContentLength < 0 && request.ProtoAtLeast(1, 1) {
		response.TransferEncoding = []string{"chunked"}
	} else {
		response.TransferEncoding = nil
	}

	if keepAlive {
		response.Header.Set("Proxy-Connection", "keep-alive")
		response.Header.Set("Connection", "keep-alive")
		response.Header.Set("Keep-Alive", "timeout=4")
	}

	response.Close = !keepAlive

	err = response.Write(conn)
	cancel()
	if readErr := watcher.Stop(); readErr != nil {
		return readErr
	}
	if err != nil {
		return E.Errors(innerErr.Load(), err)
	}

	if keepAlive && body != nil {
		var drained bool
		drained, err = body.discard()
		if err != nil {
			return E.Cause(err, "http: discard request body")
		}
		keepAlive = drained
	}
	if !keepAlive {
		return conn.Close()
	}
	return nil
}

const maxDiscardRequestBody = 256 << 10

type requestBody struct {
	access    sync.Mutex
	body      io.ReadCloser
	onReadEnd func(error)
	closed    bool
}

func (b *requestBody) Read(p []byte) (int, error) {
	b.access.Lock()
	defer b.access.Unlock()
	if b.closed {
		return 0, http.ErrBodyReadAfterClose
	}
	n, err := b.body.Read(p)
	if err != nil && b.onReadEnd != nil {
		b.onReadEnd(err)
		b.onReadEnd = nil
	}
	return n, err
}

func (b *requestBody) Close() error {
	return nil
}

func (b *requestBody) discard() (bool, error) {
	b.access.Lock()
	defer b.access.Unlock()
	b.closed = true
	_, err := io.CopyN(io.Discard, b.body, maxDiscardRequestBody)
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

func removeHopByHopHeaders(header http.Header) {
	// Strip hop-by-hop header based on RFC:
	// http://www.w3.org/Protocols/rfc2616/rfc2616-sec13.html#sec13.5.1
	// https://www.mnot.net/blog/2011/07/11/what_proxies_must_do

	header.Del("Proxy-Connection")
	header.Del("Proxy-Authenticate")
	header.Del("Proxy-Authorization")
	header.Del("TE")
	header.Del("Trailers")
	header.Del("Transfer-Encoding")
	header.Del("Upgrade")

	connections := header.Get("Connection")
	header.Del("Connection")
	if len(connections) == 0 {
		return
	}
	for h := range strings.SplitSeq(connections, ",") {
		header.Del(strings.TrimSpace(h))
	}
}

func removeExtraHTTPHostPort(req *http.Request) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}

	if pHost, port, err := net.SplitHostPort(host); err == nil && port == "80" {
		if M.ParseAddr(pHost).Is6() {
			pHost = "[" + pHost + "]"
		}
		host = pHost
	}

	req.Host = host
	req.URL.Host = host
}

func responseWith(request *http.Request, statusCode int, headers ...string) *http.Response {
	header := make(http.Header)
	for i := 0; i < len(headers); i += 2 {
		header.Add(headers[i], headers[i+1])
	}
	header.Set("Content-Type", "text/plain; charset=utf-8")
	body := http.StatusText(statusCode) + "\n"
	return &http.Response{
		StatusCode:    statusCode,
		Status:        http.StatusText(statusCode),
		Proto:         request.Proto,
		ProtoMajor:    request.ProtoMajor,
		ProtoMinor:    request.ProtoMinor,
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
		Request:       request,
	}
}
