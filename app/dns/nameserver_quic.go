package dns

import (
	"container/list"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net/url"
	"sync"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/app/proxyman"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/net/cnc"
	protocol_dns "github.com/exclavenetwork/exclave-core/v5/common/protocol/dns"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal/pubsub"
	"github.com/exclavenetwork/exclave-core/v5/common/task"
	"github.com/exclavenetwork/exclave-core/v5/common/track"
	dns_feature "github.com/exclavenetwork/exclave-core/v5/features/dns"
	"github.com/exclavenetwork/exclave-core/v5/features/routing"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
)

// NextProtoDQ - During connection establishment, DNS/QUIC support is indicated
// by selecting the ALPN token "doq" in the crypto handshake.
const NextProtoDQ = "doq"

const handshakeIdleTimeout = time.Second * 8

// QUICNameServer implemented DNS over QUIC
type QUICNameServer struct {
	sync.RWMutex
	ips         map[string]record
	pub         *pubsub.Service
	cleanup     *task.Periodic
	name        string
	destination net.Destination
	connection  *quic.Conn
	connCreate  sync.Mutex
	dispatcher  routing.Dispatcher
	closed      bool

	connectionPool          *track.ConnectionPool
	interfaceUpdateCallback *list.Element
}

// NewQUICRemoteNameServer creates DNS-over-QUIC client object for remote resolving
func NewQUICRemoteNameServer(url *url.URL, dispatcher routing.Dispatcher) (*QUICNameServer, error) {
	newError("DNS: created Remote DNS-over-QUIC client for ", url.String()).AtInfo().WriteToLog()

	var err error
	port := net.Port(853)
	if url.Port() != "" {
		port, err = net.PortFromString(url.Port())
		if err != nil {
			return nil, err
		}
	}
	dest := net.UDPDestination(net.ParseAddress(url.Hostname()), port)

	s := &QUICNameServer{
		ips:         make(map[string]record),
		pub:         pubsub.NewService(),
		name:        url.String(),
		destination: dest,
		dispatcher:  dispatcher,
	}
	s.cleanup = &task.Periodic{
		Interval: time.Minute,
		Execute:  s.Cleanup,
	}

	s.interfaceUpdateCallback = proxyman.RegisterInterfaceUpdateCallback(s.interfaceUpdate)

	return s, nil
}

// NewQUICNameServer creates DNS-over-QUIC client object for local resolving
func NewQUICNameServer(url *url.URL) (*QUICNameServer, error) {
	newError("DNS: created Local DNS-over-QUIC client for ", url.String()).AtInfo().WriteToLog()

	var err error
	port := net.Port(853)
	if url.Port() != "" {
		port, err = net.PortFromString(url.Port())
		if err != nil {
			return nil, err
		}
	}
	dest := net.UDPDestination(net.ParseAddress(url.Hostname()), port)

	s := &QUICNameServer{
		ips:         make(map[string]record),
		pub:         pubsub.NewService(),
		name:        url.String(),
		destination: dest,

		connectionPool: track.NewConnectionPool(),
	}
	s.cleanup = &task.Periodic{
		Interval: time.Minute,
		Execute:  s.Cleanup,
	}

	s.interfaceUpdateCallback = proxyman.RegisterInterfaceUpdateCallback(s.interfaceUpdate)

	return s, nil
}

func (s *QUICNameServer) interfaceUpdate() {
	s.Lock()
	if s.connection != nil {
		s.connection.CloseWithError(0, "")
	}
	s.Unlock()
}

func (s *QUICNameServer) Close() error {
	s.Lock()
	s.closed = true
	s.cleanup.Close()
	s.pub.Close()
	connection := s.connection
	connectionPool := s.connectionPool
	s.ips = nil
	proxyman.UnRegisterInterfaceUpdateCallback(s.interfaceUpdateCallback)
	s.Unlock()
	if connectionPool != nil {
		connectionPool.ResetConnections()
	}
	if connection != nil {
		connection.CloseWithError(0, "")
	}
	return nil
}

// Name returns client name
func (s *QUICNameServer) Name() string {
	return s.name
}

