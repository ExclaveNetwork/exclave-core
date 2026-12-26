package singbridge

import (
	"context"
	"io"
	"time"

	"github.com/sagernet/sing/common/bufio"

	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
	"github.com/exclavenetwork/exclave-core/v5/common/signal"
	"github.com/exclavenetwork/exclave-core/v5/common/task"
	"github.com/exclavenetwork/exclave-core/v5/transport"
)

var _ net.Conn = (*pipeConnWrapper)(nil)

type pipeConnWrapper struct {
	reader io.Reader
	writer buf.Writer
	timer  *signal.ActivityTimer
}

func NewPipeConnWrapper(link *transport.Link) *pipeConnWrapper {
	conn := &pipeConnWrapper{
		writer: link.Writer,
	}
	if ir, ok := link.Reader.(io.Reader); ok {
		conn.reader = ir
	} else {
		conn.reader = &buf.BufferedReader{Reader: link.Reader}
	}
	return conn
}

func NewPipeConnWrapperWithTimer(link *transport.Link, timer *signal.ActivityTimer) *pipeConnWrapper {
	conn := &pipeConnWrapper{
		writer: link.Writer,
		timer:  timer,
	}
	if ir, ok := link.Reader.(io.Reader); ok {
		conn.reader = ir
	} else {
		conn.reader = &buf.BufferedReader{Reader: link.Reader}
	}
	return conn
}

func (c *pipeConnWrapper) Close() error {
	common.Interrupt(c.reader)
	common.Interrupt(c.writer)
	return nil
}

func (c *pipeConnWrapper) Read(b []byte) (int, error) {
	if c.timer != nil {
		defer c.timer.Update()
	}
	return c.reader.Read(b)
}

func (c *pipeConnWrapper) Write(p []byte) (int, error) {
	if c.timer != nil {
		defer c.timer.Update()
	}
	b := buf.NewWithSize(int32(len(p)))
	common.Must2(b.Write(p))
	mb := buf.MultiBuffer{b}
	err := c.writer.WriteMultiBuffer(mb)
	if err != nil {
		buf.ReleaseMulti(mb)
		return 0, err
	}
	return len(p), nil
}

func (c *pipeConnWrapper) SetDeadline(_ time.Time) error {
	return nil
}

func (c *pipeConnWrapper) SetReadDeadline(_ time.Time) error {
	return nil
}

func (c *pipeConnWrapper) SetWriteDeadline(_ time.Time) error {
	return nil
}

func (c *pipeConnWrapper) LocalAddr() net.Addr {
	return &net.TCPAddr{
		IP:   []byte{0, 0, 0, 0},
		Port: 0,
	}
}

func (c *pipeConnWrapper) RemoteAddr() net.Addr {
	return &net.TCPAddr{
		IP:   []byte{0, 0, 0, 0},
		Port: 0,
	}
}

func CopyConn(ctx context.Context, source, destination net.Conn) error {
	// return bufio.CopyConn(ctx, source, destination)
	err := task.Run(ctx, func() error {
		return common.Error2(bufio.Copy(destination, source))
	}, func() error {
		return common.Error2(bufio.Copy(source, destination))
	})
	source.Close()
	destination.Close()
	return ReturnError(err)
}
