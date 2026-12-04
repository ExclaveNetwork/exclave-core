package tlsfragment

import (
	"bytes"
	"context"
	"encoding/binary"
	"math/rand"
	"net"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/publicsuffix"
)

var (
	_ setNoDelay   = (*net.TCPConn)(nil)
	_ syscall.Conn = (*net.TCPConn)(nil)
	_ syscall.Conn = (*tcpConn)(nil)
)

func NewTLSFragmentConn(ctx context.Context, conn net.Conn, splitRecord, splitPacket bool) net.Conn {
	fragmentConn := &tlsFragmentConn{
		Conn:        conn,
		ctx:         ctx,
		splitRecord: splitRecord,
		splitPacket: splitPacket,
	}
	if iface, ok := conn.(setNoDelay); ok {
		fragmentConn.setNoDelay = iface.SetNoDelay
	}
	if iface, ok := conn.(syscall.Conn); ok {
		fragmentConn.tcpConn = &tcpConn{Conn: conn, syscallConn: iface.SyscallConn}
	}
	return fragmentConn
}

type setNoDelay interface {
	SetNoDelay(noDelay bool) error
}

type tcpConn struct {
	net.Conn
	syscallConn func() (syscall.RawConn, error)
}

func (c *tcpConn) SyscallConn() (syscall.RawConn, error) {
	return c.syscallConn()
}

type tlsFragmentConn struct {
	net.Conn
	tcpConn                 *tcpConn
	setNoDelay              func(noDelay bool) error
	syscallConn             func() (syscall.RawConn, error)
	ctx                     context.Context
	splitPacket             bool
	splitRecord             bool
	firstClientHelloWritten bool
	dummyCCSWritten         bool
	handshakeFinished       bool
}

func (c *tlsFragmentConn) Write(b []byte) (int, error) {
	if c.handshakeFinished || len(b) == 0 {
		return c.Conn.Write(b)
	}
	var prefixLen int
	if !c.firstClientHelloWritten {
		serverName := indexTLSServerName(b)
		if serverName == nil {
			c.handshakeFinished = true
			return c.Conn.Write(b)
		}
		c.firstClientHelloWritten = true
		err := c.writeClientHello(b, 0, serverName)
		if err != nil {
			return 0, err
		}
		return len(b), nil
	}
	if !c.dummyCCSWritten && isDummyChangeCipherSpec(b) {
		c.dummyCCSWritten = true
		if len(b) == dummyCCSRecordLen {
			return c.Conn.Write(b)
		}
		prefixLen = dummyCCSRecordLen
	}
	c.handshakeFinished = true
	serverName := indexTLSServerName(b[prefixLen:])
	if serverName == nil {
		return c.Conn.Write(b)
	}
	err := c.writeClientHello(b, prefixLen, serverName)
	if err != nil {
		return 0, err
	}
	return len(b), nil
}

func (c *tlsFragmentConn) writeClientHello(b []byte, prefixLen int, serverName *serverName) error {
	if c.splitPacket && c.setNoDelay != nil {
		c.setNoDelay(true)
	}
	hello := b[prefixLen:]
	recordLen := recordLayerHeaderLen + int(binary.BigEndian.Uint16(hello[3:5]))
	record := hello[:recordLen]
	trailing := hello[recordLen:]
	splits := strings.Split(serverName.serverName, ".")
	currentIndex := serverName.index
	if publicSuffix := publicsuffix.List.PublicSuffix(serverName.serverName); publicSuffix != "" {
		splits = splits[:len(splits)-strings.Count(serverName.serverName, ".")]
	}
	if len(splits) > 1 && splits[0] == "..." {
		currentIndex += len(splits[0]) + 1
		splits = splits[1:]
	}
	var splitIndexes []int
	for i, split := range splits {
		splitAt := rand.Intn(len(split))
		splitIndexes = append(splitIndexes, currentIndex+splitAt)
		currentIndex += len(split)
		if i != len(splits)-1 {
			currentIndex++
		}
	}
	var buffer bytes.Buffer
	if c.splitRecord && !c.splitPacket && prefixLen > 0 {
		buffer.Write(b[:prefixLen])
	}
	for i := 0; i <= len(splitIndexes); i++ {
		var payload []byte
		if c.splitRecord {
			if c.splitPacket {
				buffer.Reset()
				if i == 0 && prefixLen > 0 {
					buffer.Write(b[:prefixLen])
				}
			}
			var fragment []byte
			if i == 0 {
				fragment = record[recordLayerHeaderLen:splitIndexes[i]]
			} else if i == len(splitIndexes) {
				fragment = record[splitIndexes[i-1]:]
			} else {
				fragment = record[splitIndexes[i-1]:splitIndexes[i]]
			}
			buffer.Write(record[:3])
			binary.Write(&buffer, binary.BigEndian, uint16(len(fragment)))
			buffer.Write(fragment)
			if i == len(splitIndexes) && len(trailing) > 0 {
				buffer.Write(trailing)
			}
			if c.splitPacket {
				payload = buffer.Bytes()
			}
		} else {
			if i == 0 {
				payload = b[:prefixLen+splitIndexes[i]]
			} else if i == len(splitIndexes) {
				payload = b[prefixLen+splitIndexes[i-1]:]
			} else {
				payload = record[splitIndexes[i-1]:splitIndexes[i]]
			}
		}
		if c.splitPacket {
			if c.tcpConn != nil && i != len(splitIndexes) {
				err := writeAndWaitAck(c.ctx, c.tcpConn, payload, time.Millisecond*time.Duration(20+rand.Intn(20)))
				if err != nil {
					return err
				}
			} else {
				_, err := c.Conn.Write(payload)
				if err != nil {
					return err
				}
				if i != len(splitIndexes) {
					select {
					case <-c.ctx.Done():
						return c.ctx.Err()
					case <-time.After(time.Millisecond * time.Duration(20+rand.Intn(20))):
					}
				}
			}
		}
	}
	if c.splitRecord && !c.splitPacket {
		_, err := c.Conn.Write(buffer.Bytes())
		if err != nil {
			return err
		}
	}
	if c.setNoDelay != nil {
		c.setNoDelay(false)
	}
	return nil
}

