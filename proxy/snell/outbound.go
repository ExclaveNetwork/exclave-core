package snell

import (
	"context"
	"net"
	"sync"

	snell "github.com/sagernet/sing-snell"
	"github.com/sagernet/sing-snell/snellv4"
	"github.com/sagernet/sing-snell/snellv6"
	"github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/network"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/app/proxyman/outbound"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/bytespool"
	v2net "github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/singbridge"
	"github.com/exclavenetwork/exclave-core/v5/features/policy"
	"github.com/exclavenetwork/exclave-core/v5/proxy"
	"github.com/exclavenetwork/exclave-core/v5/transport"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
)

func init() {
	common.Must(common.RegisterConfig((*ClientConfig)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		return NewClient(ctx, config.(*ClientConfig))
	}))
}

var (
	_ proxy.Outbound                    = (*Outbound)(nil)
	_ proxy.ClosableOutbound            = (*Outbound)(nil)
	_ proxy.OutboundWithInterfaceUpdate = (*Outbound)(nil)

	_ snellClient = (*snellv4.Client)(nil)
	_ snellClient = (*snellv6.Client)(nil)
)

type snellClient interface {
	DialContext(ctx context.Context, destination metadata.Socksaddr) (net.Conn, error)
	DialPacketConn(conn net.Conn) (network.NetPacketConn, error)
	Reset()
	Close() error
}

type Outbound struct {
	serverAddr    v2net.Destination
	psk           []byte
	userKey       []byte
	obfsMode      snell.ObfsMode
	obfsHost      string
	obfsURI       string
	version       uint32
	reuse         bool
	mode          snellv6.Mode
	client        snellClient
	clientAccess  sync.Mutex
	policyManager policy.Manager
	level         uint32
}

func NewClient(ctx context.Context, config *ClientConfig) (*Outbound, error) {
	if config.Address == nil {
		return nil, newError("missing server address")
	}
	outbound := &Outbound{
		serverAddr: v2net.Destination{
			Address: config.Address.AsAddress(),
			Port:    v2net.Port(config.Port),
			Network: v2net.Network_TCP,
		},
		psk:           []byte(config.Psk),
		userKey:       []byte(config.UserKey),
		version:       config.Version,
		reuse:         config.Reuse,
		policyManager: core.MustFromContext(ctx).GetFeature(policy.ManagerType()).(policy.Manager),
		level:         config.Level,
	}

	if outbound.version != 4 && outbound.version != 6 {
		return nil, newError("unsupported snell version: ", outbound.version)
	}

	if outbound.version == 4 {
		switch config.ObfsMode {
		case "", "none":
			outbound.obfsMode = snell.ObfsModeNone
			if config.ObfsHost != "" {
				return nil, newError(`invalid obfsHost for obfsMode "none"`)
			}
			if config.ObfsUri != "" {
				return nil, newError(`invalid ObfsURI for obfsMode "none"`)
			}
		case "http":
			outbound.obfsMode = snell.ObfsModeHTTP
			outbound.obfsHost = config.ObfsHost
			outbound.obfsURI = config.ObfsUri
		case "tls":
			outbound.obfsMode = snell.ObfsModeTLS
			outbound.obfsHost = config.ObfsHost
			if config.ObfsUri != "" {
				return nil, newError(`invalid ObfsURI for obfsMode "tls"`)
			}
		default:
			return nil, newError("invalid snell obfsMode: ", config.ObfsMode)
		}
		if config.Mode != "" {
			return nil, newError("mode is only valid for version 6")
		}
	}

	if outbound.version == 6 {
		switch config.Mode {
		case "", "default":
			outbound.mode = snellv6.ModeDefault
		case "unshaped":
			outbound.mode = snellv6.ModeUnshaped
		case "unsafe-raw":
			outbound.mode = snellv6.ModeUnsafeRaw
		default:
			return nil, newError("invalid snell mode: ", config.Mode)
		}
		if config.ObfsHost != "" {
			return nil, newError("obfsHost is only valid for version 4")
		}
		if config.ObfsMode != "" {
			return nil, newError("obfsMode is only valid for version 4")
		}
	}
	return outbound, nil
}

