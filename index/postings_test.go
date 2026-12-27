package index

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
)

// known is two postings, docs 3 (positions 0, 5) and 10 (position 200).
var known = []byte{
	2, 1, 3, // two postings in one block, the first is doc 3
	10, 4, 4, // skip entry: last doc 10, 4 bytes of docs, 4 of positions,
	1, 2, 0, // one impact: frequency 2, length 0 (no lengths given)
	3, 0x30, // doc gaps minus one (0, 6) packed at 3 bits: 0b110_000
	1, 0x01, // frequencies minus one (1, 0) packed at 1 bit
	0, 5, 0xc8, 0x01, // positions 0 and 0+5, then 200
}

func TestPostingsKnownBytes(t *testing.T) {
	list := []Posting{
		{Doc: 3, Positions: []uint32{0, 5}},
		{Doc: 10, Positions: []uint32{200}},
	}
	got, err := EncodePostings(nil, list, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, known) {
		t.Fatalf("encoded % x, want % x", got, known)
	}
	back, err := DecodePostings(got)
	if err != nil || !reflect.DeepEqual(back, list) {
		t.Fatalf("decoded (%v, %v), want %v", back, err, list)
	}
}

func randomPostings(rng *rand.Rand, docs int) []Posting {
	var list []Posting
	doc := uint32(0)
	for i := 0; i < docs; i++ {
		doc += 1 + uint32(rng.IntN(1000))
		if i == 0 {
			doc = uint32(rng.IntN(5)) // the first doc may be 0
		}
		var pos []uint32
		p := uint32(rng.IntN(50))
		for j := 0; j <= rng.IntN(8); j++ {
			pos = append(pos, p)
			p += 1 + uint32(rng.IntN(300))
		}
		list = append(list, Posting{Doc: doc, Positions: pos})
	}
	return list
}

func TestPostingsRoundTripRandom(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 7))
	for trial := 0; trial < 200; trial++ {
		// Sizes around and across block boundaries.
		n := rng.IntN(3*BlockSize + 5)
		if trial%10 == 0 {
			n = BlockSize * (1 + trial%3)
		}
		list := randomPostings(rng, n)
		enc, err := EncodePostings([]byte("prefix"), list, func(d uint32) uint32 { return d%97 + 1 })
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodePostings(enc[len("prefix"):])
		if err != nil {
			t.Fatalf("trial %d (%d postings): %v", trial, n, err)
		}
		if len(list) == 0 {
			list = []Posting{}
		}
		if !reflect.DeepEqual(got, list) {
			t.Fatalf("trial %d: round trip changed the list", trial)
		}
	}
}

func TestBlockPackingIsSmall(t *testing.T) {
	// A common term: in 1,000 nearby documents, three times each.
	var list []Posting
	for d := uint32(0); d < 1000; d++ {
		list = append(list, Posting{Doc: 5_000_000 + d*3, Positions: []uint32{10, 40, 90}})
	}
	enc, _ := EncodePostings(nil, list, nil)
	// Varint gaps took a byte for the document and one for the frequency.
	// Packed, the gap of 3 and the frequency of 3 take 2 bits each, so a
	// posting is its three position bytes and a little over half a byte.
	if per := float64(len(enc)) / 1000; per > 3.6 {
		t.Fatalf("%.2f bytes per posting, want about 3.5", per)
	}
}

