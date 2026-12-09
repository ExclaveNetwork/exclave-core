package http3

import (
	"encoding/binary"
	"io"
	"math"
	gonet "net"
	"sync"

	"github.com/exclavenetwork/exclave-core/v5/common/buf"
	"github.com/exclavenetwork/exclave-core/v5/common/net"
)

var (
	_ buf.Writer = (*udpReaderWriter)(nil)
	_ buf.Reader = (*udpReaderWriter)(nil)
)

type dialFunc func(net.Destination, []byte) (net.Conn, error)

type packet struct {
	mb  buf.MultiBuffer
	err error
}

type udpReaderWriter struct {
	dest     net.Destination
	connLock sync.Mutex
	connMap  map[net.Destination]net.Conn
	dial     dialFunc
	packetCh chan *packet
	closed   chan struct{}
}

func newUDPReaderWriter(conn net.Conn, dest net.Destination, dial dialFunc) *udpReaderWriter {
	rw := &udpReaderWriter{
		dest:     dest,
		connMap:  make(map[net.Destination]net.Conn),
		dial:     dial,
		packetCh: make(chan *packet, 16),
		closed:   make(chan struct{}),
	}
	rw.connMap[dest] = conn
	go rw.readLoop(conn, dest)
	return rw
}

func (rw *udpReaderWriter) close() {
	close(rw.closed)
	rw.connLock.Lock()
	for dest, conn := range rw.connMap {
		delete(rw.connMap, dest)
		conn.Close()
	}
	rw.connLock.Unlock()
}

func (r *udpReaderWriter) readLoop(conn net.Conn, dest net.Destination) {
	var readFunc func(net.Conn) (*buf.Buffer, bool, error)
	if _, ok := conn.(*http3PacketConn); ok {
		readFunc = readDatagram
	} else {
		readFunc = readCapsule
	}
loop:
	for {
		b, skipped, err := readFunc(conn)
		if err != nil {
			r.packetCh <- &packet{mb: nil, err: err}
			break
		}
		select {
		case <-r.closed:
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
			r.packetCh <- &packet{mb: buf.MultiBuffer{b}, err: nil}
		}
	}
	r.connLock.Lock()
	delete(r.connMap, dest)
	r.connLock.Unlock()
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

func readDatagram(conn net.Conn) (*buf.Buffer, bool, error) {
	b := buf.New()
	b.Resize(0, buf.Size)
	n, err := conn.Read(b.Bytes())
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

func (r *udpReaderWriter) ReadMultiBuffer() (buf.MultiBuffer, error) {
	select {
	case packet := <-r.packetCh:
		return packet.mb, packet.err
	case <-r.closed:
		for packet := range r.packetCh {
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
	datagram := buf.NewWithSize(int32(1 + len(data)))
	datagram.WriteByte(0x00) // Context ID
	datagram.Write(data)     // UDP Proxying Payload
	return datagram
}

func composeCapsule(data []byte) *buf.Buffer {
	capsuleLength := uint64(1 + len(data))
	capsule := buf.NewWithSize(int32(1 + varintLen(capsuleLength) + 1 + len(data)))
	// Capsule Type
	capsule.WriteByte(0x00)
	// Capsule Length
	switch varintLen(capsuleLength) {
	case 1:
		capsule.WriteByte(byte(capsuleLength))
	case 2:
		var v [2]byte
		binary.BigEndian.PutUint16(v[:], uint16(capsuleLength)|0x4000)
		capsule.Write(v[:])
	case 4:
		var v [4]byte
		binary.BigEndian.PutUint32(v[:], uint32(capsuleLength)|0x80000000)
		capsule.Write(v[:])
	default:
		var v [8]byte
		binary.BigEndian.PutUint64(v[:], capsuleLength|0xc000000000000000)
		capsule.Write(v[:])
	}
	// Capsule Value
	capsule.WriteByte(0x00) // Context ID
	capsule.Write(data)     // UDP Proxying Payload
	return capsule
}

func (w *udpReaderWriter) WriteMultiBuffer(mb buf.MultiBuffer) error {
	defer buf.ReleaseMulti(mb)
	for _, b := range mb {
		dest := w.dest
		if b.Endpoint != nil {
			dest = *b.Endpoint
		}
		w.connLock.Lock()
		conn, ok := w.connMap[dest]
		w.connLock.Unlock()
		var err error
		if ok {
			if _, ok := conn.(*http3PacketConn); ok {
				datagram := composeDatagram(b.Bytes())
				_, err = conn.Write(datagram.Bytes())
				datagram.Release()
			} else {
				capsule := composeCapsule(b.Bytes())
				_, err = conn.Write(capsule.Bytes())
				capsule.Release()
			}
			if err != nil {
				return err
			}
		} else {
			conn, err = w.dial(dest, b.Bytes())
			if err != nil {
				continue
			}
			select {
			case <-w.closed:
				conn.Close()
				return gonet.ErrClosed
			default:
				go w.readLoop(conn, dest)
			}
			w.connLock.Lock()
			w.connMap[dest] = conn
			w.connLock.Unlock()
		}
	}
	return nil
}
