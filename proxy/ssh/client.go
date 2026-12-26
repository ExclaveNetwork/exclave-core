package ssh

import (
	"bytes"
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	core "github.com/exclavenetwork/exclave-core/v5"
	"github.com/exclavenetwork/exclave-core/v5/app/proxyman/outbound"
	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/session"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/task"
	"github.com/exclavenetwork/exclave-core/v5/features/policy"
	"github.com/exclavenetwork/exclave-core/v5/proxy"
	"github.com/exclavenetwork/exclave-core/v5/transport"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet"
)

func init() {
	common.Must(common.RegisterConfig((*Config)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		c := &Client{}
		return c, core.RequireFeatures(ctx, func(policyManager policy.Manager) error {
			return c.Init(config.(*Config), policyManager)
		})
	}))
}

var (
	_ proxy.Outbound                    = (*Client)(nil)
	_ proxy.OutboundWithInterfaceUpdate = (*Client)(nil)
	_ proxy.ClosableOutbound            = (*Client)(nil)
)

type sshClient struct {
	*ssh.Client
	keepaliveTask *task.Periodic
	notFirst      bool
	closeOnce     sync.Once
	closeErr      error
}

func (c *sshClient) keepalive() error {
	if !c.notFirst {
		c.notFirst = true
		return nil
	}
	go c.sendKeepalive()
	return nil
}

func (c *sshClient) sendKeepalive() {
	errChan := make(chan error, 1)
	go func() {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil) // blocking call
		errChan <- err
	}()
	select {
	case <-time.After(time.Second * 5):
		newError("keepalive timeout, close ssh client").AtDebug().WriteToLog()
		c.Close()
	case err := <-errChan:
		if err != nil {
			newError("keepalive error, close ssh client").Base(err).AtDebug().WriteToLog()
			c.Close()
		}
	}
}

func (c *sshClient) Close() error {
	c.closeOnce.Do(func() {
		if c.keepaliveTask != nil {
			_ = c.keepaliveTask.Close()
		}
		c.closeErr = c.Client.Close()
	})
	return c.closeErr
}

type Client struct {
	config            *Config
	policyManager     policy.Manager
	server            net.Destination
	client            *sshClient
	clientAccess      sync.Mutex
	auth              []ssh.AuthMethod
	create            sync.Mutex
	hostKeyCallback   ssh.HostKeyCallback
	keepaliveInterval uint32
	closed            atomic.Bool
}

func (c *Client) Init(config *Config, policyManager policy.Manager) error {
	c.config = config
	c.policyManager = policyManager
	c.server = net.Destination{
		Network: net.Network_TCP,
		Address: config.Address.AsAddress(),
		Port:    net.Port(config.Port),
	}

	if config.PrivateKey != "" {
		var signer ssh.Signer
		var err error
		if config.PrivateKeyPassphrase != nil {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(config.PrivateKey), []byte(*config.PrivateKeyPassphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(config.PrivateKey))
		}
		if err != nil {
			return newError("parse private key").Base(err)
		}
		c.auth = append(c.auth, ssh.PublicKeys(signer))
	}
	if config.Password != nil {
		c.auth = append(c.auth, ssh.Password(*config.Password))
	}

	var hostKeys []ssh.PublicKey
	if len(config.HostKey) > 0 {
		data := []byte(config.HostKey)
		for len(data) > 0 {
			publicKey, _, _, rest, err := ssh.ParseAuthorizedKey(data)
			if err != nil {
				break
			}
			hostKeys = append(hostKeys, publicKey)
			data = rest
		}
		if len(hostKeys) == 0 {
			return newError("invalid host key")
		}
		if config.SkipHostKeyVerification {
			return newError("skipHostKeyVerification can't be used with hostKey")
		}
	}

	switch {
	case len(hostKeys) > 0:
		c.hostKeyCallback = func(hostname string, remote net.Addr, hostKey ssh.PublicKey) error {
			if slices.ContainsFunc(hostKeys, func(key ssh.PublicKey) bool {
				return bytes.Equal(hostKey.Marshal(), key.Marshal())
			}) {
				return nil
			}
			return newError("ssh host key mismatch, server sends ", hostKey.Type(), " ", base64.StdEncoding.EncodeToString(hostKey.Marshal())).AtError()
		}
	case config.SkipHostKeyVerification:
		c.hostKeyCallback = func(hostname string, remote net.Addr, hostKey ssh.PublicKey) error {
			newError("please save host key for verification").AtError().WriteToLog()
			newError(hostKey.Type(), " ", base64.StdEncoding.EncodeToString(hostKey.Marshal())).AtError().WriteToLog()
			return nil
		}
	default:
		return newError("missing host key")
	}
	c.keepaliveInterval = config.KeepaliveInterval
	return nil
}

