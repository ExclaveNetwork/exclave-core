package splithttp

import (
	"context"
	gotls "crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	uquic "github.com/apernet/quic-go"
	uhttp3 "github.com/apernet/quic-go/http3"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.org/x/net/http2"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/environment"
	"github.com/exclavenetwork/exclave-core/v5/common/environment/envctx"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal/done"
	"github.com/exclavenetwork/exclave-core/v5/features/extension"
	"github.com/exclavenetwork/exclave-core/v5/features/extension/storage"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/reality"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/tls"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/tls/utls"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/transportcommon"
	"github.com/exclavenetwork/exclave-core/v5/transport/pipe"
)

var _ storage.TransientStorageLifecycleReceiver = (*transportConnectionState)(nil)

const (
	// defines the maximum time an idle TCP session can survive in the tunnel, so
	// it should be consistent across HTTP versions and with other transports.
	connIdleTimeout = 300 * time.Second
	// consistent with quic-go
	h3KeepalivePeriod = 10 * time.Second
	// consistent with chrome
	h2KeepalivePeriod = 45 * time.Second
)

type dialerConf struct {
	net.Destination
	*internet.MemoryStreamConfig
}

type transportConnectionState struct {
	scopedDialerMap    map[dialerConf]*XmuxManager
	scopedDialerAccess sync.Mutex
}

func (t *transportConnectionState) IsTransientStorageLifecycleReceiver() {
}

func (t *transportConnectionState) Close() error {
	t.scopedDialerAccess.Lock()
	managers := maps.Values(t.scopedDialerMap)
	clear(t.scopedDialerMap)
	t.scopedDialerAccess.Unlock()
	for manager := range managers {
		for _, client := range manager.xmuxClients {
			if c, ok := client.XmuxConn.(*DefaultDialerClient); ok && !c.closed.Load() {
				c.close()
			}
		}
	}
	return nil
}

func getHTTPClient(ctx context.Context, dest net.Destination, streamSettings *internet.MemoryStreamConfig) (DialerClient, *XmuxClient, error) {
	config := streamSettings.ProtocolSettings.(*Config)
	if reality.ConfigFromStreamSettings(streamSettings) == nil && config.UseBrowserForwarding {
		newError("using browser dialer").WriteToLog(session.ExportIDToError(ctx))
		return &BrowserDialerClient{
			dialer:          core.MustFromContext(ctx).GetFeature(extension.BrowserDialerType()).(extension.BrowserDialer),
			transportConfig: config,
		}, nil, nil
	}

	transportEnvironment := envctx.EnvironmentFromContext(ctx).(environment.TransportEnvironment)
	state, err := transportEnvironment.TransientStorage().Get(ctx, "splithttp-transport-connection-state")
	if err != nil {
		state = &transportConnectionState{}
		transportEnvironment.TransientStorage().Put(ctx, "splithttp-transport-connection-state", state)
		state, err = transportEnvironment.TransientStorage().Get(ctx, "splithttp-transport-connection-state")
		if err != nil {
			return nil, nil, newError("failed to get splithttp transport connection state").Base(err)
		}
	}
	stateTyped := state.(*transportConnectionState)

	stateTyped.scopedDialerAccess.Lock()
	defer stateTyped.scopedDialerAccess.Unlock()

	if stateTyped.scopedDialerMap == nil {
		stateTyped.scopedDialerMap = make(map[dialerConf]*XmuxManager)
	}

	xmuxManager, found := stateTyped.scopedDialerMap[dialerConf{dest, streamSettings}]

	if !found {
		transportConfig := streamSettings.ProtocolSettings.(*Config)
		xmuxManager, err = NewXmuxManager(transportConfig.Xmux, func() XmuxConn {
			return createHTTPClient(ctx, dest, streamSettings)
		})
		if err != nil {
			return nil, nil, err
		}
		stateTyped.scopedDialerMap[dialerConf{dest, streamSettings}] = xmuxManager
	}

	xmuxClient := xmuxManager.GetXmuxClient(ctx)
	return xmuxClient.XmuxConn.(DialerClient), xmuxClient, nil
}

type httpVersion uint8

