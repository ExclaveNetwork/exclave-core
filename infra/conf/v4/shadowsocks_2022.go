package v4

import (
	"github.com/golang/protobuf/proto"

	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/infra/conf/cfgcommon"
	"github.com/exclavenetwork/exclave-core/v5/proxy/shadowsocks_2022"
)

type Shadowsocks2022ServerConfig struct {
	Method           string                       `json:"method"`
	Key              string                       `json:"key"`
	Level            uint32                       `json:"level"`
	Email            string                       `json:"email"`
	Network          *cfgcommon.NetworkList       `json:"network"`
	Users            []*Shadowsocks2022UserConfig `json:"users"`
	Plugin           string                       `json:"plugin"`
	PluginOpts       string                       `json:"pluginOpts"`
	PluginArgs       []string                     `json:"pluginArgs"`
	PluginWorkingDir string                       `json:"pluginWorkingDir"`
}

func (v *Shadowsocks2022ServerConfig) Build() (proto.Message, error) {
	var network []net.Network
	if v.Network != nil {
		network = v.Network.Build()
	}
	config := &shadowsocks_2022.ServerConfig{
		Method:  v.Method,
		Key:     v.Key,
		Level:   v.Level,
		Email:   v.Email,
		Network: network,
	}
	config.Plugin = v.Plugin
	config.PluginOpts = v.PluginOpts
	config.PluginArgs = v.PluginArgs
	config.PluginWorkingDir = v.PluginWorkingDir
	return config, nil
}

type Shadowsocks2022MultiUserServerConfig struct {
	Method           string                       `json:"method"`
	Key              string                       `json:"key"`
	Network          *cfgcommon.NetworkList       `json:"network"`
	Users            []*Shadowsocks2022UserConfig `json:"users"`
	Plugin           string                       `json:"plugin"`
	PluginOpts       string                       `json:"pluginOpts"`
	PluginArgs       []string                     `json:"pluginArgs"`
	PluginWorkingDir string                       `json:"pluginWorkingDir"`
}

type Shadowsocks2022UserConfig struct {
	Key   string `json:"key"`
	Level uint32 `json:"level"`
	Email string `json:"email"`
}

func (v *Shadowsocks2022MultiUserServerConfig) Build() (proto.Message, error) {
	var network []net.Network
	if v.Network != nil {
		network = v.Network.Build()
	}
	var users []*shadowsocks_2022.User
	for _, user := range v.Users {
		users = append(users, &shadowsocks_2022.User{
			Key:   user.Key,
			Level: user.Level,
			Email: user.Email,
		})
	}
	config := &shadowsocks_2022.MultiUserServerConfig{
		Method:  v.Method,
		Key:     v.Key,
		Network: network,
		Users:   users,
	}
	config.Plugin = v.Plugin
	config.PluginOpts = v.PluginOpts
	config.PluginArgs = v.PluginArgs
	config.PluginWorkingDir = v.PluginWorkingDir
	return config, nil
}

type Shadowsocks2022RelayDestinationConfig struct {
	Key     string             `json:"key"`
	Address *cfgcommon.Address `json:"address"`
	Port    uint16             `json:"port"`
	Email   string             `json:"email"`
	Level   uint32             `json:"level"`
}

type Shadowsocks2022RelayServerConfig struct {
	Method           string                                   `json:"method"`
	Key              string                                   `json:"key"`
	Network          *cfgcommon.NetworkList                   `json:"network"`
	Destinations     []*Shadowsocks2022RelayDestinationConfig `json:"destinations"`
	Plugin           string                                   `json:"plugin"`
	PluginOpts       string                                   `json:"pluginOpts"`
	PluginArgs       []string                                 `json:"pluginArgs"`
	PluginWorkingDir string                                   `json:"pluginWorkingDir"`
}

func (v *Shadowsocks2022RelayServerConfig) Build() (proto.Message, error) {
	var network []net.Network
	if v.Network != nil {
		network = v.Network.Build()
	}
	if v.Destinations == nil {
		return nil, newError("shadowsocks 2022: missing relay destinations")
	}
	var destinations []*shadowsocks_2022.RelayDestination
	for _, destination := range v.Destinations {
		if v.Destinations == nil {
			return nil, newError("shadowsocks 2022: missing relay destinations")
		}
		destinations = append(destinations, &shadowsocks_2022.RelayDestination{
			Key:     destination.Key,
			Address: destination.Address.Build(),
			Port:    uint32(destination.Port),
			Email:   destination.Email,
			Level:   destination.Level,
		})
	}
	config := &shadowsocks_2022.RelayServerConfig{
		Method:       v.Method,
		Key:          v.Key,
		Network:      network,
		Destinations: destinations,
	}
	config.Plugin = v.Plugin
	config.PluginOpts = v.PluginOpts
	config.PluginArgs = v.PluginArgs
	config.PluginWorkingDir = v.PluginWorkingDir
	return config, nil
}

type Shadowsocks2022ClientConfig struct {
	Address          *cfgcommon.Address `json:"address"`
	Port             uint16             `json:"port"`
	Method           string             `json:"method"`
	Key              string             `json:"key"`
	Plugin           string             `json:"plugin"`
	PluginOpts       string             `json:"pluginOpts"`
	PluginArgs       []string           `json:"pluginArgs"`
	PluginWorkingDir string             `json:"pluginWorkingDir"`
	UoT              bool               `json:"uot"`
	Level            uint32             `json:"level"`
}

func (v *Shadowsocks2022ClientConfig) Build() (proto.Message, error) {
	if v.Address == nil {
		return nil, newError("shadowsocks 2022: missing server address")
	}
	config := &shadowsocks_2022.ClientConfig{
		Address: v.Address.Build(),
		Port:    uint32(v.Port),
		Method:  v.Method,
		Key:     v.Key,
	}
	config.Plugin = v.Plugin
	config.PluginOpts = v.PluginOpts
	config.PluginArgs = v.PluginArgs
	config.PluginWorkingDir = v.PluginWorkingDir
	config.Uot = v.UoT
	config.Level = v.Level
	return config, nil
}