// Cleanup clears expired items from cache
func (s *QUICNameServer) Cleanup() error {
	now := time.Now()
	s.Lock()
	defer s.Unlock()

	if len(s.ips) == 0 {
		return newError("nothing to do. stopping...")
	}

	for domain, record := range s.ips {
		if record.A != nil && record.A.Expire.Before(now) {
			record.A = nil
		}
		if record.AAAA != nil && record.AAAA.Expire.Before(now) {
			record.AAAA = nil
		}

		if record.A == nil && record.AAAA == nil {
			newError(s.name, " cleanup ", domain).AtDebug().WriteToLog()
			delete(s.ips, domain)
		} else {
			s.ips[domain] = record
		}
	}

	if len(s.ips) == 0 {
		s.ips = make(map[string]record)
	}

	return nil
}

func (s *QUICNameServer) updateIP(req *dnsRequest, ipRec *IPRecord) {
	elapsed := time.Since(req.start)

	s.Lock()
	rec := s.ips[req.domain]
	updated := false

	switch req.reqType {
	case dns.TypeA:
		if isNewer(rec.A, ipRec) {
			rec.A = ipRec
			updated = true
		}
	case dns.TypeAAAA:
		addr := make([]net.Address, 0)
		for _, ip := range ipRec.IP {
			if len(ip.IP()) == net.IPv6len {
				addr = append(addr, ip)
			}
		}
		ipRec.IP = addr
		if isNewer(rec.AAAA, ipRec) {
			rec.AAAA = ipRec
			updated = true
		}
	}
	newError(s.name, " got answer: ", req.domain, " Type", dns.Type(req.reqType), " -> ", ipRec.IP, " ", elapsed).AtInfo().WriteToLog()

	if updated {
		s.ips[req.domain] = rec
	}
	switch req.reqType {
	case dns.TypeA:
		s.pub.Publish(req.domain+"4", nil)
	case dns.TypeAAAA:
		s.pub.Publish(req.domain+"6", nil)
	}
	s.Unlock()
	common.Must(s.cleanup.Start())
}

func (s *QUICNameServer) NewReqID() uint16 {
	return 0
}

func (s *QUICNameServer) sendQuery(ctx context.Context, domain string, clientIP net.IP, option dns_feature.IPOption) {
	newError(s.name, " querying: ", domain).AtInfo().WriteToLog(session.ExportIDToError(ctx))

	reqs := buildReqMsgs(domain, option, s.NewReqID, genEDNS0Options(clientIP))

	var deadline time.Time
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	} else {
		deadline = time.Now().Add(time.Second * 5)
	}

	for _, req := range reqs {
		go func(r *dnsRequest) {
			// generate new context for each req, using same context
			// may cause reqs all aborted if any one encounter an error
			dnsCtx := ctx

			// reserve internal dns server requested Inbound
			if inbound := session.InboundFromContext(ctx); inbound != nil {
				dnsCtx = session.ContextWithInbound(dnsCtx, inbound)
			}

			dnsCtx = session.ContextWithContent(dnsCtx, &session.Content{
				Protocol:       "quic",
				SkipDNSResolve: true,
			})

			var cancel context.CancelFunc
			dnsCtx, cancel = context.WithDeadline(dnsCtx, deadline)
			defer cancel()

			b, err := protocol_dns.PackMessage(r.msg)
			if err != nil {
				newError("failed to pack dns query").Base(err).AtError().WriteToLog()
				return
			}

			dnsReqBuf := buf.NewWithSize(2 + b.Len())
			defer dnsReqBuf.Release()
			binary.Write(dnsReqBuf, binary.BigEndian, uint16(b.Len()))
			dnsReqBuf.Write(b.Bytes())
			b.Release()

			conn, err := s.openStream(dnsCtx)
			if err != nil {
				newError("failed to open quic connection").Base(err).AtError().WriteToLog()
				return
			}

			defer conn.CancelRead(0)

			_, err = conn.Write(dnsReqBuf.Bytes())
			if err != nil {
				conn.Close()
				newError("failed to send query").Base(err).AtError().WriteToLog()
				return
			}

			_ = conn.Close()

			var length uint16
			err = binary.Read(conn, binary.BigEndian, &length)
			if err != nil {
				newError("failed to parse response length").Base(err).AtError().WriteToLog()
				return
			}
			respBuf := buf.NewWithSize(int32(length))
			defer respBuf.Release()
			_, err = respBuf.ReadFullFrom(conn, int32(length))
			if err != nil {
				newError("failed to read response length").Base(err).AtError().WriteToLog()
				return
			}

			rec, err := parseResponse(respBuf.Bytes())
			if err != nil {
				newError("failed to handle response").Base(err).AtError().WriteToLog()
				return
			}
			s.updateIP(r, rec)
		}(req)
	}
}

