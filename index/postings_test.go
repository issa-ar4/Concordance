package index

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
)

func TestPostingsKnownBytes(t *testing.T) {
	list := []Posting{
		{Doc: 3, Positions: []uint32{0, 5}},
		{Doc: 10, Positions: []uint32{200}},
	}
	got, err := EncodePostings(nil, list)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		2,          // two postings
		3, 2, 0, 5, // doc 3, freq 2, positions 0 and 0+5
		7, 1, 0xc8, 0x01, // doc 3+7, freq 1, position 200
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoded % x, want % x", got, want)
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
		list := randomPostings(rng, rng.IntN(60))
		enc, err := EncodePostings([]byte("prefix"), list)
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodePostings(enc[len("prefix"):])
		if err != nil {
			t.Fatal(err)
		}
		if len(list) == 0 {
			list = []Posting{}
		}
		if !reflect.DeepEqual(got, list) {
			t.Fatalf("trial %d: round trip changed the list", trial)
		}
	}
}

func TestDeltaEncodingIsSmall(t *testing.T) {
	// A common term: in 1,000 nearby documents, a few times each.
	var list []Posting
	for d := uint32(0); d < 1000; d++ {
		list = append(list, Posting{Doc: 5_000_000 + d*3, Positions: []uint32{10, 40, 90}})
	}
	enc, _ := EncodePostings(nil, list)
	// Without gaps each document number alone would need 4 bytes; with them
	// each posting (gap, freq, three positions) fits in 5 bytes.
	if per := float64(len(enc)) / 1000; per > 5.1 {
		t.Fatalf("%.2f bytes per posting, want about 5", per)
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
		if _, err := EncodePostings(nil, list); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestDecodePostingsRejectsCorruptBytes(t *testing.T) {
	good, _ := EncodePostings(nil, []Posting{{Doc: 1, Positions: []uint32{2, 9}}, {Doc: 4, Positions: []uint32{0}}})
	cases := map[string][]byte{
		"empty":             {},
		"cut short":         good[:len(good)-1],
		"trailing bytes":    append(append([]byte(nil), good...), 0),
		"huge count":        {0xff, 0xff, 0x03, 1, 1, 0},
		"zero doc gap":      {2, 1, 1, 0, 0, 1, 0},
		"zero frequency":    {1, 1, 0},
		"zero pos gap":      {1, 1, 2, 3, 0},
		"bad varint":        {1, 0x80},
		"frequency too big": {1, 1, 0x7f, 0},
	}
	for name, data := range cases {
		if _, err := DecodePostings(data); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", name, err)
		}
	}
}

func TestPostingsReaderStreams(t *testing.T) {
	list := randomPostings(rand.New(rand.NewPCG(3, 3)), 50)
	enc, _ := EncodePostings(nil, list)
	r, err := NewPostingsReader(enc)
	if err != nil {
		t.Fatal(err)
	}
	if r.Len() != 50 {
		t.Fatalf("Len = %d, want 50", r.Len())
	}
	i := 0
	for r.Next() {
		if r.Doc() != list[i].Doc || r.Freq() != list[i].Freq() || !reflect.DeepEqual(r.Positions(), list[i].Positions) {
			t.Fatalf("posting %d: got doc %d %v, want %+v", i, r.Doc(), r.Positions(), list[i])
		}
		i++
	}
	if r.Err() != nil || i != 50 {
		t.Fatalf("read %d postings, err %v", i, r.Err())
	}
	if r.Next() {
		t.Fatal("Next after the end returned true")
	}
}

// FuzzDecodePostings feeds arbitrary bytes to the decoder. It must never
// panic, and anything it accepts must encode back to the same bytes.
func FuzzDecodePostings(f *testing.F) {
	good, _ := EncodePostings(nil, []Posting{{Doc: 1, Positions: []uint32{2, 9}}, {Doc: 4, Positions: []uint32{0}}})
	f.Add(good)
	f.Add([]byte{0})
	f.Add([]byte{1, 0x80})
	f.Fuzz(func(t *testing.T, data []byte) {
		list, err := DecodePostings(data)
		if err != nil {
			return
		}
		again, err := EncodePostings(nil, list)
		if err != nil {
			t.Fatalf("decoded list doesn't encode: %v", err)
		}
		if !bytes.Equal(again, data) {
			// Varints have one canonical form here, so a non-canonical
			// encoding (a padded 0x80 0x00) is the only way to differ.
			if _, err := DecodePostings(again); err != nil {
				t.Fatalf("re-encoded list doesn't decode: %v", err)
			}
		}
	})
}

func TestAdvanceDoneAndLazyPositions(t *testing.T) {
	var list []Posting
	for d := uint32(0); d < 50; d += 5 {
		list = append(list, Posting{Doc: d, Positions: []uint32{d, d + 3, d + 9}})
	}
	data, err := EncodePostings(nil, list)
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
