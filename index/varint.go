package index

import "errors"

// Errors from decoding a varint.
var (
	ErrTruncated = errors.New("index: varint runs past the end of the data")
	ErrOverflow  = errors.New("index: varint is longer than 64 bits")
)

// MaxVarintLen is the most bytes a 64-bit value takes.
const MaxVarintLen = 10

// AppendUvarint appends x to buf in the LEB128 format and returns the longer
// slice. Each byte carries seven bits of x, lowest first; the top bit is set
// on every byte but the last. Small numbers, which delta encoding makes
// common, take one byte: 0 to 127 in one, up to 16,383 in two.
func AppendUvarint(buf []byte, x uint64) []byte {
	for x >= 0x80 {
		buf = append(buf, byte(x)|0x80)
		x >>= 7
	}
	return append(buf, byte(x))
}

// Uvarint decodes the value at the start of buf and returns it with the
// number of bytes it used.
func Uvarint(buf []byte) (uint64, int, error) {
	var x uint64
	for i := 0; i < MaxVarintLen; i++ {
		if i == len(buf) {
			return 0, 0, ErrTruncated
		}
		b := buf[i]
		if i == MaxVarintLen-1 && b > 1 {
			// The tenth byte holds only bit 63, so anything above 1 means
			// the value doesn't fit in 64 bits.
			return 0, 0, ErrOverflow
		}
		x |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return x, i + 1, nil
		}
	}
	return 0, 0, ErrOverflow
}

// UvarintLen is how many bytes AppendUvarint uses for x.
func UvarintLen(x uint64) int {
	n := 1
	for x >= 0x80 {
		x >>= 7
		n++
	}
	return n
}