func (s *QUICNameServer) QueryRaw(ctx context.Context, request []byte) ([]byte, error) {
	var deadline time.Time
	if d, ok := ctx.Deadline(); ok {
		deadline = d
	} else {
		deadline = time.Now().Add(time.Second * 5)
	}

	// generate new context for each req, using same context
	// may cause reqs all aborted if any one encounter an error
	dnsCtx := ctx

	// reserve internal dns server requested Inbound
	if inbound := session.InboundFromContext(ctx); inbound != nil {
		dnsCtx = session.ContextWithInbound(dnsCtx, inbound)
	}

	dnsCtx = session.ContextWithContent(dnsCtx, &session.Content{
		Protocol:       "quic",
		SkipDNSResolve: true,
	})

	var cancel context.CancelFunc
	dnsCtx, cancel = context.WithDeadline(dnsCtx, deadline)
	defer cancel()

	dnsReqBuf := buf.NewWithSize(2 + int32(len(request)))
	defer dnsReqBuf.Release()
	binary.Write(dnsReqBuf, binary.BigEndian, uint16(len(request)))
	dnsReqBuf.Write(request)

	conn, err := s.openStream(dnsCtx)
	if err != nil {
		return nil, newError("failed to open quic connection").Base(err)
	}

	defer conn.CancelRead(0)

	_, err = conn.Write(dnsReqBuf.Bytes())
	if err != nil {
		conn.Close()
		return nil, newError("failed to send query").Base(err)
	}

	_ = conn.Close()

	var length uint16
	err = binary.Read(conn, binary.BigEndian, &length)
	if err != nil {
		return nil, newError("failed to parse response length").Base(err)
	}
	response := make([]byte, length)
	_, err = io.ReadFull(conn, response)
	if err != nil {
		return nil, newError("failed to read response length").Base(err)
	}

	return response, nil
}

func (s *QUICNameServer) findIPsForDomain(domain string, option dns_feature.IPOption) ([]net.IP, time.Time, error) {
	s.RLock()
	record, found := s.ips[domain]
	s.RUnlock()

	if !found {
		return nil, time.Time{}, errRecordNotFound
	}

	var ips, a, aaaa []net.Address
	var expireAt time.Time
	var err, lastErr error
	updated := false
	if option.IPv4Enable {
		a, expireAt, err = record.A.getIPs()
		if record.A != nil && record.A.TTL == 0 {
			record.A = nil
			updated = true
		}
		if err != nil {
			lastErr = err
		}
		ips = append(ips, a...)
	}

	if option.IPv6Enable {
		aaaa, expireAt, err = record.AAAA.getIPs()
		if record.AAAA != nil && record.AAAA.TTL == 0 {
			record.AAAA = nil
			updated = true
		}
		if err != nil {
			lastErr = err
		}
		ips = append(ips, aaaa...)
	}

	if updated {
		s.Lock()
		s.ips[domain] = record
		s.Unlock()
	}

	if len(ips) > 0 {
		ips, err := toNetIP(ips)
		return ips, expireAt, err
	}

	if lastErr != nil {
		return nil, expireAt, lastErr
	}

	return nil, expireAt, dns_feature.ErrEmptyResponse
}

