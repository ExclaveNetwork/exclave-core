package quic

import (
	"context"
	"maps"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/environment"
	"github.com/exclavenetwork/exclave-core/v5/common/environment/envctx"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/task"
	"github.com/exclavenetwork/exclave-core/v5/features/dns/localdns"
	"github.com/exclavenetwork/exclave-core/v5/features/extension/storage"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/tls"
)

var _ storage.TransientStorageLifecycleReceiver = (*transportConnectionState)(nil)

type connectionContext struct {
	rawConn   net.PacketConn
	conn      *quic.Conn
	transport *quic.Transport
}

var errConnectionClosed = newError("connection closed")

func (cc *connectionContext) openStream(destAddr net.Addr) (*interConn, error) {
	if !isActive(cc.conn) {
		return nil, errConnectionClosed
	}

	stream, err := cc.conn.OpenStream()
	if err != nil {
		return nil, err
	}

	conn := &interConn{
		stream: stream,
		local:  cc.conn.LocalAddr(),
		remote: destAddr,
	}

	return conn, nil
}

type dialerConf struct {
	net.Destination
	*internet.MemoryStreamConfig
}

type clientConnections struct {
	access  sync.Mutex
	conns   []*connectionContext
	cleanup *task.Periodic
}

func isActive(c *quic.Conn) bool {
	select {
	case <-c.Context().Done():
		return false
	default:
		return true
	}
}

func (c *clientConnections) getInactiveConnections() []*connectionContext {
	var conns []*connectionContext
	for _, cc := range c.conns {
		if !isActive(cc.conn) {
			conns = append(conns, cc)
		}
	}
	return conns
}

func (c *clientConnections) removeInactiveConnections(conns []*connectionContext) {
	for _, cc := range conns {
		if err := cc.conn.CloseWithError(0, ""); err != nil {
			newError("failed to close connection").Base(err).WriteToLog()
		}
		if err := cc.rawConn.Close(); err != nil {
			newError("failed to close raw connection").Base(err).WriteToLog()
		}
		if err := cc.transport.Close(); err != nil {
			newError("failed to close raw connection").Base(err).WriteToLog()
		}
	}
}

func (c *clientConnections) openStream(destAddr net.Addr) *interConn {
	for _, c := range c.conns {
		if !isActive(c.conn) {
			continue
		}

		conn, err := c.openStream(destAddr)
		if err != nil {
			continue
		}

		return conn
	}

	return nil
}

func (c *clientConnections) cleanConnections() error {
	c.access.Lock()
	conns := c.getInactiveConnections()
	c.access.Unlock()
	c.removeInactiveConnections(conns)
	return nil
}

func (c *clientConnections) Close() error {
	c.access.Lock()
	conns := c.conns
	clear(c.conns)
	_ = c.cleanup.Close()
	c.access.Unlock()
	for _, cc := range conns {
		_ = cc.conn.CloseWithError(0, "")
		_ = cc.rawConn.Close()
		_ = cc.transport.Close()
	}
	return nil
}

