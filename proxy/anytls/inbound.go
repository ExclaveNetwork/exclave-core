package anytls

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"

	anytls "github.com/anytls/sing-anytls"
	"github.com/anytls/sing-anytls/padding"
	"github.com/sagernet/sing/common/auth"
	"github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/network"
	"github.com/sagernet/sing/common/uot"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/log"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/protocol"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/singbridge"
	"github.com/exclavenetwork/exclave-core/v5/common/uuid"
	"github.com/exclavenetwork/exclave-core/v5/features/policy"
	"github.com/exclavenetwork/exclave-core/v5/features/routing"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
)

func init() {
	common.Must(common.RegisterConfig((*ServerConfig)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		return NewServer(ctx, config.(*ServerConfig))
	}))
}

var _ network.TCPConnectionHandlerEx = (*Inbound)(nil)

type Inbound struct {
	sync.Mutex
	users         []*User
	service       *anytls.Service
	policyManager policy.Manager
}

func NewServer(ctx context.Context, config *ServerConfig) (*Inbound, error) {
	inbound := &Inbound{
		policyManager: core.MustFromContext(ctx).GetFeature(policy.ManagerType()).(policy.Manager),
	}
	paddingScheme := padding.DefaultPaddingScheme
	if len(config.PaddingScheme) > 0 {
		paddingScheme = []byte(strings.Join(config.PaddingScheme, "\n"))
	}
	serverConfig := anytls.ServiceConfig{
		PaddingScheme: paddingScheme,
		Handler:       inbound,
		Logger:        singbridge.NewLoggerWrapper(newError),
	}
	for i, user := range config.Users {
		user.Email = strings.ToLower(user.Email)
		if len(user.Email) == 0 {
			u := uuid.New()
			user.Email = "unnamed-user-" + strconv.Itoa(i) + "-" + u.String()
		}
		serverConfig.Users = append(serverConfig.Users, anytls.User{
			Name:     user.Email,
			Password: user.Password,
		})
	}
	service, err := anytls.NewService(serverConfig)
	if err != nil {
		return nil, err
	}
	inbound.users = config.Users
	inbound.service = service
	return inbound, nil
}

func (i *Inbound) Network() []net.Network {
	return []net.Network{net.Network_TCP}
}

func (i *Inbound) Process(ctx context.Context, network net.Network, conn internet.Connection, dispatcher routing.Dispatcher) error {
	inbound := session.InboundFromContext(ctx)
	source := metadata.Socksaddr{}
	if inbound.Source.IsValid() {
		source = metadata.ParseSocksaddr(inbound.Source.NetAddr())
	}
	ctx = session.ContextWithDispatcher(ctx, dispatcher)
	return singbridge.ReturnError(i.service.NewConnection(ctx, conn, source, nil))
}

func (i *Inbound) NewConnectionEx(ctx context.Context, conn net.Conn, source metadata.Socksaddr, destination metadata.Socksaddr, onClose network.CloseHandlerFunc) {
	if destination == uot.RequestDestination(uot.Version) || destination == uot.RequestDestination(uot.LegacyVersion) {
		request, err := uot.ReadRequest(conn)
		if err != nil {
			newError(err).WriteToLog(session.ExportIDToError(ctx))
			if onClose != nil {
				onClose(err)
			}
			return
		}
		if err := i.handleUDP(ctx, uot.NewConn(conn, *request), source, request.Destination); err != nil {
			newError(err).WriteToLog(session.ExportIDToError(ctx))
			if onClose != nil {
				onClose(err)
			}
			return
		}
	} else {
		if err := i.handleTCP(ctx, conn, source, destination); err != nil {
			newError(err).WriteToLog(session.ExportIDToError(ctx))
			if onClose != nil {
				onClose(err)
			}
			return
		}
	}
	if onClose != nil {
		onClose(nil)
	}
}