func TestEncodePostingsRejectsBadLists(t *testing.T) {
	bad := map[string][]Posting{
		"docs out of order": {{Doc: 5, Positions: []uint32{1}}, {Doc: 4, Positions: []uint32{1}}},
		"repeated doc":      {{Doc: 5, Positions: []uint32{1}}, {Doc: 5, Positions: []uint32{2}}},
		"no positions":      {{Doc: 1}},
		"positions repeat":  {{Doc: 1, Positions: []uint32{3, 3}}},
		"positions go down": {{Doc: 1, Positions: []uint32{4, 2}}},
	}
	for name, list := range bad {
		if _, err := EncodePostings(nil, list, nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDecodePostingsRejectsCorruptBytes(t *testing.T) {
	with := func(i int, b byte) []byte {
		out := bytes.Clone(known)
		out[i] = b
		return out
	}
	cases := map[string][]byte{
		"empty":                  {},
		"cut short":              known[:len(known)-1],
		"trailing bytes":         append(bytes.Clone(known), 0),
		"wrong block count":      with(1, 2),
		"huge count":             {0xff, 0xff, 0x03, 1, 1, 0},
		"bad varint":             {1, 0x80},
		"last doc disagrees":     with(3, 11),
		"max freq too low":       with(7, 1),
		"max freq zero":          with(7, 0),
		"bit width over 32":      with(9, 33),
		"stray packed bits":      with(10, 0xf0),
		"zero position gap":      with(14, 0),
		"doc bytes too long":     with(4, 5),
		"no blocks for postings": {2, 0},
		"no impacts":             with(6, 0),
		"first doc past block":   with(2, 11),
	}
	for name, data := range cases {
		if _, err := DecodePostings(data); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", name, err)
		}
	}
}

func TestPostingsReaderStreamsAcrossBlocks(t *testing.T) {
	list := randomPostings(rand.New(rand.NewPCG(3, 3)), 3*BlockSize+17)
	enc, _ := EncodePostings(nil, list, nil)
	r, err := NewPostingsReader(enc)
	if err != nil {
		t.Fatal(err)
	}
	if r.Len() != len(list) {
		t.Fatalf("Len = %d, want %d", r.Len(), len(list))
	}
	i := 0
	for r.Next() {
		// Positions only every third posting, so the reader has to skip
		// the ones it wasn't asked for.
		if r.Doc() != list[i].Doc || r.Freq() != list[i].Freq() {
			t.Fatalf("posting %d: doc %d freq %d, want %+v", i, r.Doc(), r.Freq(), list[i])
		}
		if i%3 == 0 && !reflect.DeepEqual(r.Positions(), list[i].Positions) {
			t.Fatalf("posting %d positions %v, want %v", i, r.Positions(), list[i].Positions)
		}
		i++
	}
	if r.Err() != nil || i != len(list) {
		t.Fatalf("read %d postings, err %v", i, r.Err())
	}
	if r.Next() {
		t.Fatal("Next after the end returned true")
	}
}

func TestAdvanceSkipsBlocksAndMatchesALinearScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 5))
	list := randomPostings(rng, 10*BlockSize+3)
	enc, _ := EncodePostings(nil, list, nil)
	for trial := 0; trial < 50; trial++ {
		r, _ := NewPostingsReader(enc)
		next := 0 // index in list of the first doc not yet passed
		target := uint32(0)
		for {
			target += uint32(rng.IntN(20000))
			for next < len(list) && list[next].Doc < target {
				next++
			}
			ok := r.Advance(target)
			if next == len(list) {
				if ok || !r.Done() || r.Err() != nil {
					t.Fatalf("Advance(%d) past the end: ok %v done %v err %v", target, ok, r.Done(), r.Err())
				}
				break
			}
			if !ok || r.Doc() != list[next].Doc || !reflect.DeepEqual(r.Positions(), list[next].Positions) {
				t.Fatalf("Advance(%d) at doc %d, want %d", target, r.Doc(), list[next].Doc)
			}
			target = r.Doc()
		}
	}
}

func TestBlockMaxReadsTheSkipTableWithoutMoving(t *testing.T) {
	var list []Posting
	for d := uint32(0); d < 3*BlockSize; d++ {
		freq := 1 + int(d/BlockSize) // 1 in block 0, 2 in block 1, 3 in block 2
		pos := make([]uint32, freq)
		for j := range pos {
			pos[j] = uint32(j)
		}
		list = append(list, Posting{Doc: d * 2, Positions: pos})
	}
	length := func(d uint32) uint32 { return 1000 - d } // later docs are shorter
	enc, _ := EncodePostings(nil, list, length)
	r, _ := NewPostingsReader(enc)
	if !r.Next() || r.Doc() != 0 {
		t.Fatal("first doc")
	}
	last, impacts, ok := r.BlockMax(2*BlockSize*2 + 6)
	// Every posting in block 2 has frequency 3, and the last is shortest.
	if !ok || last != (3*BlockSize-1)*2 || !reflect.DeepEqual(impacts, []Impact{{3, length(last)}}) {
		t.Fatalf("BlockMax in block 2 = %d %v %v", last, impacts, ok)
	}
	if r.Doc() != 0 {
		t.Fatalf("BlockMax moved the reader to %d", r.Doc())
	}
	if _, _, ok := r.BlockMax(1 << 30); ok {
		t.Fatal("BlockMax past the end should say so")
	}
	// Asking about an earlier block again still answers for that block.
	if last, _, _ := r.BlockMax(4); last != (BlockSize-1)*2 {
		t.Fatalf("BlockMax(4) after a later target: last %d", last)
	}
}

