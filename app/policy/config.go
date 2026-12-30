package policy

import (
	"time"

	"github.com/exclavenetwork/exclave-core/v5/features/policy"
)

// Duration converts Second to time.Duration.
func (s *Second) Duration() time.Duration {
	if s == nil {
		return 0
	}
	return time.Second * time.Duration(s.Value)
}

func defaultPolicy() *Policy {
	p := policy.SessionDefault()
	timeout := &Policy_Timeout{
		Handshake:      &Second{Value: uint32(p.Timeouts.Handshake / time.Second)},
		ConnectionIdle: &Second{Value: uint32(p.Timeouts.ConnectionIdle / time.Second)},
		UplinkOnly:     &Second{Value: uint32(p.Timeouts.UplinkOnly / time.Second)},
		DownlinkOnly:   &Second{Value: uint32(p.Timeouts.DownlinkOnly / time.Second)},
	}
	if p.Timeouts.TCPIdle != nil {
		tcpIdle := uint32(*p.Timeouts.TCPIdle / time.Second)
		timeout.TcpIdle = &tcpIdle
	}
	if p.Timeouts.UDPIdle != nil {
		udpIdle := uint32(*p.Timeouts.UDPIdle / time.Second)
		timeout.UdpIdle = &udpIdle
	}
	return &Policy{
		Timeout: timeout,
		Buffer: &Policy_Buffer{
			Connection: p.Buffer.PerConnection,
		},
	}
}

func (p *Policy_Timeout) overrideWith(another *Policy_Timeout) {
	if another.Handshake != nil {
		p.Handshake = &Second{Value: another.Handshake.Value}
	}
	if another.ConnectionIdle != nil {
		p.ConnectionIdle = &Second{Value: another.ConnectionIdle.Value}
	}
	if another.TcpIdle != nil {
		tcpIdle := *another.TcpIdle
		p.TcpIdle = &tcpIdle
	}
	if another.UdpIdle != nil {
		udpIdle := *another.UdpIdle
		p.UdpIdle = &udpIdle
	}
	if another.UplinkOnly != nil {
		p.UplinkOnly = &Second{Value: another.UplinkOnly.Value}
	}
	if another.DownlinkOnly != nil {
		p.DownlinkOnly = &Second{Value: another.DownlinkOnly.Value}
	}
}

func (p *Policy) overrideWith(another *Policy) {
	if another.Timeout != nil {
		p.Timeout.overrideWith(another.Timeout)
	}
	if another.Stats != nil && p.Stats == nil {
		p.Stats = &Policy_Stats{}
		p.Stats = another.Stats
	}
	if another.Buffer != nil {
		p.Buffer = &Policy_Buffer{
			Connection: another.Buffer.Connection,
		}
	}
}

// ToCorePolicy converts this Policy to policy.Session.
func (p *Policy) ToCorePolicy() policy.Session {
	cp := policy.SessionDefault()

	if p.Timeout != nil {
		cp.Timeouts.ConnectionIdle = p.Timeout.ConnectionIdle.Duration()
		if p.Timeout.TcpIdle != nil {
			tcpIdle := time.Second * time.Duration(*p.Timeout.TcpIdle)
			cp.Timeouts.TCPIdle = &tcpIdle
		}
		if p.Timeout.UdpIdle != nil {
			udpIdle := time.Second * time.Duration(*p.Timeout.UdpIdle)
			cp.Timeouts.UDPIdle = &udpIdle
		}
		cp.Timeouts.Handshake = p.Timeout.Handshake.Duration()
		cp.Timeouts.DownlinkOnly = p.Timeout.DownlinkOnly.Duration()
		cp.Timeouts.UplinkOnly = p.Timeout.UplinkOnly.Duration()
	}
	if p.Stats != nil {
		cp.Stats.UserUplink = p.Stats.UserUplink
		cp.Stats.UserDownlink = p.Stats.UserDownlink
	}
	if p.Buffer != nil {
		cp.Buffer.PerConnection = p.Buffer.Connection
	}
	return cp
}

// ToCorePolicy converts this SystemPolicy to policy.System.
func (p *SystemPolicy) ToCorePolicy() policy.System {
	return policy.System{
		Stats: policy.SystemStats{
			InboundUplink:    p.Stats.InboundUplink,
			InboundDownlink:  p.Stats.InboundDownlink,
			OutboundUplink:   p.Stats.OutboundUplink,
			OutboundDownlink: p.Stats.OutboundDownlink,
		},
		OverrideAccessLogDest: p.OverrideAccessLogDest,
	}
}