func (i *Inbound) handleTCP(ctx context.Context, conn net.Conn, source metadata.Socksaddr, destination metadata.Socksaddr) error {
	inbound := session.InboundFromContext(ctx)
	userInt, _ := auth.UserFromContext[int](ctx)
	user := i.users[userInt]
	inbound.User = &protocol.MemoryUser{
		Email: user.Email,
		Level: user.Level,
	}
	ctx = log.ContextWithAccessMessage(ctx, &log.AccessMessage{
		From:   source,
		To:     destination,
		Status: log.AccessAccepted,
		Email:  user.Email,
	})
	newError("tunnelling request to tcp:", destination).WriteToLog(session.ExportIDToError(ctx))
	dispatcher := session.DispatcherFromContext(ctx)

	policy := i.policyManager.ForLevel(user.Level)
	ctx, cancel := context.WithCancel(ctx)
	timer := signal.CancelAfterInactivity(ctx, cancel, policy.Timeouts.GetIdleByNetwork(net.Network_TCP))
	defer timer.SetTimeout(0)

	link, err := dispatcher.Dispatch(ctx, singbridge.ToDestination(destination, net.Network_TCP))
	if err != nil {
		return err
	}
	return singbridge.CopyConn(ctx, conn, singbridge.NewPipeConnWrapperWithTimer(link, timer))
}

func (i *Inbound) handleUDP(ctx context.Context, conn network.PacketConn, source metadata.Socksaddr, destination metadata.Socksaddr) error {
	inbound := session.InboundFromContext(ctx)
	idx, _ := auth.UserFromContext[int](ctx)
	user := i.users[idx]
	inbound.User = &protocol.MemoryUser{
		Email: user.Email,
		Level: user.Level,
	}
	ctx = log.ContextWithAccessMessage(ctx, &log.AccessMessage{
		From:   source,
		To:     destination,
		Status: log.AccessAccepted,
		Email:  user.Email,
	})
	newError("tunnelling request to udp:", destination).WriteToLog(session.ExportIDToError(ctx))
	dispatcher := session.DispatcherFromContext(ctx)

	policy := i.policyManager.ForLevel(user.Level)
	ctx, cancel := context.WithCancel(ctx)
	timer := signal.CancelAfterInactivity(ctx, cancel, policy.Timeouts.GetIdleByNetwork(net.Network_UDP))
	defer timer.SetTimeout(0)

	link, err := dispatcher.Dispatch(ctx, singbridge.ToDestination(destination, net.Network_UDP))
	if err != nil {
		return err
	}
	return singbridge.CopyPacketConn(ctx, conn, singbridge.NewPacketConnWrapperWithTimer(link, singbridge.ToDestination(destination, net.Network_UDP), timer))
}

// AddUser implements proxy.UserManager.AddUser().
func (i *Inbound) AddUser(ctx context.Context, user *protocol.MemoryUser) error {
	account := user.Account.(*MemoryAccount)
	email := strings.ToLower(account.Email)
	if len(email) == 0 {
		u := uuid.New()
		email = "unnamed-user-" + strconv.Itoa(len(i.users)) + "-" + u.String()
		return newError("Email must not be empty.")
	}
	i.Lock()
	defer i.Unlock()
	if slices.ContainsFunc(i.users, func(u *User) bool {
		return u.Email == email
	}) {
		return newError("User ", account.Email, " already exists.")
	}
	i.users = append(i.users, &User{
		Password: account.Password,
		Email:    email,
		Level:    account.Level,
	})
	var users []anytls.User
	for _, u := range i.users {
		users = append(users, anytls.User{
			Name:     u.Email,
			Password: u.Password,
		})
	}
	i.service.UpdateUsers(users)
	return nil
}

// RemoveUser implements proxy.UserManager.RemoveUser().
func (i *Inbound) RemoveUser(ctx context.Context, email string) error {
	email = strings.ToLower(email)
	if email == "" {
		return newError("Email must not be empty.")
	}
	i.Lock()
	defer i.Unlock()
	if !slices.ContainsFunc(i.users, func(u *User) bool {
		return u.Email == email
	}) {
		return newError("User ", email, " does not exist.")
	}
	i.users = slices.DeleteFunc(i.users, func(u *User) bool {
		return u.Email == email
	})
	var users []anytls.User
	for _, user := range i.users {
		users = append(users, anytls.User{
			Name:     user.Email,
			Password: user.Password,
		})
	}
	i.service.UpdateUsers(users)
	return nil
}