const (
	httpVersionAuto = iota
	httpVersion1
	httpVersion2
	httpVersion3
)

func decideHTTPVersion(tlsConfig *tls.Config, realityConfig *reality.Config) httpVersion {
	if realityConfig != nil {
		return httpVersion2
	}
	if tlsConfig == nil {
		return httpVersion1
	}
	if len(tlsConfig.NextProtocol) == 1 {
		switch tlsConfig.NextProtocol[0] {
		case "http/1.1":
			return httpVersion1
		case "h3":
			return httpVersion3
		}
	}
	return httpVersionAuto
}

func httpVersionName(version httpVersion) string {
	switch version {
	case httpVersion1:
		return "1.1"
	case httpVersion2:
		return "2"
	case httpVersion3:
		return "3"
	default:
		return "auto"
	}
}

func createHTTPClient(ctx context.Context, dest net.Destination, streamSettings *internet.MemoryStreamConfig) DialerClient {
	var tlsConfig *tls.Config
	var realityConfig *reality.Config
	switch cfg := streamSettings.SecuritySettings.(type) {
	case *tls.Config:
		tlsConfig = cfg
	case *utls.Config:
		tlsConfig = cfg.GetTlsConfig()
	case *reality.Config:
		realityConfig = cfg
	}

	httpVersion := decideHTTPVersion(tlsConfig, realityConfig)
	if httpVersion == httpVersion3 {
		dest.Network = net.Network_UDP // better to keep this line
	}

	dialContext := func(_ context.Context) (net.Conn, error) {
		detachedCtx := core.ToBackgroundDetachedContext(ctx)
		if realityConfig != nil {
			conn, err := internet.DialSystem(detachedCtx, dest, streamSettings.SocketSettings)
			if err != nil {
				return nil, err
			}
			realityConn, err := reality.Client(detachedCtx, conn, dest, realityConfig, reality.WithNextProto("h2", "http/1.1"))
			if err != nil {
				conn.Close()
				return nil, err
			}
			return realityConn, nil
		}
		return transportcommon.DialWithSecuritySettings(detachedCtx, dest, streamSettings)
	}

	var transport http.RoundTripper

	switch httpVersion {
	case httpVersion3:
		if streamSettings.ProtocolSettings.(*Config).ChromeParrot {
			transport = &uhttp3.Transport{
				QUICConfig: &uquic.Config{
					// all necessary fields other than ConnectionIDGenerator are populated by the QUIC library
					ChromeParrot: true,
				},
				Dial: func(_ context.Context, addr string, _ *gotls.Config, cfg *uquic.Config) (*uquic.Conn, error) {
					tlsCfg, err := tlsConfig.GetTLSConfigWithContext(ctx, tls.WithDestination(dest))
					if err != nil {
						return nil, err
					}
					// workaround https://github.com/apernet/quic-go/blob/184d081eef3e9edd5cb7c0ddf2460c91f2e6adb1/internal/handshake/tls_conn_utls.go#L57-L63
					// Convert VerifyConnection to VerifyPeerCertificate. Session resumption is not used.
					if tlsCfg.VerifyConnection != nil {
						verifyConnection := tlsCfg.VerifyConnection
						tlsCfg.VerifyConnection = nil
						verifyPeerCertificate := tlsCfg.VerifyPeerCertificate
						tlsCfg.VerifyPeerCertificate = func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
							if verifyPeerCertificate != nil {
								err := verifyPeerCertificate(rawCerts, verifiedChains)
								if err != nil {
									return err
								}
							}
							certs := make([]*x509.Certificate, len(rawCerts))
							for i, rawCert := range rawCerts {
								cert, err := x509.ParseCertificate(rawCert)
								if err != nil {
									return err
								}
								certs[i] = cert
							}
							return verifyConnection(gotls.ConnectionState{
								// Only `PeerCertificates` is used.
								PeerCertificates: certs,
							})
						}
					}
					// Convert mTLS client certificates from Certificates to GetClientCertificate.
					if tlsCfg.Certificates != nil {
						certs := tlsCfg.Certificates
						tlsCfg.Certificates = nil
						// If GetClientCertificate is not nil, Certificates will be ignored.
						if tlsCfg.GetClientCertificate == nil {
							tlsCfg.GetClientCertificate = func(cri *gotls.CertificateRequestInfo) (*gotls.Certificate, error) {
								for _, cert := range certs {
									if err := cri.SupportsCertificate(&cert); err != nil {
										continue
									}
									return &cert, nil
								}
								// If Certificate.Certificate is empty then no certificate will be sent to the server.
								return new(gotls.Certificate), nil
							}
						}
					}
					detachedCtx := core.ToBackgroundDetachedContext(ctx)
					rawConn, err := internet.DialSystem(detachedCtx, dest, streamSettings.SocketSettings)
					if err != nil {
						return nil, err
					}
					var packetConn net.PacketConn
					switch rawConn := rawConn.(type) {
					case *internet.PacketConnWrapper:
						packetConn = rawConn.Conn
					case net.PacketConn:
						packetConn = rawConn
					default:
						packetConn = internet.NewConnWrapper(rawConn)
					}
					tr := &uquic.Transport{
						Conn:                  packetConn,
						ConnectionIDGenerator: uquic.ZeroLengthConnectionIDGenerator{},
					}
					quicConn, err := tr.DialEarly(detachedCtx, rawConn.RemoteAddr(), tlsCfg, cfg)
					if err != nil {
						rawConn.Close()
						tr.Close()
						return nil, err
					}
					context.AfterFunc(quicConn.Context(), func() {
						rawConn.Close()
						tr.Close()
					})
					return quicConn, nil
				},
			}
		} else {
			transport = &http3.Transport{
				QUICConfig: &quic.Config{
					MaxIdleTimeout: connIdleTimeout,
					// these two are defaults of quic-go/http3. the default of quic-go (no
					// http3) is different, so it is hardcoded here for clarity.
					// https://github.com/quic-go/quic-go/blob/b8ea5c798155950fb5bbfdd06cad1939c9355878/http3/client.go#L36-L39
					MaxIncomingStreams: -1,
					KeepAlivePeriod:    h3KeepalivePeriod,
				},
				Dial: func(_ context.Context, addr string, _ *gotls.Config, cfg *quic.Config) (*quic.Conn, error) {
					tlsCfg, err := tlsConfig.GetTLSConfigWithContext(ctx, tls.WithDestination(dest))
					if err != nil {
						return nil, err
					}
					detachedCtx := core.ToBackgroundDetachedContext(ctx)
					rawConn, err := internet.DialSystem(detachedCtx, dest, streamSettings.SocketSettings)
					if err != nil {
						return nil, err
					}
					var packetConn net.PacketConn
					switch rawConn := rawConn.(type) {
					case *internet.PacketConnWrapper:
						packetConn = rawConn.Conn
					case net.PacketConn:
						packetConn = rawConn
					default:
						packetConn = internet.NewConnWrapper(rawConn)
					}
					quicConn, err := quic.DialEarly(detachedCtx, packetConn, rawConn.RemoteAddr(), tlsCfg, cfg)
					if err != nil {
						rawConn.Close()
						return nil, err
					}
					return quicConn, nil
				},
			}
		}
	case httpVersion2:
		transport = &http2.Transport{
			DialTLSContext: func(ctxInner context.Context, network string, addr string, cfg *gotls.Config) (net.Conn, error) {
				return dialContext(ctxInner)
			},
			IdleConnTimeout: connIdleTimeout,
			ReadIdleTimeout: h2KeepalivePeriod,
		}
	case httpVersion1:
		httpDialContext := func(ctxInner context.Context, network string, addr string) (net.Conn, error) {
			return dialContext(ctxInner)
		}
		transport = &http.Transport{
			DialTLSContext:  httpDialContext,
			DialContext:     httpDialContext,
			IdleConnTimeout: connIdleTimeout,
			// chunked transfer download with KeepAlives is buggy with
			// http.Client and our custom dial context.
			DisableKeepAlives: true,
		}
	case httpVersionAuto:
		transport = newALPNTransport(dialContext)
	default:
		panic("invalid")
	}

	client := &DefaultDialerClient{
		transportConfig: streamSettings.ProtocolSettings.(*Config),
		client: &http.Client{
			Transport: transport,
		},
		httpVersion:    httpVersion,
		dialUploadConn: dialContext,
	}
	if httpVersion == httpVersionAuto || httpVersion == httpVersion1 {
		client.uploadRawPool.Store(&sync.Pool{})
	}

	return client
}

