package http3

import (
	"encoding/binary"
	"io"
	"maps"
	"math"
	gonet "net"
	"sync"

	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
)

var (
	_ buf.Writer = (*udpIO)(nil)
	_ buf.Reader = (*udpIO)(nil)
)

type dialFunc func(net.Destination, []byte) (net.Conn, error)

type packet struct {
	mb  buf.MultiBuffer
	err error
}

type udpIO struct {
	dest     net.Destination
	connLock sync.Mutex
	connMap  map[net.Destination]net.Conn
	dial     dialFunc
	packetCh chan *packet
	closed   chan struct{}
}

func newUdpIO(conn net.Conn, dest net.Destination, dial dialFunc) *udpIO {
	c := &udpIO{
		dest:     dest,
		connMap:  make(map[net.Destination]net.Conn),
		dial:     dial,
		packetCh: make(chan *packet, 16),
		closed:   make(chan struct{}),
	}
	c.connMap[dest] = conn
	if conn, ok := conn.(*http3PacketConn); ok {
		go c.readDatagramLoop(conn, dest)
	}
	go c.readCapsuleLoop(conn, dest)
	return c
}

func (c *udpIO) close() {
	close(c.closed)
	c.connLock.Lock()
	conns := maps.Values(c.connMap)
	clear(c.connMap)
	c.connLock.Unlock()
	for conn := range conns {
		conn.Close()
	}
}

func (c *udpIO) readDatagramLoop(conn *http3PacketConn, dest net.Destination) {
loop:
	for {
		b, skipped, err := readDatagram(conn)
		if err != nil {
			c.packetCh <- &packet{mb: nil, err: err}
			break
		}
		select {
		case <-c.closed:
			if !skipped {
				b.Release()
			}
			break loop
		default:
			if skipped {
				continue
			}
			b.Endpoint = &net.Destination{
				Address: dest.Address,
				Port:    dest.Port,
				Network: net.Network_UDP,
			}
			c.packetCh <- &packet{mb: buf.MultiBuffer{b}, err: nil}
		}
	}
	c.connLock.Lock()
	delete(c.connMap, dest)
	c.connLock.Unlock()
}

func (c *udpIO) readCapsuleLoop(conn net.Conn, dest net.Destination) {
loop:
	for {
		b, skipped, err := readCapsule(conn)
		if err != nil {
			c.packetCh <- &packet{mb: nil, err: err}
			break
		}
		select {
		case <-c.closed:
			if !skipped {
				b.Release()
			}
			break loop
		default:
			if skipped {
				continue
			}
			b.Endpoint = &net.Destination{
				Address: dest.Address,
				Port:    dest.Port,
				Network: net.Network_UDP,
			}
			c.packetCh <- &packet{mb: buf.MultiBuffer{b}, err: nil}
		}
	}
	c.connLock.Lock()
	delete(c.connMap, dest)
	c.connLock.Unlock()
}

func readCapsule(conn net.Conn) (*buf.Buffer, bool, error) {
	capsuleType, _, err := readVarint(conn)
	if err != nil {
		return nil, false, err
	}
	capsuleLength, _, err := readVarint(conn)
	if err != nil {
		return nil, false, err
	}
	if capsuleLength > math.MaxInt32 {
		return nil, false, newError("invalid capsule length")
	}
	if capsuleType != 0 {
		_, err = io.CopyN(io.Discard, conn, int64(capsuleLength))
		if err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}
	contextID, contextIDLength, err := readVarint(conn)
	if err != nil {
		return nil, false, err
	}
	payloadLength := int32(capsuleLength) - int32(contextIDLength)
	if payloadLength < 0 {
		return nil, false, newError("invalid payload length")
	}
	if contextID != 0 {
		_, err = io.CopyN(io.Discard, conn, int64(payloadLength))
		if err != nil {
			return nil, true, err
		}
		return nil, true, nil
	}
	b := buf.NewWithSize(payloadLength)
	if _, err = b.ReadFullFrom(conn, payloadLength); err != nil {
		b.Release()
		return nil, false, err
	}
	return b, false, nil
}

