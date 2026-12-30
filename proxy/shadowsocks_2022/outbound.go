package shadowsocks_2022 // nolint:stylecheck

import (
	"context"
	"strconv"

	shadowsocks "github.com/sagernet/sing-shadowsocks2"
	"github.com/sagernet/sing-shadowsocks2/cipher"
	"github.com/sagernet/sing-shadowsocks2/shadowaead_2022"
	B "github.com/sagernet/sing/common/buf"
	M "github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/uot"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/singbridge"
	"github.com/exclavenetwork/exclave-core/v5/features/policy"
	"github.com/exclavenetwork/exclave-core/v5/proxy"
	"github.com/exclavenetwork/exclave-core/v5/proxy/sip003"
	"github.com/exclavenetwork/exclave-core/v5/transport"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
)

func init() {
	common.Must(common.RegisterConfig((*ClientConfig)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		return NewClient(ctx, config.(*ClientConfig))
	}))
}

var (
	_ proxy.Outbound            = (*Outbound)(nil)
	_ proxy.ClosableOutbound    = (*Outbound)(nil)
	_ proxy.OutboundWithSingMux = (*Outbound)(nil)
	_ proxy.OutboundWithSingUot = (*Outbound)(nil)
)

type Outbound struct {
	ctx           context.Context
	server        net.Destination
	method        cipher.Method
	policyManager policy.Manager
	level         uint32

	plugin         sip003.Plugin
	pluginOverride net.Destination

	streamPlugin sip003.StreamPlugin

	uotClient *uot.Client
}

func (o *Outbound) Close() error {
	if o.plugin != nil {
		return o.plugin.Close()
	}
	return nil
}

func NewClient(ctx context.Context, config *ClientConfig) (*Outbound, error) {
	o := &Outbound{
		ctx: ctx,
		server: net.Destination{
			Address: config.Address.AsAddress(),
			Port:    net.Port(config.Port),
			Network: net.Network_TCP,
		},
		policyManager: core.MustFromContext(ctx).GetFeature(policy.ManagerType()).(policy.Manager),
		level:         config.Level,
	}
	method, err := shadowaead_2022.NewMethod(ctx, config.Method, shadowsocks.MethodOptions{Password: config.Key})
	if err != nil {
		return nil, newError("create method").Base(err)
	}
	o.method = method

	if config.Plugin != "" {
		var plugin sip003.Plugin
		if pc := sip003.Plugins[config.Plugin]; pc != nil {
			plugin = pc()
		} else if sip003.PluginLoader == nil {
			return nil, newError("plugin loader not registered")
		} else {
			plugin = sip003.PluginLoader(config.Plugin)
		}

		if streamPlugin, ok := plugin.(sip003.StreamPlugin); ok {
			o.streamPlugin = streamPlugin
			if err := streamPlugin.InitStreamPlugin(net.Port(config.Port).String(), config.PluginOpts); err != nil {
				return nil, newError("failed to start plugin").Base(err)
			}
			return o, nil
		}

		listener, err := internet.ListenSystem(ctx, &net.TCPAddr{IP: net.LocalHostIP.IP()}, nil)
		if err != nil {
			return nil, newError("failed to get free port for sip003 plugin").Base(err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		listener.Close()

		o.pluginOverride = net.Destination{
			Network: net.Network_TCP,
			Address: net.LocalHostIP,
			Port:    net.Port(port),
		}
		if err := plugin.Init(net.LocalHostIP.String(), strconv.Itoa(port), config.Address.AsAddress().String(), net.Port(config.Port).String(), config.PluginOpts, config.PluginArgs, config.PluginWorkingDir); err != nil {
			return nil, newError("failed to start plugin").Base(err)
		}
		o.plugin = plugin
	}

	if config.Uot {
		o.uotClient = &uot.Client{}
	}

	return o, nil
}

func (o *Outbound) Process(ctx context.Context, link *transport.Link, dialer internet.Dialer) error {
	outbound := session.OutboundFromContext(ctx)
	if outbound == nil || !outbound.Target.IsValid() {
		return newError("target not specified")
	}
	destination := outbound.Target
	network := destination.Network

	newError("tunneling request to ", destination, " via ", o.server.NetAddr()).WriteToLog(session.ExportIDToError(ctx))

	var serverDestination net.Destination
	if network == net.Network_TCP && o.plugin != nil {
		serverDestination = o.pluginOverride
	} else {
		serverDestination = o.server
	}
	serverDestination.Network = network

	if o.uotClient != nil {
		serverDestination.Network = net.Network_TCP
	}

	policy := o.policyManager.ForLevel(o.level)
	ctx, cancel := context.WithCancel(ctx)
	timer := signal.CancelAfterInactivity(ctx, cancel, policy.Timeouts.GetIdleByNetwork(network))
	defer timer.SetTimeout(0)

	connection, err := dialer.Dial(ctx, serverDestination)
	if err != nil {
		return newError("failed to connect to server").Base(err)
	}

	if network == net.Network_TCP {
		if o.streamPlugin != nil {
			connection = o.streamPlugin.StreamConn(connection)
		}
		serverConn := o.method.DialEarlyConn(connection, singbridge.ToSocksAddr(destination))
		var handshake bool
		if timeoutReader, isTimeoutReader := link.Reader.(buf.TimeoutReader); isTimeoutReader {
			mb, err := timeoutReader.ReadMultiBufferTimeout(proxy.FirstPayloadTimeout)
			if err != nil && err != buf.ErrNotTimeoutReader && err != buf.ErrReadTimeout {
				return newError("read payload").Base(err)
			}
			payload := B.New()
			for {
				payload.Reset()
				nb, n := buf.SplitBytes(mb, payload.FreeBytes())
				if n > 0 {
					payload.Truncate(n)
					_, err = serverConn.Write(payload.Bytes())
					if err != nil {
						payload.Release()
						return newError("write payload").Base(err)
					}
					handshake = true
				}
				if nb.IsEmpty() {
					break
				}
				mb = nb
			}
			payload.Release()
		}
		if !handshake {
			_, err = serverConn.Write(nil)
			if err != nil {
				return newError("client handshake").Base(err)
			}
		}
		return singbridge.CopyConn(ctx, singbridge.NewPipeConnWrapper(link), serverConn)
	} else {
		if o.uotClient != nil {
			serverConn := o.method.DialEarlyConn(connection, M.Socksaddr{Fqdn: uot.MagicAddress})
			uotConn, err := o.uotClient.DialEarlyConn(serverConn, false, singbridge.ToSocksAddr(destination))
			if err != nil {
				serverConn.Close()
				return err
			}
			return singbridge.CopyPacketConn(ctx, singbridge.NewPacketConnWrapperWithTimer(link, destination, timer), uotConn)
		}

		serverConn := o.method.DialPacketConn(connection)
		return singbridge.CopyPacketConn(ctx, singbridge.NewPacketConnWrapperWithTimer(link, destination, timer), serverConn)
	}
}

func (*Outbound) SupportSingMux() bool {
	return true
}

func (o *Outbound) SingUotEnabled() bool {
	return o.uotClient != nil
}