func (o *Outbound) getClient(dialer internet.Dialer) (snellClient, error) {
	o.clientAccess.Lock()
	defer o.clientAccess.Unlock()
	if o.client != nil {
		return o.client, nil
	}
	handler, ok := dialer.(*outbound.Handler)
	if !ok {
		panic("dialer is not *outbound.Handler")
	}
	if handler.MuxEnabled() {
		return nil, newError("mux enabled")
	}
	if handler.TransportLayerEnabled() {
		return nil, newError("transport layer enabled")
	}
	if streamSettings := handler.StreamSettings(); streamSettings != nil && streamSettings.SecurityType != "" {
		return nil, newError("tls enabled")
	}

	var client snellClient
	var err error
	if o.version == 6 {
		client, err = snellv6.NewClient(snellv6.ClientOptions{
			PSK:     o.psk,
			UserKey: o.userKey,
			Mode:    o.mode,
			Reuse:   o.reuse,
			Dialer:  singbridge.NewDialerWrapper(dialer),
			Server:  metadata.ParseSocksaddr(o.serverAddr.NetAddr()),
		})
	} else {
		client, err = snellv4.NewClient(snellv4.ClientOptions{
			PSK:      o.psk,
			UserKey:  o.userKey,
			Reuse:    o.reuse,
			ObfsMode: o.obfsMode,
			ObfsHost: o.obfsHost,
			Dialer:   singbridge.NewDialerWrapper(dialer),
			Server:   metadata.ParseSocksaddr(o.serverAddr.NetAddr()),
		})
	}
	if err != nil {
		return nil, err
	}
	o.client = client
	return client, nil
}

func (o *Outbound) Process(ctx context.Context, link *transport.Link, dialer internet.Dialer) error {
	client, err := o.getClient(dialer)
	if err != nil {
		return err
	}

	ob := session.OutboundFromContext(ctx)
	if ob == nil || !ob.Target.IsValid() {
		return newError("target not specified")
	}
	destination := ob.Target

	newError("tunneling request to ", destination, " via ", o.serverAddr.NetAddr()).WriteToLog(session.ExportIDToError(ctx))

	policy := o.policyManager.ForLevel(o.level)
	ctx, cancel := context.WithCancel(ctx)
	timer := signal.CancelAfterInactivity(ctx, cancel, policy.Timeouts.GetIdleByNetwork(destination.Network))
	defer timer.SetTimeout(0)

	if destination.Network == v2net.Network_TCP {
		serverConn, err := client.DialContext(ctx, singbridge.ToSocksAddr(destination))
		if err != nil {
			return err
		}

		// for server-speaks-first protocols
		var firstPayload []byte
		if reader, ok := link.Reader.(buf.TimeoutReader); ok {
			if mb, _ := reader.ReadMultiBufferTimeout(proxy.FirstPayloadTimeout); mb != nil {
				length := mb.Len()
				firstPayload = bytespool.Alloc(length)
				mb, _ = buf.SplitBytes(mb, firstPayload)
				firstPayload = firstPayload[:length]
				buf.ReleaseMulti(mb)
			}
		}
		_, err = serverConn.Write(firstPayload)
		if firstPayload != nil {
			bytespool.Free(firstPayload)
		}
		if err != nil {
			serverConn.Close()
			return singbridge.ReturnError(err)
		}

		return singbridge.CopyConn(ctx, singbridge.NewPipeConnWrapperWithTimer(link, timer), serverConn)
	} else {
		rawConn, err := dialer.Dial(ctx, o.serverAddr)
		if err != nil {
			return err
		}
		serverConn, err := client.DialPacketConn(rawConn)
		if err != nil {
			rawConn.Close()
			return err
		}
		var packetConnWrapper network.PacketConn = singbridge.NewPacketConnWrapperWithTimer(link, destination, timer)
		if destination.Address.Family().IsDomain() {
			packetConnWrapper = newPacketConnWrapper(packetConnWrapper, link.Writer, destination, timer)
		}
		return singbridge.CopyPacketConn(ctx, packetConnWrapper, serverConn)
	}
}

func (o *Outbound) InterfaceUpdate() {
	o.clientAccess.Lock()
	client := o.client
	o.clientAccess.Unlock()
	if client != nil {
		client.Reset()
	}
}

func (o *Outbound) Close() error {
	o.clientAccess.Lock()
	client := o.client
	o.client = nil
	o.clientAccess.Unlock()
	if client != nil {
		_ = client.Close()
	}
	return nil
}