func init() {
	common.Must(internet.RegisterTransportDialer(protocolName, Dial))
}

func Dial(ctx context.Context, dest net.Destination, streamSettings *internet.MemoryStreamConfig) (internet.Connection, error) {
	var tlsConfig *tls.Config
	var realityConfig *reality.Config
	switch cfg := streamSettings.SecuritySettings.(type) {
	case *tls.Config:
		tlsConfig = cfg
	case *utls.Config:
		tlsConfig = cfg.GetTlsConfig()
	case *reality.Config:
		realityConfig = cfg
	}

	httpVersion := decideHTTPVersion(tlsConfig, realityConfig)
	if httpVersion == httpVersion3 {
		dest.Network = net.Network_UDP
	}

	transportConfiguration := streamSettings.ProtocolSettings.(*Config)
	var requestURL url.URL

	if tlsConfig != nil || realityConfig != nil {
		requestURL.Scheme = "https"
	} else {
		requestURL.Scheme = "http"
	}
	host := transportConfiguration.Host
	if host == "" && tlsConfig != nil {
		host = tlsConfig.ServerName
	}
	if host == "" && realityConfig != nil {
		host = realityConfig.ServerName
	}
	if host == "" {
		host = dest.Address.String()
	}
	switch {
	case transportConfiguration.UseBrowserForwarding && requestURL.Scheme == "https" && dest.Port != 443:
		requestURL.Host = net.JoinHostPort(host, dest.Port.String())
	case transportConfiguration.UseBrowserForwarding && requestURL.Scheme == "http" && dest.Port != 80:
		requestURL.Host = net.JoinHostPort(host, dest.Port.String())
	default:
		requestURL.Host = host
	}

	requestURL.Path = transportConfiguration.GetNormalizedPath()
	requestURL.RawQuery = transportConfiguration.GetNormalizedQuery()

	httpClient, xmuxClient, err := getHTTPClient(ctx, dest, streamSettings)
	if err != nil {
		return nil, err
	}

	mode := transportConfiguration.Mode
	if mode == "" || mode == "auto" {
		mode = "packet-up"
		if realityConfig != nil {
			mode = "stream-one"
			if transportConfiguration.DownloadSettings != nil {
				mode = "stream-up"
			}
		}
	}

	sessionId := ""
	if mode != "stream-one" {
		sessionId, err = transportConfiguration.GenerateSessionID()
		if err != nil {
			return nil, err
		}
	}

	newError(fmt.Sprintf("XHTTP is dialing to %s, mode %s, HTTP version %s, host %s", dest, mode, httpVersionName(httpVersion), requestURL.Host)).AtInfo().WriteToLog(session.ExportIDToError(ctx))

	requestURLForDownload := requestURL
	httpClientForDownload := httpClient
	xmuxClientForDownload := xmuxClient
	if transportConfiguration.DownloadSettings != nil {
		if mode == "stream-one" {
			return nil, newError(`Can not use "downloadSettings" in "stream-one" mode.`)
		}
		streamSettingsForDownload, err := toMemoryStreamConfig(transportConfiguration.DownloadSettings)
		if err != nil {
			return nil, err
		}
		destForDownload := net.Destination{
			Address: transportConfiguration.DownloadSettings.Address.AsAddress(),
			Port:    net.Port(transportConfiguration.DownloadSettings.Port),
			Network: net.Network_TCP,
		}
		var tlsConfigForDownload *tls.Config
		var realityConfigForDownload *reality.Config
		switch cfg := streamSettingsForDownload.SecuritySettings.(type) {
		case *tls.Config:
			tlsConfigForDownload = cfg
		case *utls.Config:
			tlsConfigForDownload = cfg.GetTlsConfig()
		case *reality.Config:
			realityConfigForDownload = cfg
		}
		httpVersionForDownload := decideHTTPVersion(tlsConfigForDownload, realityConfigForDownload)
		if httpVersionForDownload == httpVersion3 {
			destForDownload.Network = net.Network_UDP
		}
		if tlsConfigForDownload != nil || realityConfigForDownload != nil {
			requestURLForDownload.Scheme = "https"
		} else {
			requestURLForDownload.Scheme = "http"
		}
		downloadConfig := streamSettingsForDownload.ProtocolSettings.(*Config)
		hostForDownload := downloadConfig.Host
		if hostForDownload == "" && tlsConfigForDownload != nil {
			hostForDownload = tlsConfigForDownload.ServerName
		}
		if hostForDownload == "" && realityConfigForDownload != nil {
			hostForDownload = realityConfigForDownload.ServerName
		}
		if hostForDownload == "" {
			hostForDownload = destForDownload.Address.String()
		}
		switch {
		case transportConfiguration.UseBrowserForwarding && requestURLForDownload.Scheme == "https" && destForDownload.Port != 443:
			requestURLForDownload.Host = net.JoinHostPort(hostForDownload, destForDownload.Port.String())
		case transportConfiguration.UseBrowserForwarding && requestURLForDownload.Scheme == "http" && destForDownload.Port != 80:
			requestURLForDownload.Host = net.JoinHostPort(hostForDownload, destForDownload.Port.String())
		default:
			requestURLForDownload.Host = hostForDownload
		}
		requestURLForDownload.Path = downloadConfig.GetNormalizedPath()
		requestURLForDownload.RawQuery = downloadConfig.GetNormalizedQuery()
		memoryConfig := streamSettingsForDownload.toInternetMemoryStreamConfig()
		memoryConfig.SocketSettings = streamSettings.SocketSettings
		httpClientForDownload, xmuxClientForDownload, err = getHTTPClient(ctx, destForDownload, memoryConfig)
		if err != nil {
			return nil, err
		}
		newError(fmt.Sprintf("XHTTP is downloading from %s, mode %s, HTTP version %s, host %s", destForDownload, "stream-down", httpVersionName(httpVersionForDownload), requestURLForDownload.Host)).AtInfo().WriteToLog(session.ExportIDToError(ctx))
	}

	if xmuxClient != nil {
		xmuxClient.AddRunning()
	}
	if xmuxClientForDownload != nil && xmuxClientForDownload != xmuxClient {
		xmuxClientForDownload.AddRunning()
	}

	var closed atomic.Int32

	reader, writer := io.Pipe()
	conn := &splitConn{
		writer: writer,
		onClose: func() {
			if closed.Add(1) > 1 {
				return
			}
			if xmuxClient != nil {
				xmuxClient.DoneRunning()
			}
			if xmuxClientForDownload != nil && xmuxClientForDownload != xmuxClient {
				xmuxClientForDownload.DoneRunning()
			}
		},
	}

	if mode == "stream-one" {
		requestURL.Path = transportConfiguration.GetNormalizedPath()
		if xmuxClient != nil {
			xmuxClient.LeftRequests.Add(-1)
		}
		conn.reader, conn.remoteAddr, conn.localAddr, err = httpClient.OpenStream(ctx, requestURL.String(), sessionId, reader, false)
		if err != nil { // browser dialer only
			return nil, err
		}
		return internet.Connection(conn), nil
	} else { // stream-down
		if xmuxClientForDownload != nil {
			xmuxClientForDownload.LeftRequests.Add(-1)
		}
		conn.reader, conn.remoteAddr, conn.localAddr, err = httpClientForDownload.OpenStream(ctx, requestURL.String(), sessionId, nil, false)
		if err != nil { // browser dialer only
			return nil, err
		}
	}
	if mode == "stream-up" {
		if xmuxClient != nil {
			xmuxClient.LeftRequests.Add(-1)
		}
		_, _, _, err = httpClient.OpenStream(ctx, requestURL.String(), sessionId, reader, true)
		if err != nil { // browser dialer only
			return nil, err
		}
		return internet.Connection(conn), nil
	}

	scMaxEachPostBytes := transportConfiguration.GetNormalizedScMaxEachPostBytes()
	scMinPostsIntervalMs := transportConfiguration.GetNormalizedScMinPostsIntervalMs()

	maxUploadSize := int32(scMaxEachPostBytes.rand())
	// WithSizeLimit(0) will still allow single bytes to pass, and a lot of
	// code relies on this behavior. Subtract 1 so that together with
	// uploadWriter wrapper, exact size limits can be enforced
	// uploadPipeReader, uploadPipeWriter := pipe.New(pipe.WithSizeLimit(maxUploadSize - 1))
	uploadPipeReader, uploadPipeWriter := pipe.New(pipe.WithSizeLimit(max(0, maxUploadSize-buf.Size)))

	conn.writer = &uploadWriter{
		uploadPipeWriter,
		maxUploadSize,
	}

	go func() {
		var seq int64
		var lastWrite time.Time

		dynamicHTTPClient := httpClient
		dynamicXmuxClient := xmuxClient
		for {
			// by offloading the uploads into a buffered pipe, multiple conn.Write
			// calls get automatically batched together into larger POST requests.
			// without batching, bandwidth is extremely limited.
			remainder, err := uploadPipeReader.ReadMultiBuffer()
			if err != nil {
				break
			}

			doSplit := atomic.Bool{}
			for doSplit.Store(true); doSplit.Load(); {
				var chunk buf.MultiBuffer
				remainder, chunk = buf.SplitSize(remainder, maxUploadSize)
				if chunk.IsEmpty() {
					break
				}

				wroteRequest := done.New()

				ctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
					WroteRequest: func(httptrace.WroteRequestInfo) {
						wroteRequest.Close()
					},
				})

				seqStr := strconv.FormatInt(seq, 10)
				seq += 1

				if scMinPostsIntervalMs.From > 0 {
					time.Sleep(time.Duration(scMinPostsIntervalMs.rand())*time.Millisecond - time.Since(lastWrite))
				}

				lastWrite = time.Now()

				if dynamicXmuxClient != nil && (dynamicXmuxClient.LeftRequests.Add(-1) <= 0 ||
					(dynamicXmuxClient.UnreusableAt != time.Time{} && lastWrite.After(dynamicXmuxClient.UnreusableAt))) {
					dynamicHTTPClient, dynamicXmuxClient, err = getHTTPClient(ctx, dest, streamSettings)
					if err != nil {
						newError(err).AtError().WriteToLog(session.ExportIDToError(ctx))
						break
					}
				}

				go func(hClient DialerClient) {
					err := hClient.PostPacket(
						ctx,
						requestURL.String(),
						sessionId,
						seqStr,
						chunk,
					)
					wroteRequest.Close()
					if err != nil {
						newError("failed to send upload").Base(err).WriteToLog(session.ExportIDToError(ctx))
						uploadPipeReader.Interrupt()
						doSplit.Store(false)
					}
				}(dynamicHTTPClient)

				if _, ok := dynamicHTTPClient.(*DefaultDialerClient); ok {
					<-wroteRequest.Wait()
				}
			}
		}
	}()

	return internet.Connection(conn), nil
}

// A wrapper around pipe that ensures the size limit is exactly honored.
//
// The MultiBuffer pipe accepts any single WriteMultiBuffer call even if that
// single MultiBuffer exceeds the size limit, and then starts blocking on the
// next WriteMultiBuffer call. This means that ReadMultiBuffer can return more
// bytes than the size limit. We work around this by splitting a potentially
// too large write up into multiple.
type uploadWriter struct {
	*pipe.Writer
	maxLen int32
}

func (w uploadWriter) Write(b []byte) (int, error) {
	/*
		capacity := int(w.maxLen - w.Len())
		if capacity > 0 && capacity < len(b) {
			b = b[:capacity]
		}
	*/

	buffer := buf.MultiBufferContainer{}
	_, err := buffer.Write(b)
	if err != nil {
		buffer.Close()
		return 0, err
	}

	writed := 0

	for _, buff := range buffer.MultiBuffer {
		n := int(buff.Len())
		err := w.WriteMultiBuffer(buf.MultiBuffer{buff})
		if err != nil {
			return writed, err
		}
		writed += n
	}
	return writed, nil
}