func (c *Client) Process(ctx context.Context, link *transport.Link, dialer internet.Dialer) error {
	handler, ok := dialer.(*outbound.Handler)
	if !ok {
		panic("dialer is not *outbound.Handler")
	}
	if handler.MuxEnabled() {
		return newError("mux enabled")
	}
	if handler.TransportLayerEnabled() {
		return newError("transport layer enabled")
	}
	if streamSettings := handler.StreamSettings(); streamSettings != nil && streamSettings.SecurityType != "" {
		return newError("tls enabled")
	}

	outbound := session.OutboundFromContext(ctx)
	if outbound == nil || !outbound.Target.IsValid() {
		return newError("target not specified")
	}
	destination := outbound.Target
	if destination.Network != net.Network_TCP {
		return newError("only TCP is supported in SSH proxy")
	}

	client, err := c.connect(ctx, dialer)
	if err != nil {
		return err
	}

	newError("tunneling request to ", destination, " via ", c.server.NetAddr()).WriteToLog(session.ExportIDToError(ctx))
	dialCtx, dialCancel := context.WithTimeout(ctx, time.Second*5)
	defer dialCancel()
	conn, err := client.DialContext(dialCtx, "tcp", destination.NetAddr())
	if err != nil {
		return newError("failed to open ssh proxy connection").Base(err)
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(ctx)
	sessionPolicy := c.policyManager.ForLevel(c.config.UserLevel)
	timer := signal.CancelAfterInactivity(ctx, cancel, sessionPolicy.Timeouts.ConnectionIdle)

	if err := task.Run(ctx, func() error {
		defer timer.SetTimeout(sessionPolicy.Timeouts.DownlinkOnly)
		return buf.Copy(link.Reader, buf.NewWriter(conn), buf.UpdateActivity(timer))
	}, func() error {
		defer timer.SetTimeout(sessionPolicy.Timeouts.UplinkOnly)
		return buf.Copy(buf.NewReader(conn), link.Writer, buf.UpdateActivity(timer))
	}); err != nil {
		return newError("connection ends").Base(err)
	}

	return nil
}

func (c *Client) connect(ctx context.Context, dialer internet.Dialer) (*sshClient, error) {
	c.create.Lock()
	defer c.create.Unlock()
	if c.closed.Load() {
		return nil, newError("closed")
	}
	c.clientAccess.Lock()
	if c.client != nil {
		defer c.clientAccess.Unlock()
		return c.client, nil
	}
	c.clientAccess.Unlock()

	newError("open connection to ", c.server).AtDebug().WriteToLog(session.ExportIDToError(ctx))

	conn, err := dialer.Dial(ctx, c.server)
	if err != nil {
		return nil, err
	}

	clientConn, chans, reqs, err := ssh.NewClientConn(conn, c.server.Address.String(), &ssh.ClientConfig{
		User:              c.config.User,
		Auth:              c.auth,
		ClientVersion:     c.config.ClientVersion,
		HostKeyAlgorithms: c.config.HostKeyAlgorithms,
		HostKeyCallback:   c.hostKeyCallback,
		BannerCallback: func(message string) error {
			for line := range strings.SplitSeq(message, "\n") {
				newError("| ", line).AtDebug().WriteToLog(session.ExportIDToError(ctx))
			}
			return nil
		},
	})
	if err != nil {
		conn.Close()
		return nil, newError("failed to create ssh connection").Base(err)
	}

	client := &sshClient{
		Client: ssh.NewClient(clientConn, chans, reqs),
	}
	if c.keepaliveInterval > 0 {
		client.keepaliveTask = &task.Periodic{
			Interval: time.Second * time.Duration(c.keepaliveInterval),
			Execute:  client.keepalive,
		}
		_ = client.keepaliveTask.Start()
	}
	c.clientAccess.Lock()
	c.client = client
	c.clientAccess.Unlock()
	go func() {
		err := client.Wait()
		newError("ssh client closed").Base(err).AtDebug().WriteToLog()
		c.clientAccess.Lock()
		c.client = nil
		c.clientAccess.Unlock()
		client.Close()
	}()
	return client, nil
}

func (c *Client) InterfaceUpdate() {
	c.clientAccess.Lock()
	client := c.client
	c.client = nil
	c.clientAccess.Unlock()
	if client != nil {
		client.Close()
	}
}

func (c *Client) Close() error {
	c.closed.Store(true)
	c.clientAccess.Lock()
	client := c.client
	c.client = nil
	c.clientAccess.Unlock()
	if client != nil {
		client.Close()
	}
	return nil
}