func (c *clientConnections) openConnection(ctx context.Context, dest net.Destination, streamSettings *internet.MemoryStreamConfig, resolver func(ctx context.Context, domain string) net.Address) (internet.Connection, error) {
	var destAddr *net.UDPAddr
	switch {
	case dest.Address.Family().IsIP():
		destAddr = &net.UDPAddr{
			IP:   dest.Address.IP(),
			Port: int(dest.Port),
		}
	case resolver != nil:
		addr := resolver(ctx, dest.Address.Domain())
		if addr == nil {
			return nil, newError("failed to resolve domain ", dest.Address.Domain())
		}
		destAddr = &net.UDPAddr{
			IP:   addr.IP(),
			Port: int(dest.Port),
		}
	default:
		addr, err := localdns.New().LookupIP(dest.Address.Domain())
		if err != nil {
			return nil, err
		}
		destAddr = &net.UDPAddr{
			IP:   addr[0],
			Port: int(dest.Port),
		}
	}

	if conn := c.openStream(destAddr); conn != nil {
		return conn, nil
	}

	newError("dialing QUIC to ", dest).WriteToLog()

	detachedContext := core.ToBackgroundDetachedContext(ctx)
	rawConn, err := internet.DialSystem(detachedContext, dest, streamSettings.SocketSettings)
	if err != nil {
		return nil, newError("failed to dial to dest: ", err).AtWarning().Base(err)
	}

	quicConfig := &quic.Config{
		HandshakeIdleTimeout: time.Second * 8,
		MaxIdleTimeout:       time.Second * 30,
		KeepAlivePeriod:      time.Second * 15,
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

	config := streamSettings.ProtocolSettings.(*Config)

	sysConn, err := wrapSysConn(packetConn, config)
	if err != nil {
		rawConn.Close()
		return nil, err
	}

	tr := &quic.Transport{
		Conn: sysConn,
	}

	if config.ConnectionIdLength != nil {
		tr.ConnectionIDLength = int(*config.ConnectionIdLength)
	}

	tlsConfig := tls.ConfigFromStreamSettings(streamSettings)
	if tlsConfig == nil {
		tlsConfig = &tls.Config{
			ServerName:    internalDomain,
			AllowInsecure: true,
		}
	}

	// V2Ray <= 5.54.0 sends ALPN h2 and http/1.1
	tc, err := tlsConfig.GetTLSConfigWithContext(detachedContext, tls.WithDestination(dest), tls.WithNextProto("h3"))
	if err != nil {
		sysConn.Close()
		tr.Close()
		return nil, err
	}

	conn, err := tr.Dial(detachedContext, destAddr, tc, quicConfig)
	if err != nil {
		sysConn.Close()
		tr.Close()
		return nil, err
	}

	cc := &connectionContext{
		conn:      conn,
		rawConn:   sysConn,
		transport: tr,
	}

	c.access.Lock()
	c.conns = append(c.conns, cc)
	c.access.Unlock()
	return cc.openStream(destAddr)
}

type transportConnectionState struct {
	scopedDialerMap    map[dialerConf]*clientConnections
	scopedDialerAccess sync.Mutex
}

func (t *transportConnectionState) IsTransientStorageLifecycleReceiver() {
}

func (t *transportConnectionState) Close() error {
	t.scopedDialerAccess.Lock()
	conns := maps.Values(t.scopedDialerMap)
	clear(t.scopedDialerMap)
	t.scopedDialerAccess.Unlock()
	for conn := range conns {
		_ = conn.Close()
	}
	return nil
}

func Dial(ctx context.Context, dest net.Destination, streamSettings *internet.MemoryStreamConfig) (internet.Connection, error) {
	dest.Network = net.Network_UDP
	transportEnvironment := envctx.EnvironmentFromContext(ctx).(environment.TransportEnvironment)
	state, err := transportEnvironment.TransientStorage().Get(ctx, "quic-transport-connection-state")
	if err != nil {
		state = &transportConnectionState{}
		transportEnvironment.TransientStorage().Put(ctx, "quic-transport-connection-state", state)
		state, err = transportEnvironment.TransientStorage().Get(ctx, "quic-transport-connection-state")
		if err != nil {
			return nil, newError("failed to get quic transport connection state").Base(err)
		}
	}
	stateTyped := state.(*transportConnectionState)
	stateTyped.scopedDialerAccess.Lock()
	if stateTyped.scopedDialerMap == nil {
		stateTyped.scopedDialerMap = make(map[dialerConf]*clientConnections)
	}
	client, found := stateTyped.scopedDialerMap[dialerConf{dest, streamSettings}]
	if !found {
		client = new(clientConnections)
		client.cleanup = &task.Periodic{
			Interval: time.Minute,
			Execute:  client.cleanConnections,
		}
		common.Must(client.cleanup.Start())
		stateTyped.scopedDialerMap[dialerConf{dest, streamSettings}] = client
	}
	stateTyped.scopedDialerAccess.Unlock()
	var resolver func(ctx context.Context, domain string) net.Address
	outbound := session.OutboundFromContext(ctx)
	if outbound != nil {
		resolver = outbound.Resolver
	}
	return client.openConnection(ctx, dest, streamSettings, resolver)
}

func init() {
	common.Must(internet.RegisterTransportDialer(protocolName, Dial))
}
