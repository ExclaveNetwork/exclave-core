package reality

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/mldsa"
	"crypto/sha256"
	"crypto/sha512"
	gotls "crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/net/http2"

	"github.com/exclavenetwork/exclave-core/v5/common/dice"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
)

type UConn struct {
	*utls.UConn
	serverName          string
	authKey             []byte
	mldsaPublicKey      *mldsa.PublicKey
	verified            bool
	suppressCloseNotify atomic.Bool
}

func (c *UConn) SuppressCloseNotify() {
	c.suppressCloseNotify.Store(true)
}

func (c *UConn) Close() error {
	if c.suppressCloseNotify.Load() {
		return c.UConn.NetConn().Close()
	}
	return c.UConn.Close()
}

func (c *UConn) verifyConnection(state utls.ConnectionState) error {
	if pub, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok {
		h := hmac.New(sha512.New, c.authKey)
		h.Write(pub)
		if bytes.Equal(h.Sum(nil), state.PeerCertificates[0].Signature) {
			if c.mldsaPublicKey != nil {
				if len(state.PeerCertificates[0].Extensions) > 0 {
					h.Write(c.HandshakeState.Hello.Raw)
					h.Write(c.HandshakeState.ServerHello.Raw)
					if mldsa.Verify(c.mldsaPublicKey, h.Sum(nil), state.PeerCertificates[0].Extensions[0].Value, nil) == nil {
						c.verified = true
						return nil
					}
				}
			} else {
				c.verified = true
				return nil
			}
		}
	}
	opts := x509.VerifyOptions{
		DNSName:       c.serverName,
		Intermediates: x509.NewCertPool(),
	}
	for _, cert := range state.PeerCertificates[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if _, err := state.PeerCertificates[0].Verify(opts); err != nil {
		return err
	}
	return nil
}

func uclient(ctx context.Context, conn net.Conn, dest net.Destination, config *Config, opts ...option) (net.Conn, error) {
	uConn := &UConn{}
	if len(config.Mldsa65Verify) > 0 {
		mldsaPublicKey, err := mldsa.NewPublicKey(mldsa.MLDSA65(), config.Mldsa65Verify)
		if err != nil {
			return nil, err
		}
		uConn.mldsaPublicKey = mldsaPublicKey
	}
	utlsConfig := &utls.Config{
		VerifyConnection:       uConn.verifyConnection,
		ServerName:             config.ServerName,
		InsecureSkipVerify:     true,
		SessionTicketsDisabled: true,
	}
	if utlsConfig.ServerName == "" {
		utlsConfig.ServerName = dest.Address.String()
	}
	uConn.serverName = utlsConfig.ServerName
	fingerprint := getFingerprint(config.Fingerprint)
	if fingerprint == nil {
		return nil, newError("REALITY: failed to get fingerprint").AtError()
	}
	uConn.UConn = utls.UClient(conn, utlsConfig, *fingerprint)
	if err := uConn.BuildHandshakeState(); err != nil {
		return nil, newError("REALITY: unable to build client hello").Base(err)
	}
	if *fingerprint == utls.HelloGolang {
		if config.DisableX25519Mlkem768 {
			utlsConfig.CurvePreferences = []utls.CurveID{utls.X25519, utls.CurveP256, utls.CurveP384, utls.CurveP521}
		}
		for _, opt := range opts {
			opt(utlsConfig)
		}
		if hello := uConn.HandshakeState.Hello; hello.Raw == nil {
			raw, err := hello.Marshal()
			if err != nil {
				return nil, err
			}
			hello.Raw = raw
		}
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, newError("REALITY: unable to build client hello")
		}
	} else if config.DisableX25519Mlkem768 {
		for _, extension := range uConn.Extensions {
			if ext, ok := extension.(*utls.SupportedCurvesExtension); ok {
				ext.Curves = slices.DeleteFunc(ext.Curves, func(curveID utls.CurveID) bool {
					return curveID == utls.X25519MLKEM768 ||
						curveID == utls.SecP256r1MLKEM768 ||
						curveID == utls.SecP384r1MLKEM1024 ||
						curveID == utls.X25519Kyber768Draft00
				})
			}
			if ext, ok := extension.(*utls.KeyShareExtension); ok {
				ext.KeyShares = slices.DeleteFunc(ext.KeyShares, func(share utls.KeyShare) bool {
					return share.Group == utls.X25519MLKEM768 ||
						share.Group == utls.SecP256r1MLKEM768 ||
						share.Group == utls.SecP384r1MLKEM1024 ||
						share.Group == utls.X25519Kyber768Draft00
				})
			}
		}
		if err := uConn.BuildHandshakeState(); err != nil {
			return nil, newError("REALITY: unable to build client hello")
		}
	}
	switch fingerprint.Client {
	case "Chrome", "Edge": // utls.helloChrome, utls.helloEdge
		// not used, for defensive programming only
		versionString := fingerprint.Version
		if index := strings.IndexFunc(versionString, func(r rune) bool {
			return r < '0' || r > '9'
		}); index >= 0 {
			versionString = versionString[:index]
		}
		if version, err := strconv.Atoi(versionString); err == nil && version >= 122 {
			var alpn []string
			for _, ext := range uConn.Extensions {
				if ext, ok := ext.(*utls.ALPNExtension); ok {
					alpn = ext.AlpnProtocols
					break
				}
			}
			uConn.Extensions = slices.DeleteFunc(uConn.Extensions, func(ext utls.TLSExtension) bool {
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
			if err := uConn.BuildHandshakeState(); err != nil {
				return nil, newError("REALITY: unable to build client hello")
			}
		}
	}
	hello := uConn.HandshakeState.Hello
	hello.SessionId = make([]byte, 32)
	copy(hello.Raw[39:], hello.SessionId) // the fixed location of `Session ID`
	hello.SessionId[0] = 25               // Version_x
	hello.SessionId[1] = 5                // Version_y
	hello.SessionId[2] = 16               // Version_z
	hello.SessionId[3] = 0                // reserved
	binary.BigEndian.PutUint32(hello.SessionId[4:], uint32(time.Now().Unix()))
	copy(hello.SessionId[8:], config.ShortId)
	publicKey, err := ecdh.X25519().NewPublicKey(config.PublicKey)
	if err != nil {
		return nil, newError("REALITY: publicKey == nil").Base(err)
	}
	var ecdhe *ecdh.PrivateKey
	if keyShareKeys := uConn.HandshakeState.State13.KeyShareKeys; keyShareKeys != nil {
		if keyShareKeys.Ecdhe != nil {
			ecdhe = uConn.HandshakeState.State13.KeyShareKeys.Ecdhe
		}
		if !config.DisableX25519Mlkem768 && ecdhe == nil && keyShareKeys.MlkemEcdhe != nil {
			ecdhe = uConn.HandshakeState.State13.KeyShareKeys.MlkemEcdhe
		}
	}
	if ecdhe == nil {
		return nil, newError("Current fingerprint ", uConn.ClientHelloID.Client, uConn.ClientHelloID.Version, " does not support TLS 1.3, REALITY handshake cannot establish.")
	}
	uConn.authKey, _ = ecdhe.ECDH(publicKey)
	if uConn.authKey == nil {
		return nil, newError("REALITY: SharedKey == nil")
	}
	if _, err := hkdf.New(sha256.New, uConn.authKey, hello.Random[:20], []byte("REALITY")).Read(uConn.authKey); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(uConn.authKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	aead.Seal(hello.SessionId[:0], hello.Random[20:], hello.SessionId[:16], hello.Raw)
	copy(hello.Raw[39:], hello.SessionId)
	if err := uConn.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	if !uConn.verified {
		go func() {
			client := &http.Client{
				Transport: &http2.Transport{
					DialTLSContext: func(ctx context.Context, network, addr string, cfg *gotls.Config) (net.Conn, error) {
						return uConn, nil
					},
				},
			}
			req, err := http.NewRequest("GET", "https://"+uConn.serverName, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", fingerprint.Client)
			req.AddCookie(&http.Cookie{
				Name:  "padding",
				Value: strings.Repeat("0", dice.Roll(32)+30),
			})
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
		}()
		return nil, newError("REALITY: processed invalid connection")
	}
	return uConn, nil
}
