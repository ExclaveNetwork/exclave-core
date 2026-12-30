package anytls

import (
	"context"
	"sync"
	"time"

	anytls "github.com/anytls/sing-anytls"
	"github.com/sagernet/sing/common/uot"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/app/proxyman/outbound"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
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
)

type Outbound struct {
	ctx                      context.Context
	serverAddr               net.Destination
	password                 string
	idleSessionCheckInterval int64
	idleSessionTimeout       int64
	minIdleSession           int64
	disableReuse             bool
	client                   *anytls.Client
	clientAccess             sync.Mutex
	policyManager            policy.Manager
	level                    uint32
}

func NewClient(ctx context.Context, config *ClientConfig) (*Outbound, error) {
	return &Outbound{
		ctx: ctx,
		serverAddr: net.Destination{
			Address: config.Address.AsAddress(),
			Port:    net.Port(config.Port),
			Network: net.Network_TCP,
		},
		password:                 config.Password,
		idleSessionCheckInterval: config.IdleSessionCheckInterval,
		idleSessionTimeout:       config.IdleSessionTimeout,
		minIdleSession:           config.MinIdleSession,
		disableReuse:             config.DisableReuse,
		policyManager:            core.MustFromContext(ctx).GetFeature(policy.ManagerType()).(policy.Manager),
		level:                    config.Level,
	}, nil
}

func (o *Outbound) getClient(dialer internet.Dialer) (*anytls.Client, error) {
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
	if streamSettings := handler.StreamSettings(); streamSettings == nil || streamSettings.SecurityType == "" {
		return nil, newError("tls not enabled")
	}
	client, err := anytls.NewClient(o.ctx, anytls.ClientConfig{
		Password:                 o.password,
		IdleSessionCheckInterval: time.Duration(o.idleSessionCheckInterval) * time.Second,
		IdleSessionTimeout:       time.Duration(o.idleSessionTimeout) * time.Second,
		MinIdleSession:           int(o.minIdleSession),
		DisableReuse:             o.disableReuse,
		DialOut: func(ctx context.Context) (net.Conn, error) {
			return dialer.Dial(ctx, o.serverAddr)
		},
		Logger: singbridge.NewLoggerWrapper(newError),
	})
	if err != nil {
		return nil, err
	}
	o.client = client
	return client, nil
}

func (o *Outbound) Process(ctx context.Context, link *transport.Link, dialer internet.Dialer) error {
	outbound := session.OutboundFromContext(ctx)
	if outbound == nil || !outbound.Target.IsValid() {
		return newError("target not specified")
	}
	destination := outbound.Target

	client, err := o.getClient(dialer)
	if err != nil {
		return err
	}

	newError("tunneling request to ", destination, " via ", o.serverAddr.NetAddr()).WriteToLog(session.ExportIDToError(ctx))

	policy := o.policyManager.ForLevel(o.level)
	ctx, cancel := context.WithCancel(ctx)
	timer := signal.CancelAfterInactivity(ctx, cancel, policy.Timeouts.GetIdleByNetwork(destination.Network))
	defer timer.SetTimeout(0)

	var serverConn net.Conn
	if destination.Network == net.Network_TCP {
		serverConn, err = client.CreateProxy(ctx, singbridge.ToSocksAddr(destination))
	} else {
		serverConn, err = client.CreateProxy(ctx, uot.RequestDestination(uot.Version))
	}
	if err != nil {
		return err
	}
	if destination.Network == net.Network_TCP {
		return singbridge.CopyConn(ctx, singbridge.NewPipeConnWrapperWithTimer(link, timer), serverConn)
	} else {
		uotConn := uot.NewLazyConn(serverConn, uot.Request{Destination: singbridge.ToSocksAddr(destination)})
		return singbridge.CopyPacketConn(ctx, singbridge.NewPacketConnWrapperWithTimer(link, destination, timer), uotConn)
	}
}

func (o *Outbound) InterfaceUpdate() {
	_ = o.Close()
}

func (o *Outbound) Close() error {
	o.clientAccess.Lock()
	client := o.client
	o.client = nil
	o.clientAccess.Unlock()
	if client != nil {
		client.Close()
	}
	return nil
}
