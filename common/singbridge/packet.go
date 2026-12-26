package singbridge

import (
	"context"
	"io"
	"time"

	singbuf "github.com/sagernet/sing/common/buf"
	"github.com/sagernet/sing/common/bufio"
	"github.com/sagernet/sing/common/metadata"
	"github.com/sagernet/sing/common/network"

	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/task"
	"github.com/exclavenetwork/exclave-core/v5/transport"
)

var _ network.PacketConn = (*packetConnWrapper)(nil)

func NewPacketConnWrapper(link *transport.Link, dest net.Destination) *packetConnWrapper {
	return &packetConnWrapper{
		reader: link.Reader,
		writer: link.Writer,
		dest:   dest,
	}
}

func NewPacketConnWrapperWithTimer(link *transport.Link, dest net.Destination, timer *signal.ActivityTimer) *packetConnWrapper {
	return &packetConnWrapper{
		reader: link.Reader,
		writer: link.Writer,
		dest:   dest,
		timer:  timer,
	}
}

type packetConnWrapper struct {
	reader buf.Reader
	writer buf.Writer
	dest   net.Destination
	cached buf.MultiBuffer
	timer  *signal.ActivityTimer
}

func (c *packetConnWrapper) ReadPacket(buffer *singbuf.Buffer) (metadata.Socksaddr, error) {
	if c.timer != nil {
		defer c.timer.Update()
	}
	if c.cached != nil {
		mb, b := buf.SplitFirst(c.cached)
		if b == nil {
			c.cached = nil
		} else {
			c.cached = mb
			_, err := buffer.Write(b.Bytes())
			if err != nil {
				b.Release()
				return metadata.Socksaddr{}, err
			}
			var destination net.Destination
			if b.Endpoint != nil {
				destination = *b.Endpoint
			} else {
				destination = c.dest
			}
			b.Release()
			return ToSocksAddr(destination), nil
		}
	}
	mb, err := c.reader.ReadMultiBuffer()
	if err != nil {
		return metadata.Socksaddr{}, err
	}
	mb2, b := buf.SplitFirst(mb)
	if b == nil {
		return metadata.Socksaddr{}, io.EOF
	}
	c.cached = mb2
	_, err = buffer.Write(b.Bytes())
	if err != nil {
		b.Release()
		return metadata.Socksaddr{}, err
	}
	var destination net.Destination
	if b.Endpoint != nil {
		destination = *b.Endpoint
	} else {
		destination = c.dest
	}
	b.Release()
	return ToSocksAddr(destination), nil
}

func (c *packetConnWrapper) WritePacket(buffer *singbuf.Buffer, destination metadata.Socksaddr) error {
	if c.timer != nil {
		defer c.timer.Update()
	}
	b := buf.NewWithSize(int32(buffer.Len()))
	common.Must2(b.Write(buffer.Bytes()))
	endpoint := ToDestination(destination, net.Network_UDP)
	b.Endpoint = &endpoint
	return c.writer.WriteMultiBuffer(buf.MultiBuffer{b})
}

func (c *packetConnWrapper) Close() error {
	buf.ReleaseMulti(c.cached)
	common.Interrupt(c.reader)
	common.Interrupt(c.writer)
	return nil
}

func (c *packetConnWrapper) SetDeadline(_ time.Time) error {
	return nil
}

func (c *packetConnWrapper) SetReadDeadline(_ time.Time) error {
	return nil
}

func (c *packetConnWrapper) SetWriteDeadline(_ time.Time) error {
	return nil
}

func (c *packetConnWrapper) LocalAddr() net.Addr {
	return &net.UDPAddr{
		IP:   []byte{0, 0, 0, 0},
		Port: 0,
	}
}

func CopyPacketConn(ctx context.Context, source, destination network.PacketConn) error {
	// return bufio.CopyPacketConn(ctx, source, destination)
	err := task.Run(ctx, func() error {
		return common.Error2(bufio.CopyPacket(destination, source))
	}, func() error {
		return common.Error2(bufio.CopyPacket(source, destination))
	})
	source.Close()
	destination.Close()
	return ReturnError(err)
}
