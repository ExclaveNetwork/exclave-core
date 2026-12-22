package kcp_test

import (
	"io"
	"testing"
	"time"

	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	. "github.com/exclavenetwork/exclave-core/v5/transport/internet/kcp"
)

type NoOpCloser int

func (NoOpCloser) Close() error {
	return nil
}

func TestConnectionReadTimeout(t *testing.T) {
	conn := NewConnection(ConnMetadata{Conversation: 1}, &KCPPacketWriter{
		Writer: buf.DiscardBytes,
	}, NoOpCloser(0), &Config{})
	conn.SetReadDeadline(time.Now().Add(time.Second))

	b := make([]byte, 1024)
	nBytes, err := conn.Read(b)
	if nBytes != 0 || err == nil {
		t.Error("unexpected read: ", nBytes, err)
	}

	conn.Terminate()
}

func TestConnectionEmptySegment(t *testing.T) {
	conn := NewConnection(ConnMetadata{Conversation: 1}, &KCPPacketWriter{
		Writer: buf.DiscardBytes,
	}, NoOpCloser(0), &Config{})
	defer conn.Terminate()

	var segments []Segment
	for i, payload := range []string{"abc", "", "d"} {
		seg := &DataSegment{Conv: 1, Number: uint32(i)}
		seg.Data().WriteString(payload)
		segments = append(segments, seg)
	}
	conn.Input(segments)

	mb, err := conn.ReadMultiBuffer()
	if err != nil {
		t.Fatal(err)
	}
	if s := buf.Compact(mb).String(); s != "abcd" {
		t.Error("unexpected payload: ", s)
	}
}

func TestConnectionInterface(t *testing.T) {
	_ = io.Writer(new(Connection))
	_ = io.Reader(new(Connection))
	_ = buf.Reader(new(Connection))
	_ = buf.Writer(new(Connection))
}
