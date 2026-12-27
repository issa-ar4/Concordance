package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/ingest"
)

func sampleIndex(t *testing.T) *Index {
	t.Helper()
	b := NewBuilder(analysis.Analyzer{})
	docs := []struct {
		id         uint64
		title, url string
		text       string
	}{
		{12, "Cat", "https://en.wikipedia.org/wiki/Cat", "The cat sat on the mat. Cats purr."},
		{7, "Mouse", "https://en.wikipedia.org/wiki/Mouse", "Cats chase mice; the mouse ran."},
		{40, "Dog", "https://en.wikipedia.org/wiki/Dog", "A dog and a cat, and another cat."},
		{3, "", "", "the of and"}, // only stopwords, no stored fields
	}
	for _, d := range docs {
		if _, err := b.AddDocument(d.id, d.title, d.url, d.text); err != nil {
			t.Fatal(err)
		}
	}
	x, err := b.Build()
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// sameIndex checks that two indexes answer every question the same way.
func sameIndex(t *testing.T, got, want *Index) {
	t.Helper()
	if got.Docs() != want.Docs() || got.Dictionary().Len() != want.Dictionary().Len() {
		t.Fatalf("got %d docs and %d terms, want %d and %d",
			got.Docs(), got.Dictionary().Len(), want.Docs(), want.Dictionary().Len())
	}
	for i := 0; i < want.Dictionary().Len(); i++ {
		term, info := want.Dictionary().Term(i)
		gotTerm, gotInfo := got.Dictionary().Term(i)
		if gotTerm != term || gotInfo != info {
			t.Fatalf("term %d: got %q %+v, want %q %+v", i, gotTerm, gotInfo, term, info)
		}
		if !reflect.DeepEqual(postingsOf(t, got, term), postingsOf(t, want, term)) {
			t.Fatalf("postings of %q differ", term)
		}
	}
	for d := uint32(0); int(d) < want.Docs(); d++ {
		if got.ID(d) != want.ID(d) || got.Length(d) != want.Length(d) || got.Stored(d) != want.Stored(d) {
			t.Fatalf("doc %d: got %d %d %+v, want %d %d %+v", d,
				got.ID(d), got.Length(d), got.Stored(d), want.ID(d), want.Length(d), want.Stored(d))
		}
	}
	if got.AverageLength() != want.AverageLength() {
		t.Fatalf("average length %v, want %v", got.AverageLength(), want.AverageLength())
	}
}

func TestSegmentRoundTrip(t *testing.T) {
	want := sampleIndex(t)
	path := filepath.Join(t.TempDir(), "seg-0001.cncd")
	if err := WriteSegment(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := ReadSegment(path)
	if err != nil {
		t.Fatal(err)
	}
	sameIndex(t, got, want)
	if s := got.Stored(0); s.Title != "Cat" || s.URL != "https://en.wikipedia.org/wiki/Cat" {
		t.Fatalf("stored fields of doc 0: %+v", s)
	}
	// The title is indexed, so "dog" finds document 2 by its name too.
	if p := postingsOf(t, got, "dog"); len(p) != 1 || p[0].Doc != 2 || p[0].Freq() != 2 {
		t.Fatalf("dog postings: %v", p)
	}
}

func TestEmptySegmentRoundTrip(t *testing.T) {
	want, _ := NewBuilder(analysis.Analyzer{}).Build()
	got, err := DecodeSegment(EncodeSegment(want))
	if err != nil {
		t.Fatal(err)
	}
	sameIndex(t, got, want)
}

func TestSegmentFromCleanedArticle(t *testing.T) {
	raw, err := os.ReadFile("../ingest/testdata/article.wiki")
	if err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(analysis.Analyzer{})
	if _, err := b.AddDocument(1, "April", "https://en.wikipedia.org/wiki/April", ingest.Clean(string(raw))); err != nil {
		t.Fatal(err)
	}
	for i := 2; i < 200; i++ {
		text := fmt.Sprintf("Article %d mentions April and the month number %d.", i, i%12)
		if _, err := b.AddDocument(uint64(i*10), fmt.Sprintf("Page %d", i), "", text); err != nil {
			t.Fatal(err)
		}
	}
	want, _ := b.Build()
	got, err := DecodeSegment(EncodeSegment(want))
	if err != nil {
		t.Fatal(err)
	}
	sameIndex(t, got, want)
}

func TestFrontCodingSavesSpace(t *testing.T) {
	b := NewBuilder(analysis.Analyzer{NoStem: true})
	for i, w := range []string{"computation", "compute", "computer", "computers", "computing", "computed"} {
		if _, err := b.Add(uint64(i), w); err != nil {
			t.Fatal(err)
		}
	}
	x, _ := b.Build()
	data := EncodeSegment(x)
	f := readFooter(t, data)
	raw := 0
	for i := 0; i < x.Dictionary().Len(); i++ {
		term, _ := x.Dictionary().Term(i)
		raw += len(term)
	}
	// Six terms, 51 bytes of text; sharing "comput" leaves about 20.
	if f.TermsLen >= uint64(raw) {
		t.Fatalf("term section is %d bytes, more than the %d bytes of raw terms", f.TermsLen, raw)
	}
}

func readFooter(t *testing.T, data []byte) segmentFooter {
	t.Helper()
	var f segmentFooter
	at := len(data) - trailer
	if _, err := binary.Decode(data[at:at+footerSize], binary.LittleEndian, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSegmentHeaderBytes(t *testing.T) {
	data := EncodeSegment(sampleIndex(t))
	want := append([]byte("CNCDSEG\x00"), 3, 0, 0, 0)
	if !bytes.Equal(data[:headerSize], want) {
		t.Fatalf("header % x, want % x", data[:headerSize], want)
	}
	if !bytes.HasSuffix(data, []byte("CNCDSEG\x00")) {
		t.Fatal("file doesn't end with the magic")
	}
}

func TestEverySingleByteFlipIsCaught(t *testing.T) {
	data := EncodeSegment(sampleIndex(t))
	for i := range data {
		bad := bytes.Clone(data)
		bad[i] ^= 0x01
		if _, err := DecodeSegment(bad); !errors.Is(err, ErrBadSegment) {
			t.Fatalf("flipping byte %d of %d: err = %v", i, len(data), err)
		}
	}
}

func TestTruncatedSegmentsAreRefused(t *testing.T) {
	data := EncodeSegment(sampleIndex(t))
	for n := 0; n < len(data); n += 7 {
		if _, err := DecodeSegment(data[:n]); !errors.Is(err, ErrBadSegment) {
			t.Fatalf("%d of %d bytes: err = %v", n, len(data), err)
		}
	}
}

func TestOtherVersionIsRefused(t *testing.T) {
	data := EncodeSegment(sampleIndex(t))
	for _, v := range []uint32{1, 2, 4} {
		bad := bytes.Clone(data)
		binary.LittleEndian.PutUint32(bad[len(segmentMagic):], v)
		if _, err := DecodeSegment(bad); err == nil || !errors.Is(err, ErrBadSegment) {
			t.Fatalf("version %d: err = %v", v, err)
		}
	}
}

// A file whose checksum is right but whose contents lie must still be
// refused, not trusted. Re-sign a tampered file and check.
func TestTamperedButResignedIsRefused(t *testing.T) {
	data := EncodeSegment(sampleIndex(t))
	f := readFooter(t, data)
	resign := func(b []byte) []byte {
		at := len(b) - trailer + footerSize
		binary.LittleEndian.PutUint32(b[at:], crc32Checksum(b[:at]))
		return b
	}
	cases := map[string]func(b []byte){
		"doc count":     func(b []byte) { putFooterField(b, 10, f.NumDocs+1) },
		"term count":    func(b []byte) { putFooterField(b, 9, f.NumTerms+1) },
		"total length":  func(b []byte) { putFooterField(b, 11, f.TotalLength+1) },
		"terms offset":  func(b []byte) { putFooterField(b, 0, f.TermsOff+1) },
		"postings size": func(b []byte) { putFooterField(b, 3, f.PostingsLen-1) },
	}
	for name, tamper := range cases {
		bad := bytes.Clone(data)
		tamper(bad)
		if _, err := DecodeSegment(resign(bad)); !errors.Is(err, ErrBadSegment) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func putFooterField(b []byte, field int, v uint64) {
	binary.LittleEndian.PutUint64(b[len(b)-trailer+8*field:], v)
}

func TestWriteSegmentLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "seg.cncd")
	x := sampleIndex(t)
	for i := 0; i < 2; i++ { // the second write replaces the first
		if err := WriteSegment(path, x); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "seg.cncd" {
		t.Fatalf("directory holds %v", entries)
	}
	if err := WriteSegment(filepath.Join(dir, "missing", "seg.cncd"), x); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}

func TestReadSegmentMissingFile(t *testing.T) {
	if _, err := ReadSegment(filepath.Join(t.TempDir(), "nope")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

// FuzzDecodeSegment checks the decoder never panics on any input, including
// files with a valid checksum over garbage.
func FuzzDecodeSegment(f *testing.F) {
	b := NewBuilder(analysis.Analyzer{})
	_, _ = b.AddDocument(1, "A", "u", "alpha beta")
	_, _ = b.AddDocument(2, "B", "", "beta gamma")
	x, _ := b.Build()
	f.Add(EncodeSegment(x))
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecodeSegment(data)
		if len(data) >= headerSize+trailer {
			at := len(data) - trailer + footerSize
			signed := bytes.Clone(data)
			copy(signed, segmentMagic)
			binary.LittleEndian.PutUint32(signed[len(segmentMagic):], segmentVersion)
			copy(signed[len(signed)-len(segmentMagic):], segmentMagic)
			binary.LittleEndian.PutUint32(signed[at:], crc32Checksum(signed[:at]))
			_, _ = DecodeSegment(signed)
		}
	})
}

func TestStoredTextRoundTripsAndMerges(t *testing.T) {
	x := sampleIndex(t)
	if got := x.Stored(0).Text; got != "The cat sat on the mat. Cats purr." {
		t.Fatalf("built index keeps text %q", got)
	}
	y, err := DecodeSegment(EncodeSegment(x))
	if err != nil {
		t.Fatal(err)
	}
	if y.stored != nil {
		t.Fatal("decoding copied every stored field instead of keeping them encoded")
	}
	for d := 0; d < x.Docs(); d++ {
		if a, b := x.Stored(uint32(d)), y.Stored(uint32(d)); a != b {
			t.Fatalf("document %d: built %+v, decoded %+v", d, a, b)
		}
	}
	m, err := Merge(y, x)
	if err != nil {
		t.Fatal(err)
	}
	n := x.Docs()
	if m.Stored(uint32(n)+2) != x.Stored(2) || m.Stored(1) != x.Stored(1) {
		t.Fatal("merge lost or moved stored text")
	}
}
