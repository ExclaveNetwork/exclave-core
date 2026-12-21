package splithttp

import (
	"container/list"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"

	"github.com/exclavenetwork/reality"
	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/http2"

	"github.com/exclavenetwork/exclave-core/v5/transport/internet/security"
)

var (
	_ http.RoundTripper      = (*alpnTransport)(nil)
	_ handshakeContext       = (*tls.Conn)(nil)
	_ handshakeContext       = (*utls.Conn)(nil)
	_ handshakeContext       = (*reality.Conn)(nil)
	_ tlsConnectionState     = (*tls.Conn)(nil)
	_ utlsConnectionState    = (*utls.Conn)(nil)
	_ realityConnectionState = (*reality.Conn)(nil)
)

type handshakeContext interface {
	HandshakeContext(ctx context.Context) error
}

type tlsConnectionState interface {
	ConnectionState() tls.ConnectionState
}

type utlsConnectionState interface {
	ConnectionState() utls.ConnectionState
}

type realityConnectionState interface {
	ConnectionState() reality.ConnectionState
}

var errH2Unsupported = errors.New("http/2 unsupported")

type h2SupportState uint8

const (
	h2SupportUnknown = iota
	h2Unsupported
	h2Supported
)

type alpnTransport struct {
	dialContext     func(ctx context.Context) (net.Conn, error)
	h2Transport     *http2.Transport
	h1Transport     *http.Transport
	mu              sync.Mutex
	bufferedH1Conns list.List
	h2SupportState  h2SupportState
}

func newALPNTransport(dialContext func(ctx context.Context) (net.Conn, error)) *alpnTransport {
	t := &alpnTransport{
		dialContext: dialContext,
	}
	t.h1Transport = &http.Transport{
		IdleConnTimeout:   connIdleTimeout,
		DisableKeepAlives: true,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			return nil, newError("unsupported")
		},
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			t.mu.Lock()
			if elem := t.bufferedH1Conns.Front(); elem != nil {
				conn := t.bufferedH1Conns.Remove(elem).(net.Conn)
				t.mu.Unlock()
				return conn, nil
			}
			t.mu.Unlock()
			return t.dialContext(ctx)
		},
	}
	t.h2Transport = &http2.Transport{
		IdleConnTimeout: connIdleTimeout,
		ReadIdleTimeout: h2KeepalivePeriod,
		DialTLSContext: func(ctx context.Context, _, _ string, _ *tls.Config) (net.Conn, error) {
			conn, err := t.dialContext(ctx)
			if err != nil {
				return nil, err
			}
			t.mu.Lock()
			h2SupportState := t.h2SupportState
			t.mu.Unlock()
			if h2SupportState == h2SupportUnknown {
				alpn, err := getConnectionApplicationProtocol(ctx, conn)
				if err != nil {
					return nil, err
				}
				if alpn == "h2" {
					t.mu.Lock()
					t.h2SupportState = h2Supported
					t.mu.Unlock()
					newError("negotiated h2").AtDebug().WriteToLog()
				} else {
					t.mu.Lock()
					t.h2SupportState = h2Unsupported
					t.bufferedH1Conns.PushBack(conn)
					t.mu.Unlock()
					newError("negotiated http/1.1").AtDebug().WriteToLog()
					return nil, errH2Unsupported
				}
			}
			return conn, nil
		},
	}
	return t
}

func (t *alpnTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	t.mu.Lock()
	h2SupportState := t.h2SupportState
	t.mu.Unlock()
	if h2SupportState == h2Unsupported {
		return t.h1Transport.RoundTrip(request)
	}
	response, err := t.h2Transport.RoundTrip(request)
	if errors.Is(err, errH2Unsupported) {
		return t.h1Transport.RoundTrip(request)
	}
	return response, err
}

func (t *alpnTransport) CloseIdleConnections() {
	t.h2Transport.CloseIdleConnections()
	t.h1Transport.CloseIdleConnections()
}

func (t *alpnTransport) close() {
	t.CloseIdleConnections()
	t.mu.Lock()
	bufferedH1Conns := make([]net.Conn, 0, t.bufferedH1Conns.Len())
	for elem := t.bufferedH1Conns.Front(); elem != nil; {
		nextElem := elem.Next()
		bufferedH1Conns = append(bufferedH1Conns, t.bufferedH1Conns.Remove(elem).(net.Conn))
		elem = nextElem
	}
	t.mu.Unlock()
	for _, bufferedH1Conn := range bufferedH1Conns {
		bufferedH1Conn.Close()
	}
}

func getConnectionApplicationProtocol(ctx context.Context, conn net.Conn) (string, error) {
	if alpnGetter, ok := conn.(security.ConnectionApplicationProtocol); ok {
		return alpnGetter.GetConnectionApplicationProtocol(ctx)
	}
	if hs, ok := conn.(handshakeContext); ok {
		if err := hs.HandshakeContext(ctx); err != nil {
			return "", err
		}
	}
	if cs, ok := conn.(tlsConnectionState); ok {
		return cs.ConnectionState().NegotiatedProtocol, nil
	}
	if cs, ok := conn.(utlsConnectionState); ok {
		return cs.ConnectionState().NegotiatedProtocol, nil
	}
	if cs, ok := conn.(realityConnectionState); ok {
		return cs.ConnectionState().NegotiatedProtocol, nil
	}
	return "", nil
}