const (
	recordLayerHeaderLen    int    = 5
	handshakeHeaderLen      int    = 6
	randomDataLen           int    = 32
	sessionIDHeaderLen      int    = 1
	cipherSuiteHeaderLen    int    = 2
	compressMethodHeaderLen int    = 1
	extensionsHeaderLen     int    = 2
	extensionHeaderLen      int    = 4
	sniExtensionHeaderLen   int    = 5
	dummyCCSRecordLen       int    = 6
	changeCipherSpecType    uint8  = 20
	contentType             uint8  = 22
	handshakeType           uint8  = 1
	sniExtensionType        uint16 = 0
	sniNameDNSHostnameType  uint8  = 0
	tlsVersionBitmask       uint16 = 0xFFFC
	tls13                   uint16 = 0x0304
)

type serverName struct {
	index      int
	length     int
	serverName string
}

func indexTLSServerName(payload []byte) *serverName {
	if len(payload) < recordLayerHeaderLen || payload[0] != contentType {
		return nil
	}
	segmentLen := binary.BigEndian.Uint16(payload[3:5])
	if len(payload) < recordLayerHeaderLen+int(segmentLen) {
		return nil
	}
	serverName := indexTLSServerNameFromHandshake(payload[recordLayerHeaderLen : recordLayerHeaderLen+int(segmentLen)])
	if serverName == nil {
		return nil
	}
	serverName.index += recordLayerHeaderLen
	return serverName
}

func indexTLSServerNameFromHandshake(handshake []byte) *serverName {
	if len(handshake) < handshakeHeaderLen+randomDataLen+sessionIDHeaderLen {
		return nil
	}
	if handshake[0] != handshakeType {
		return nil
	}
	handshakeLen := uint32(handshake[1])<<16 | uint32(handshake[2])<<8 | uint32(handshake[3])
	if len(handshake[4:]) != int(handshakeLen) {
		return nil
	}
	tlsVersion := uint16(handshake[4])<<8 | uint16(handshake[5])
	if tlsVersion&tlsVersionBitmask != 0x0300 && tlsVersion != tls13 {
		return nil
	}
	sessionIDLen := handshake[38]
	currentIndex := handshakeHeaderLen + randomDataLen + sessionIDHeaderLen + int(sessionIDLen)
	if len(handshake) < currentIndex {
		return nil
	}
	cipherSuites := handshake[currentIndex:]
	if len(cipherSuites) < cipherSuiteHeaderLen {
		return nil
	}
	csLen := uint16(cipherSuites[0])<<8 | uint16(cipherSuites[1])
	if len(cipherSuites) < cipherSuiteHeaderLen+int(csLen)+compressMethodHeaderLen {
		return nil
	}
	compressMethodLen := uint16(cipherSuites[cipherSuiteHeaderLen+int(csLen)])
	currentIndex += cipherSuiteHeaderLen + int(csLen) + compressMethodHeaderLen + int(compressMethodLen)
	if len(handshake) < currentIndex {
		return nil
	}
	serverName := indexTLSServerNameFromExtensions(handshake[currentIndex:])
	if serverName == nil {
		return nil
	}
	serverName.index += currentIndex
	return serverName
}

func indexTLSServerNameFromExtensions(exs []byte) *serverName {
	if len(exs) == 0 {
		return nil
	}
	if len(exs) < extensionsHeaderLen {
		return nil
	}
	exsLen := uint16(exs[0])<<8 | uint16(exs[1])
	exs = exs[extensionsHeaderLen:]
	if len(exs) < int(exsLen) {
		return nil
	}
	for currentIndex := extensionsHeaderLen; len(exs) > 0; {
		if len(exs) < extensionHeaderLen {
			return nil
		}
		exType := uint16(exs[0])<<8 | uint16(exs[1])
		exLen := uint16(exs[2])<<8 | uint16(exs[3])
		if len(exs) < extensionHeaderLen+int(exLen) {
			return nil
		}
		sex := exs[extensionHeaderLen : extensionHeaderLen+int(exLen)]

		switch exType {
		case sniExtensionType:
			if len(sex) < sniExtensionHeaderLen {
				return nil
			}
			sniType := sex[2]
			if sniType != sniNameDNSHostnameType {
				return nil
			}
			sniLen := uint16(sex[3])<<8 | uint16(sex[4])
			sex = sex[sniExtensionHeaderLen:]

			return &serverName{
				index:      currentIndex + extensionHeaderLen + sniExtensionHeaderLen,
				length:     int(sniLen),
				serverName: string(sex),
			}
		}
		exs = exs[4+exLen:]
		currentIndex += 4 + int(exLen)
	}
	return nil
}

func isDummyChangeCipherSpec(payload []byte) bool {
	if len(payload) < dummyCCSRecordLen || payload[0] != changeCipherSpecType {
		return false
	}
	tlsVersion := binary.BigEndian.Uint16(payload[1:3])
	if tlsVersion&tlsVersionBitmask != 0x0300 && tlsVersion != tls13 {
		return false
	}
	return payload[3] == 0x00 && payload[4] == 0x01 && payload[5] == 0x01
}
