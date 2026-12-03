package v4

import (
	"github.com/golang/protobuf/proto"

	"github.com/exclavenetwork/exclave-core/v5/infra/conf/cfgcommon"
	"github.com/exclavenetwork/exclave-core/v5/proxy/ssh"
)

type SSHClientConfig struct {
	Address                 *cfgcommon.Address `json:"address"`
	Port                    uint32             `json:"port"`
	User                    string             `json:"user"`
	Password                *string            `json:"password"`
	PrivateKey              string             `json:"privateKey"`
	PrivateKeyPassPhrase    *string            `json:"privateKeyPassphrase"`
	HostKey                 string             `json:"hostKey"`
	HostKeyAlgorithms       []string           `json:"hostKeyAlgorithms"`
	ClientVersion           string             `json:"clientVersion"`
	SkipHostKeyVerification bool               `json:"skipHostKeyVerification"`
	UserLevel               uint32             `json:"userLevel"`
	KeepaliveInterval       uint32             `json:"keepaliveInterval"`
}

func (v *SSHClientConfig) Build() (proto.Message, error) {
	if v.Address == nil {
		return nil, newError("missing server address")
	}
	c := &ssh.Config{
		Address:                 v.Address.Build(),
		Port:                    v.Port,
		User:                    v.User,
		Password:                v.Password,
		PrivateKey:              v.PrivateKey,
		PrivateKeyPassphrase:    v.PrivateKeyPassPhrase,
		HostKey:                 v.HostKey,
		HostKeyAlgorithms:       v.HostKeyAlgorithms,
		ClientVersion:           v.ClientVersion,
		SkipHostKeyVerification: v.SkipHostKeyVerification,
		UserLevel:               v.UserLevel,
		KeepaliveInterval:       v.KeepaliveInterval,
	}
	return c, nil
}