func TestFrontierKeepsOnlyPostingsThatCouldScoreBest(t *testing.T) {
	got := frontier([]Impact{{1, 50}, {3, 80}, {2, 20}, {3, 90}, {1, 10}, {5, 200}, {2, 20}, {4, 300}})
	// (1,50) loses to (1,10) and (2,20); (3,90) to (3,80); (4,300) to (5,200).
	want := []Impact{{1, 10}, {2, 20}, {3, 80}, {5, 200}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("frontier = %v, want %v", got, want)
	}
	// Encoded and read back through a block, the same impacts come out.
	var list []Posting
	in := []Impact{{1, 50}, {3, 80}, {2, 20}, {3, 90}, {1, 10}, {5, 200}, {2, 20}, {4, 300}}
	lengths := map[uint32]uint32{}
	for i, im := range in {
		pos := make([]uint32, im.Freq)
		for j := range pos {
			pos[j] = uint32(j)
		}
		list = append(list, Posting{Doc: uint32(i), Positions: pos})
		lengths[uint32(i)] = im.Len
	}
	enc, err := EncodePostings(nil, list, func(d uint32) uint32 { return lengths[d] })
	if err != nil {
		t.Fatal(err)
	}
	r, _ := NewPostingsReader(enc)
	if _, impacts, _ := r.BlockMax(0); !reflect.DeepEqual(impacts, want) {
		t.Fatalf("read back %v, want %v", impacts, want)
	}
}

func TestBitPackingRoundTripsEveryWidth(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 9))
	for width := 0; width <= 32; width++ {
		for _, n := range []int{1, 7, BlockSize} {
			vals := make([]uint32, n)
			for i := range vals {
				if width > 0 {
					vals[i] = uint32(rng.Uint64() & (1<<width - 1))
				}
			}
			if width > 0 {
				vals[0] = uint32(1<<width - 1) // force the full width
			}
			enc := appendPacked(nil, vals)
			if len(enc) != 1+packedLen(n, width) || int(enc[0]) != width {
				t.Fatalf("width %d n %d: %d bytes, width byte %d", width, n, len(enc), enc[0])
			}
			got := make([]uint32, n)
			used, err := unpack(append(enc, 0xaa), got)
			if err != nil || used != len(enc) || !reflect.DeepEqual(got, vals) {
				t.Fatalf("width %d n %d: used %d err %v", width, n, used, err)
			}
		}
	}
}

// FuzzDecodePostings feeds arbitrary bytes to the decoder. It must never
// panic, and anything it accepts must encode back to something that decodes
// to the same list.
func FuzzDecodePostings(f *testing.F) {
	f.Add(known)
	f.Add([]byte{0, 0})
	f.Add([]byte{1, 0x80})
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := DecodePostings(data)
		if err != nil {
			return
		}
		again, err := EncodePostings(nil, list, nil)
		if err != nil {
			t.Fatalf("decoded list doesn't encode: %v", err)
		}
		back, err := DecodePostings(again)
		if err != nil || !reflect.DeepEqual(back, list) {
			t.Fatalf("re-encoded list decodes to (%v, %v)", back, err)
		}
	})
}

func TestAdvanceDoneAndLazyPositions(t *testing.T) {
	var list []Posting
	for d := uint32(0); d < 50; d += 5 {
		list = append(list, Posting{Doc: d, Positions: []uint32{d, d + 3, d + 9}})
	}
	data, err := EncodePostings(nil, list, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewPostingsReader(data)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Advance(12) || r.Doc() != 15 || r.Freq() != 3 {
		t.Fatalf("Advance(12) at doc %d freq %d", r.Doc(), r.Freq())
	}
	if !r.Advance(15) || r.Doc() != 15 {
		t.Fatal("Advance to the current document moved the reader")
	}
	if got := r.Positions(); len(got) != 3 || got[0] != 15 || got[2] != 24 {
		t.Fatalf("positions %v", got)
	}
	if !r.Advance(40) || r.Doc() != 40 || r.Done() {
		t.Fatal("Advance(40)")
	}
	if r.Advance(46) || !r.Done() || r.Err() != nil {
		t.Fatal("advancing past the end should leave the reader done without an error")
	}
}