func readDatagram(conn *http3PacketConn) (*buf.Buffer, bool, error) {
	b := buf.New()
	b.Resize(0, buf.Size)
	n, err := conn.readDatagram(b.Bytes())
	if err != nil {
		b.Release()
		return nil, false, err
	}
	b.Resize(0, int32(n))
	contextID, _, err := readVarint(b)
	if err != nil {
		b.Release()
		return nil, false, err
	}
	if contextID != 0x00 {
		b.Release()
		return nil, true, nil
	}
	return b, false, nil
}

func (c *udpIO) ReadMultiBuffer() (buf.MultiBuffer, error) {
	select {
	case packet := <-c.packetCh:
		return packet.mb, packet.err
	case <-c.closed:
		for packet := range c.packetCh {
			if packet.mb != nil {
				buf.ReleaseMulti(packet.mb)
			}
		}
		return nil, gonet.ErrClosed
	}
}

func readVarint(reader io.Reader) (uint64, int, error) {
	var b [1]byte
	_, err := io.ReadFull(reader, b[:])
	if err != nil {
		return 0, 0, err
	}
	length := 1 << (b[0] >> 6)
	value := uint64(b[0] & 0x3f)
	for i := 1; i < length; i++ {
		_, err = io.ReadFull(reader, b[:])
		if err != nil {
			return 0, 0, err
		}
		value = value<<8 | uint64(b[0])
	}
	return value, length, nil
}

func varintLen(v uint64) int {
	switch {
	case v < 1<<6:
		return 1
	case v < 1<<14:
		return 2
	case v < 1<<30:
		return 4
	default:
		return 8
	}
}

func composeDatagram(data []byte) *buf.Buffer {
	b := buf.NewWithSize(int32(1 + len(data)))
	b.WriteByte(0x00) // Context ID
	b.Write(data)     // UDP Proxying Payload
	return b
}

func composeCapsule(data []byte) *buf.Buffer {
	capsuleLength := uint64(1 + len(data))
	b := buf.NewWithSize(int32(1 + varintLen(capsuleLength) + 1 + len(data)))
	// Capsule Type
	b.WriteByte(0x00)
	// Capsule Length
	switch varintLen(capsuleLength) {
	case 1:
		b.WriteByte(byte(capsuleLength))
	case 2:
		var v [2]byte
		binary.BigEndian.PutUint16(v[:], uint16(capsuleLength)|0x4000)
		b.Write(v[:])
	case 4:
		var v [4]byte
		binary.BigEndian.PutUint32(v[:], uint32(capsuleLength)|0x80000000)
		b.Write(v[:])
	default:
		var v [8]byte
		binary.BigEndian.PutUint64(v[:], capsuleLength|0xc000000000000000)
		b.Write(v[:])
	}
	// Capsule Value
	b.WriteByte(0x00) // Context ID
	b.Write(data)     // UDP Proxying Payload
	return b
}

func (c *udpIO) WriteMultiBuffer(mb buf.MultiBuffer) error {
	defer buf.ReleaseMulti(mb)
	for _, b := range mb {
		dest := c.dest
		if b.Endpoint != nil {
			dest = *b.Endpoint
		}
		c.connLock.Lock()
		conn, ok := c.connMap[dest]
		c.connLock.Unlock()
		var err error
		if ok {
			if pConn, ok := conn.(*http3PacketConn); ok {
				b := composeDatagram(b.Bytes())
				_, err = pConn.writeDatagram(b.Bytes())
				b.Release()
			} else {
				b := composeCapsule(b.Bytes())
				_, err = conn.Write(b.Bytes())
				b.Release()
			}
			if err != nil {
				return err
			}
		} else {
			conn, err = c.dial(dest, b.Bytes())
			if err != nil {
				continue
			}
			select {
			case <-c.closed:
				conn.Close()
				return gonet.ErrClosed
			default:
				if conn, ok := conn.(*http3PacketConn); ok {
					go c.readDatagramLoop(conn, dest)
				}
				go c.readCapsuleLoop(conn, dest)
			}
			c.connLock.Lock()
			c.connMap[dest] = conn
			c.connLock.Unlock()
		}
	}
	return nil
}
