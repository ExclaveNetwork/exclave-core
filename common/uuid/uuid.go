package uuid

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"

	"github.com/exclavenetwork/exclave-core/v5/common"
	"github.com/exclavenetwork/exclave-core/v5/common/errors"
)

var byteGroups = []int{8, 4, 4, 4, 12}

type UUID [16]byte

// String returns the string representation of this UUID.
func (u *UUID) String() string {
	bytes := u.Bytes()
	result := hex.EncodeToString(bytes[0 : byteGroups[0]/2])
	start := byteGroups[0] / 2
	for i := 1; i < len(byteGroups); i++ {
		nBytes := byteGroups[i] / 2
		result += "-"
		result += hex.EncodeToString(bytes[start : start+nBytes])
		start += nBytes
	}
	return result
}

// Bytes returns the bytes representation of this UUID.
func (u *UUID) Bytes() []byte {
	return u[:]
}

// Equals returns true if this UUID equals another UUID by value.
func (u *UUID) Equals(another *UUID) bool {
	if u == nil && another == nil {
		return true
	}
	if u == nil || another == nil {
		return false
	}
	return bytes.Equal(u.Bytes(), another.Bytes())
}

// New creates a UUID with random value.
func New() UUID {
	var uuid UUID
	common.Must2(rand.Read(uuid.Bytes()))
	uuid[6] = (uuid[6] & 0x0f) | 0x40
	uuid[8] = (uuid[8] & 0x3f) | 0x80
	return uuid
}

// ParseBytes converts a UUID in byte form to object.
func ParseBytes(b []byte) (UUID, error) {
	var uuid UUID
	if len(b) != 16 {
		return uuid, errors.New("invalid UUID: ", b)
	}
	copy(uuid[:], b)
	return uuid, nil
}

// Deprecated: Do not use. There are many bugs but can't be fixed because of backward compatibility.
// ParseString converts a UUID in string form to object.
func ParseString(str string) (UUID, error) {
	var uuid UUID

	text := []byte(str)
	if len(text) < 32 {
		return uuid, errors.New("invalid UUID: ", str)
	}

	b := uuid.Bytes()

	for _, byteGroup := range byteGroups {
		if text[0] == '-' {
			text = text[1:]
		}

		if len(text) < byteGroup {
			return uuid, errors.New("invalid UUID: ", str)
		}

		if _, err := hex.Decode(b[:byteGroup/2], text[:byteGroup]); err != nil {
			return uuid, err
		}

		text = text[byteGroup:]
		b = b[byteGroup/2:]
	}

	return uuid, nil
}

func ParseHexOrHexDashString(str string) (UUID, error) {
	b := []byte(str)
	if len(b) == 36 {
		return ParseHexDashString(str)
	}
	if len(b) == 32 {
		return ParseHexString(str)
	}
	var dst UUID
	return dst, errors.New("invalid UUID: ", str)
}

func ParseHexString(str string) (UUID, error) {
	var dst UUID
	b := []byte(str)
	if len(b) != 32 {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[:], b); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	return dst, nil
}

func ParseHexDashString(str string) (UUID, error) {
	var dst UUID
	b := []byte(str)
	if len(b) != 36 || b[8] != '-' || b[13] != '-' || b[18] != '-' || b[23] != '-' {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[0:4], b[0:8]); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[4:6], b[9:13]); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[6:8], b[14:18]); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[8:10], b[19:23]); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	if _, err := hex.Decode(dst[10:16], b[24:36]); err != nil {
		return dst, errors.New("invalid UUID: ", str)
	}
	return dst, nil
}
