package utls

import (
	"context"
	systls "crypto/tls"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	utls "github.com/refraction-networking/utls"

	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/security"
	"github.com/exclavenetwork/exclave-core/v5/transport/internet/tls"
)

//go:generate go run github.com/exclavenetwork/exclave-core/v5/common/errors/errorgen

func NewUTLSSecurityEngineFromConfig(ctx context.Context, config *Config) (security.Engine, error) {
	if config.TlsConfig == nil {
		return nil, newError("mandatory field tls_config is not specified")
	}
	return &Engine{
		ctx:    ctx,
		config: config,
	}, nil
}

type Engine struct {
	ctx    context.Context
	config *Config
}

func (e *Engine) Client(conn net.Conn, opts ...security.Option) (security.Conn, error) {
	var options []tls.Option
	for _, v := range opts {
		switch s := v.(type) {
		case security.OptionWithALPN:
			if e.config.ForceAlpn == ForcedALPN_TRANSPORT_PREFERENCE_TAKE_PRIORITY {
				options = append(options, tls.WithNextProto(s.ALPNs...))
			}
		case security.OptionWithDestination:
			options = append(options, tls.WithDestination(s.Dest))
		default:
			return nil, newError("unknown option")
		}
	}
	tlsConfig, err := e.config.TlsConfig.GetTLSConfigWithContext(e.ctx, options...)
	if err != nil {
		return nil, err
	}
	utlsConfig, err := uTLSConfigFromTLSConfig(tlsConfig)
	if err != nil {
		return nil, newError("unable to generate utls config from tls config").Base(err)
	}

	preset, err := nameToUTLSPreset(e.config.Imitate)
	if err != nil {
		return nil, newError("unable to get utls preset from name").Base(err)
	}

	utlsClientConn := utls.UClient(conn, utlsConfig, *preset)

	if e.config.NoSNI {
		err = utlsClientConn.RemoveSNIExtension()
		if err != nil {
			return nil, newError("unable to remove server name indication from utls client hello").Base(err)
		}
	}

	err = utlsClientConn.BuildHandshakeState()
	if err != nil {
		return nil, newError("unable to build utls handshake state").Base(err)
	}

	// ALPN is necessary for protocols like websocket to work. The uTLS setting may be overwritten on call into
	// BuildHandshakeState, so we need to check the original tls settings.
	if tlsConfig.NextProtos != nil {
		switch e.config.ForceAlpn {
		case ForcedALPN_NO_ALPN:
			utlsClientConn.Extensions = slices.DeleteFunc(utlsClientConn.Extensions, func(ext utls.TLSExtension) bool {
				switch ext.(type) {
				case *utls.ALPNExtension:
					return true
				default:
					return false
				}
			})
		case ForcedALPN_TRANSPORT_PREFERENCE_TAKE_PRIORITY:
			for _, ext := range utlsClientConn.Extensions {
				if ext, ok := ext.(*utls.ALPNExtension); ok {
					ext.AlpnProtocols = tlsConfig.NextProtos
					break
				}
			}
		}
	}

	switch preset.Client {
	case "Chrome", "Edge": // utls.helloChrome, utls.helloEdge
		versionString := preset.Version
		if index := strings.IndexFunc(versionString, func(r rune) bool {
			return r < '0' || r > '9'
		}); index >= 0 {
			versionString = versionString[:index]
		}
		if version, err := strconv.Atoi(versionString); err == nil && version >= 122 {
			var alpn []string
			for _, ext := range utlsClientConn.Extensions {
				if ext, ok := ext.(*utls.ALPNExtension); ok {
					alpn = ext.AlpnProtocols
					break
				}
			}
			utlsClientConn.Extensions = slices.DeleteFunc(utlsClientConn.Extensions, func(ext utls.TLSExtension) bool {
				switch ext := ext.(type) {
				case *utls.ApplicationSettingsExtension:
					ext.SupportedProtocols = slices.DeleteFunc(ext.SupportedProtocols, func(v string) bool {
						return !slices.Contains(alpn, v)
					})
					return len(ext.SupportedProtocols) == 0
				case *utls.ApplicationSettingsExtensionNew:
					ext.SupportedProtocols = slices.DeleteFunc(ext.SupportedProtocols, func(v string) bool {
						return !slices.Contains(alpn, v)
					})
					return len(ext.SupportedProtocols) == 0
				default:
					return false
				}
			})
		}
	}

	err = utlsClientConn.BuildHandshakeState()
	if err != nil {
		return nil, newError("unable to build utls handshake state after modification").Base(err)
	}

	return &UTLSClientConnection{
		UConn: utlsClientConn,
	}, nil
}

func (e *Engine) GetServerName() string {
	return e.config.TlsConfig.ServerName
}

type UTLSClientConnection struct {
	*utls.UConn
	suppressCloseNotify atomic.Bool
}

func (u *UTLSClientConnection) SuppressCloseNotify() {
	u.suppressCloseNotify.Store(true)
}

func (u *UTLSClientConnection) Close() error {
	if u.suppressCloseNotify.Load() {
		return u.UConn.NetConn().Close()
	}
	return u.UConn.Close()
}

func (u *UTLSClientConnection) GetConnectionApplicationProtocol(ctx context.Context) (string, error) {
	if err := u.HandshakeContext(ctx); err != nil {
		return "", err
	}
	return u.ConnectionState().NegotiatedProtocol, nil
}

func uTLSConfigFromTLSConfig(config *systls.Config) (*utls.Config, error) { // nolint: unparam
	uconfig := &utls.Config{
		Rand:                           config.Rand,
		Time:                           config.Time,
		RootCAs:                        config.RootCAs,
		NextProtos:                     config.NextProtos,
		ServerName:                     config.ServerName,
		VerifyPeerCertificate:          config.VerifyPeerCertificate, // not used
		InsecureSkipVerify:             config.InsecureSkipVerify,
		ClientAuth:                     utls.ClientAuthType(config.ClientAuth),
		ClientCAs:                      config.ClientCAs,
		EncryptedClientHelloConfigList: config.EncryptedClientHelloConfigList,
	}
	if len(config.Certificates) > 0 {
		certificates := make([]utls.Certificate, len(config.Certificates))
		for i, certificate := range config.Certificates {
			certificates[i] = utls.Certificate{
				Certificate: certificate.Certificate,
				PrivateKey:  certificate.PrivateKey,
			}
		}
		uconfig.Certificates = certificates
	}
	if config.VerifyConnection != nil {
		uconfig.VerifyConnection = func(state utls.ConnectionState) error {
			return config.VerifyConnection(systls.ConnectionState{
				// Only `PeerCertificates` is used.
				PeerCertificates: state.PeerCertificates,
			})
		}
	}
	return uconfig, nil
}

func init() {
	common.Must(common.RegisterConfig((*Config)(nil), func(ctx context.Context, config interface{}) (interface{}, error) {
		return NewUTLSSecurityEngineFromConfig(ctx, config.(*Config))
	}))
}
