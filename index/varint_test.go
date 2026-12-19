package index

import (
	"bytes"
	"errors"
	"math"
	"math/rand/v2"
	"testing"
)

func TestUvarintKnownBytes(t *testing.T) {
	cases := []struct {
		x    uint64
		want []byte
	}{
		{0, []byte{0x00}},
		{1, []byte{0x01}},
		{127, []byte{0x7f}},
		{128, []byte{0x80, 0x01}},
		{300, []byte{0xac, 0x02}},
		{16383, []byte{0xff, 0x7f}},
		{16384, []byte{0x80, 0x80, 0x01}},
		{math.MaxUint32, []byte{0xff, 0xff, 0xff, 0xff, 0x0f}},
		{math.MaxUint64, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}},
	}
	for _, c := range cases {
		got := AppendUvarint(nil, c.x)
		if !bytes.Equal(got, c.want) {
			t.Errorf("AppendUvarint(%d) = % x, want % x", c.x, got, c.want)
		}
		if n := UvarintLen(c.x); n != len(c.want) {
			t.Errorf("UvarintLen(%d) = %d, want %d", c.x, n, len(c.want))
		}
		x, n, err := Uvarint(append(c.want, 0xaa)) // trailing byte must be left alone
		if err != nil || x != c.x || n != len(c.want) {
			t.Errorf("Uvarint(% x) = (%d, %d, %v), want (%d, %d, nil)", c.want, x, n, err, c.x, len(c.want))
		}
	}
}

func TestUvarintRoundTripRandom(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var buf []byte
	var want []uint64
	for i := 0; i < 10000; i++ {
		x := rng.Uint64() >> rng.IntN(64)
		want = append(want, x)
		buf = AppendUvarint(buf, x)
	}
	for i, w := range want {
		x, n, err := Uvarint(buf)
		if err != nil || x != w {
			t.Fatalf("value %d: got (%d, %v), want %d", i, x, err, w)
		}
		buf = buf[n:]
	}
	if len(buf) != 0 {
		t.Fatalf("%d bytes left over", len(buf))
	}
}

func TestUvarintErrors(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want error
	}{
		{"empty", nil, ErrTruncated},
		{"continuation with nothing after", []byte{0x80}, ErrTruncated},
		{"cut mid-value", []byte{0xff, 0xff}, ErrTruncated},
		{"tenth byte too big", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x02}, ErrOverflow},
		{"eleven bytes", bytes.Repeat([]byte{0x80}, 11), ErrOverflow},
	}
	for _, c := range cases {
		if _, _, err := Uvarint(c.in); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
}