// QueryIPWithTTL is called from dns.ServerWithTTL->queryIPTimeout
func (s *QUICNameServer) QueryIPWithTTL(ctx context.Context, domain string, clientIP net.IP, option dns_feature.IPOption, disableCache bool) ([]net.IP, time.Time, error) {
	fqdn := Fqdn(domain)

	if disableCache {
		newError("DNS cache is disabled. Querying IP for ", domain, " at ", s.name).AtDebug().WriteToLog()
	} else {
		ips, expireAt, err := s.findIPsForDomain(fqdn, option)
		if err != errRecordNotFound {
			newError(s.name, " cache HIT ", domain, " -> ", ips).Base(err).AtDebug().WriteToLog()
			return ips, expireAt, err
		}
	}

	// ipv4 and ipv6 belong to different subscription groups
	var sub4, sub6 *pubsub.Subscriber
	if option.IPv4Enable {
		sub4 = s.pub.Subscribe(fqdn + "4")
		defer sub4.Close()
	}
	if option.IPv6Enable {
		sub6 = s.pub.Subscribe(fqdn + "6")
		defer sub6.Close()
	}
	done := make(chan interface{})
	go func() {
		if sub4 != nil {
			select {
			case <-sub4.Wait():
			case <-ctx.Done():
			}
		}
		if sub6 != nil {
			select {
			case <-sub6.Wait():
			case <-ctx.Done():
			}
		}
		close(done)
	}()
	s.sendQuery(ctx, fqdn, clientIP, option)

	for {
		ips, expireAt, err := s.findIPsForDomain(fqdn, option)
		if err != errRecordNotFound {
			return ips, expireAt, err
		}

		select {
		case <-ctx.Done():
			return nil, time.Time{}, ctx.Err()
		case <-done:
		}
	}
}

// QueryIP is called from dns.Server->queryIPTimeout
func (s *QUICNameServer) QueryIP(ctx context.Context, domain string, clientIP net.IP, option dns_feature.IPOption, disableCache bool) ([]net.IP, error) {
	ips, _, err := s.QueryIPWithTTL(ctx, domain, clientIP, option, disableCache)
	return ips, err
}

func isActive(s *quic.Conn) bool {
	select {
	case <-s.Context().Done():
		return false
	default:
		return true
	}
}

func (s *QUICNameServer) getConnection(ctx context.Context) (*quic.Conn, error) {
	s.connCreate.Lock()
	defer s.connCreate.Unlock()

	s.Lock()
	closed := s.closed
	connection := s.connection
	if connection != nil {
		if isActive(connection) && !closed {
			s.Unlock()
			return connection, nil
		}
		s.connection = nil
	}
	s.Unlock()
	if connection != nil {
		connection.CloseWithError(0, "")
	}

	conn, err := s.openConnection(ctx)
	if err != nil {
		return nil, err
	}
	s.Lock()
	closed = s.closed
	if !closed {
		s.connection = conn
		s.Unlock()
		return conn, nil
	}
	s.Unlock()
	_ = conn.CloseWithError(0, "")
	return nil, err
}

func (s *QUICNameServer) openConnection(ctx context.Context) (*quic.Conn, error) {
	tlsConfig := &tls.Config{
		ServerName: func() string {
			switch s.destination.Address.Family() {
			case net.AddressFamilyIPv4, net.AddressFamilyIPv6:
				return s.destination.Address.IP().String()
			case net.AddressFamilyDomain:
				return s.destination.Address.Domain()
			default:
				panic("unknown address family")
			}
		}(),
		NextProtos: []string{NextProtoDQ},
	}
	quicConfig := &quic.Config{
		HandshakeIdleTimeout: handshakeIdleTimeout,
	}

	if s.dispatcher != nil {
		detachedCtx := core.ToBackgroundDetachedContext(ctx)
		link, err := s.dispatcher.Dispatch(detachedCtx, s.destination)
		if err != nil {
			return nil, err
		}
		rawConn := cnc.NewConnection(
			cnc.ConnectionInputMulti(link.Writer),
			cnc.ConnectionOutputMultiUDP(link.Reader),
		)
		quicConn, err := quic.Dial(detachedCtx, internet.NewConnWrapper(rawConn), rawConn.RemoteAddr(), tlsConfig, quicConfig)
		if err != nil {
			rawConn.Close()
			return nil, err
		}
		return quicConn, nil
	}

	rawConn, err := internet.DialSystem(session.ContextWithConnectionPool(ctx, s.connectionPool), s.destination, nil)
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
	quicConn, err := quic.Dial(ctx, packetConn, rawConn.RemoteAddr(), tlsConfig, quicConfig)
	if err != nil {
		rawConn.Close()
		return nil, err
	}
	return quicConn, nil
}

func (s *QUICNameServer) openStream(ctx context.Context) (*quic.Stream, error) {
	conn, err := s.getConnection(ctx)
	if err != nil {
		return nil, err
	}

	// open a new stream
	return conn.OpenStreamSync(ctx)
}
