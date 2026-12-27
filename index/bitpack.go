package index

import (
	"fmt"
	"math/bits"
)

// BlockSize is how many postings share one block. Each block's document
// gaps and frequencies are bit-packed at the width its largest value needs,
// and the skip table records each block's last document and score bounds.
const BlockSize = 128

// bitWidth is how many bits the largest of vals needs; 0 if all are zero.
func bitWidth(vals []uint32) int {
	var or uint32
	for _, v := range vals {
		or |= v
	}
	return bits.Len32(or)
}

// packedLen is how many bytes n values of width bits take.
func packedLen(n, width int) int { return (n*width + 7) / 8 }

// appendPacked appends one width byte, then vals packed at that width,
// lowest bit first. All of vals must fit in width bits.
func appendPacked(buf []byte, vals []uint32) []byte {
	width := bitWidth(vals)
	buf = append(buf, byte(width))
	var acc uint64
	n := 0
	for _, v := range vals {
		acc |= uint64(v) << n
		n += width
		for n >= 8 {
			buf = append(buf, byte(acc))
			acc >>= 8
			n -= 8
		}
	}
	if n > 0 {
		buf = append(buf, byte(acc))
	}
	return buf
}

// unpack reads len(out) values written by appendPacked from the start of
// data and returns how many bytes they took.
func unpack(data []byte, out []uint32) (int, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("%w: missing bit width", ErrCorrupt)
	}
	width := int(data[0])
	if width > 32 {
		return 0, fmt.Errorf("%w: bit width %d", ErrCorrupt, width)
	}
	need := packedLen(len(out), width)
	if need > len(data)-1 {
		return 0, fmt.Errorf("%w: packed block needs %d bytes, has %d", ErrCorrupt, need, len(data)-1)
	}
	src := data[1 : 1+need]
	if width == 0 {
		clear(out)
		return 1, nil
	}
	mask := uint64(1)<<width - 1
	var acc uint64
	have, j := 0, 0
	for i := range out {
		for have < width {
			acc |= uint64(src[j]) << have
			j++
			have += 8
		}
		out[i] = uint32(acc & mask)
		acc >>= width
		have -= width
	}
	// Unused high bits of the last byte must be zero, so every block has
	// exactly one encoding.
	if acc != 0 {
		return 0, fmt.Errorf("%w: stray bits after a packed block", ErrCorrupt)
	}
	return 1 + need, nil
}
