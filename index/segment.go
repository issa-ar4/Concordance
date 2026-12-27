package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"slices"
)

// A segment file holds one Index. Its layout, all integers little-endian
// unless marked as varints:
//
//	header   "CNCDSEG\x00" magic, uint32 format version
//	terms    the term dictionary, front-coded (below)
//	postings every postings list, back to back, in term order
//	docs     per document: varint external ID, varint length
//	stored   per document: varint title length, title, varint URL length, URL,
//	         varint text length, text
//
// Version 2 added the text; version 3 changed postings to bit-packed blocks
// with a skip table (see EncodePostings). Older segments are refused; rebuild
// them.
//	starts   uint64 offset of each document's stored fields within stored
//	footer   see segmentFooter, then a CRC-32C of every byte before it, then
//	         the magic again
//
// Front coding: terms are sorted, so neighbours share long prefixes
// ("comput", "compute", "computer"). Each term is written as the length it
// shares with the previous term, then the rest:
//
//	varint shared, varint suffix length, suffix,
//	varint document frequency, varint total frequency, varint postings length
//
// A term's postings start where the previous term's end, so offsets are
// implied and not stored.
//
// The footer sits at a fixed distance from the end so a reader can find every
// section without scanning. The checksum covers the whole file, so a torn or
// corrupted write is caught before anything is decoded.

// SegmentVersion is the segment format this build writes and reads.
const SegmentVersion = 3

const (
	segmentMagic   = "CNCDSEG\x00"
	segmentVersion = SegmentVersion
	headerSize     = len(segmentMagic) + 4
)

// segmentFooter locates the sections. Every offset counts from the start of
// the file.
type segmentFooter struct {
	TermsOff, TermsLen       uint64
	PostingsOff, PostingsLen uint64
	DocsOff, DocsLen         uint64
	StoredOff, StoredLen     uint64
	StartsOff                uint64
	NumTerms, NumDocs        uint64
	TotalLength              uint64
}

var (
	footerSize = binary.Size(segmentFooter{})
	trailer    = footerSize + 4 + len(segmentMagic)
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
)

// ErrBadSegment is returned for a file that isn't a valid segment.
var ErrBadSegment = errors.New("index: not a valid segment")

func badSegment(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadSegment, fmt.Sprintf(format, args...))
}

// EncodeSegment writes x in the segment format.
func EncodeSegment(x *Index) []byte {
	buf := make([]byte, 0, headerSize+len(x.postings)+len(x.dict.terms)*16+len(x.ids)*48+trailer)
	buf = append(buf, segmentMagic...)
	buf = binary.LittleEndian.AppendUint32(buf, segmentVersion)

	var f segmentFooter
	f.TermsOff = uint64(len(buf))
	prev := ""
	for i, term := range x.dict.terms {
		info := x.dict.entries[i]
		shared := commonPrefix(prev, term)
		buf = AppendUvarint(buf, uint64(shared))
		buf = AppendUvarint(buf, uint64(len(term)-shared))
		buf = append(buf, term[shared:]...)
		buf = AppendUvarint(buf, uint64(info.DocFreq))
		buf = AppendUvarint(buf, info.TotalFreq)
		buf = AppendUvarint(buf, info.Length)
		prev = term
	}
	f.TermsLen = uint64(len(buf)) - f.TermsOff
	f.NumTerms = uint64(len(x.dict.terms))

	f.PostingsOff = uint64(len(buf))
	buf = append(buf, x.postings...)
	f.PostingsLen = uint64(len(x.postings))

	f.DocsOff = uint64(len(buf))
	for i, id := range x.ids {
		buf = AppendUvarint(buf, id)
		buf = AppendUvarint(buf, uint64(x.lengths[i]))
	}
	f.DocsLen = uint64(len(buf)) - f.DocsOff
	f.NumDocs = uint64(len(x.ids))
	f.TotalLength = x.totalLength

	f.StoredOff = uint64(len(buf))
	starts := make([]uint64, len(x.ids))
	for i := range x.ids {
		s := x.Stored(uint32(i))
		starts[i] = uint64(len(buf)) - f.StoredOff
		buf = AppendUvarint(buf, uint64(len(s.Title)))
		buf = append(buf, s.Title...)
		buf = AppendUvarint(buf, uint64(len(s.URL)))
		buf = append(buf, s.URL...)
		buf = AppendUvarint(buf, uint64(len(s.Text)))
		buf = append(buf, s.Text...)
	}
	f.StoredLen = uint64(len(buf)) - f.StoredOff
	f.StartsOff = uint64(len(buf))
	for _, s := range starts {
		buf = binary.LittleEndian.AppendUint64(buf, s)
	}

	buf, _ = binary.Append(buf, binary.LittleEndian, f)
	buf = binary.LittleEndian.AppendUint32(buf, crc32Checksum(buf))
	return append(buf, segmentMagic...)
}

func crc32Checksum(b []byte) uint32 { return crc32.Checksum(b, castagnoli) }

func commonPrefix(a, b string) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

// DecodeSegment reads a segment from data. The index keeps slices of data
// (the postings), so data must not be changed afterwards.
func DecodeSegment(data []byte) (*Index, error) {
	if len(data) < headerSize+trailer {
		return nil, badSegment("%d bytes is too short", len(data))
	}
	if string(data[:len(segmentMagic)]) != segmentMagic ||
		string(data[len(data)-len(segmentMagic):]) != segmentMagic {
		return nil, badSegment("wrong magic")
	}
	if v := binary.LittleEndian.Uint32(data[len(segmentMagic):]); v != segmentVersion {
		return nil, badSegment("format version %d, this build reads %d", v, segmentVersion)
	}
	footerAt := len(data) - trailer
	sum := binary.LittleEndian.Uint32(data[footerAt+footerSize:])
	if got := crc32Checksum(data[:footerAt+footerSize]); got != sum {
		return nil, badSegment("checksum %08x, file says %08x", got, sum)
	}
	var f segmentFooter
	if _, err := binary.Decode(data[footerAt:footerAt+footerSize], binary.LittleEndian, &f); err != nil {
		return nil, badSegment("footer: %v", err)
	}
	// Sections sit back to back between the header and the footer.
	want := uint64(headerSize)
	for _, sec := range []struct {
		name     string
		off, len uint64
	}{
		{"terms", f.TermsOff, f.TermsLen},
		{"postings", f.PostingsOff, f.PostingsLen},
		{"docs", f.DocsOff, f.DocsLen},
		{"stored", f.StoredOff, f.StoredLen},
		{"starts", f.StartsOff, f.NumDocs * 8},
	} {
		if sec.off != want || sec.len > uint64(footerAt)-want {
			return nil, badSegment("%s section at %d+%d, expected to start at %d", sec.name, sec.off, sec.len, want)
		}
		want += sec.len
	}
	if want != uint64(footerAt) {
		return nil, badSegment("sections end at %d, footer starts at %d", want, footerAt)
	}
	if f.NumDocs > math.MaxUint32 {
		return nil, badSegment("%d documents", f.NumDocs)
	}

	x := &Index{
		postings:    data[f.PostingsOff : f.PostingsOff+f.PostingsLen : f.PostingsOff+f.PostingsLen],
		totalLength: f.TotalLength,
	}
	if err := decodeTerms(x, data[f.TermsOff:f.TermsOff+f.TermsLen], f.NumTerms); err != nil {
		return nil, err
	}
	if err := decodeDocs(x, data[f.DocsOff:f.DocsOff+f.DocsLen], int(f.NumDocs)); err != nil {
		return nil, err
	}
	starts := data[f.StartsOff : f.StartsOff+f.NumDocs*8]
	if err := decodeStored(x, data[f.StoredOff:f.StoredOff+f.StoredLen], starts); err != nil {
		return nil, err
	}
	return x, nil
}

// reader pulls varints and byte strings off a section, remembering the first
// error so callers can check once.
type reader struct {
	data []byte
	err  error
}

func (r *reader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	x, n, err := Uvarint(r.data)
	if err != nil {
		r.err = err
		return 0
	}
	r.data = r.data[n:]
	return x
}

func (r *reader) bytes(n uint64) []byte {
	if r.err != nil {
		return nil
	}
	if n > uint64(len(r.data)) {
		r.err = ErrTruncated
		return nil
	}
	b := r.data[:n]
	r.data = r.data[n:]
	return b
}

func decodeTerms(x *Index, section []byte, count uint64) error {
	// Each term takes at least five bytes, which bounds the count before
	// anything is allocated.
	if count > uint64(len(section))/5 {
		return badSegment("%d terms in %d bytes", count, len(section))
	}
	r := reader{data: section}
	terms := make([]string, 0, count)
	entries := make([]TermInfo, 0, count)
	var prev []byte
	var offset uint64
	for i := uint64(0); i < count; i++ {
		shared := r.uvarint()
		suffix := r.bytes(r.uvarint())
		var info TermInfo
		df := r.uvarint()
		info.TotalFreq = r.uvarint()
		info.Length = r.uvarint()
		if r.err != nil {
			return badSegment("term %d: %v", i, r.err)
		}
		if shared > uint64(len(prev)) || df == 0 || df > math.MaxUint32 || info.TotalFreq < df || info.Length == 0 {
			return badSegment("term %d has bad counts", i)
		}
		term := append(slices.Clone(prev[:shared]), suffix...)
		if i > 0 && bytes.Compare(term, prev) <= 0 {
			return badSegment("term %q is out of order", term)
		}
		if info.Length > uint64(len(x.postings))-offset {
			return badSegment("postings of %q run past the section", term)
		}
		info.DocFreq = uint32(df)
		info.Offset = offset
		offset += info.Length
		terms = append(terms, string(term))
		entries = append(entries, info)
		prev = term
	}
	if len(r.data) != 0 || offset != uint64(len(x.postings)) {
		return badSegment("term dictionary and postings disagree on their sizes")
	}
	x.dict = Dictionary{terms: terms, entries: entries}
	return nil
}

func decodeDocs(x *Index, section []byte, count int) error {
	if count > len(section)/2 {
		return badSegment("%d documents in %d bytes", count, len(section))
	}
	r := reader{data: section}
	x.ids = make([]uint64, count)
	x.lengths = make([]uint32, count)
	var total uint64
	for i := range x.ids {
		x.ids[i] = r.uvarint()
		n := r.uvarint()
		if n > math.MaxUint32 {
			return badSegment("document %d has length %d", i, n)
		}
		x.lengths[i] = uint32(n)
		total += n
	}
	if r.err != nil || len(r.data) != 0 {
		return badSegment("document table: %v, %d bytes left", r.err, len(r.data))
	}
	if total != x.totalLength {
		return badSegment("document lengths add up to %d, footer says %d", total, x.totalLength)
	}
	return nil
}

// decodeStored checks that every document's stored fields are where the
// starts table says and are well formed, then keeps the encoded bytes for
// Stored to decode on demand.
func decodeStored(x *Index, section, starts []byte) error {
	at := 0
	for i := range x.ids {
		if want := binary.LittleEndian.Uint64(starts[8*i:]); want != uint64(at) {
			return badSegment("stored fields of document %d at %d, expected %d", i, want, at)
		}
		_, n := readStored(section[at:])
		if n < 0 {
			return badSegment("stored fields of document %d are cut short", i)
		}
		at += n
	}
	if at != len(section) {
		return badSegment("%d bytes after the last stored fields", len(section)-at)
	}
	x.storedData, x.storedStarts = section, starts
	return nil
}

// readStored decodes one document's stored fields from the front of data and
// returns how many bytes they took, or -1 if data ends too soon.
func readStored(data []byte) (Stored, int) {
	r := reader{data: data}
	title := r.bytes(r.uvarint())
	url := r.bytes(r.uvarint())
	text := r.bytes(r.uvarint())
	if r.err != nil {
		return Stored{}, -1
	}
	return Stored{Title: string(title), URL: string(url), Text: string(text)}, len(data) - len(r.data)
}

// WriteSegment saves x to path. It writes a temporary file in the same
// directory, syncs it to disk and renames it over path, so a crash midway
// leaves either the old file or the new one, never half of one.
func WriteSegment(path string, x *Index) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(EncodeSegment(x)); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	// Sync the directory too, so the rename itself survives a crash.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// ReadSegment loads the segment at path into memory. Memory-mapped reads come
// in a later step.
func ReadSegment(path string) (*Index, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	x, err := DecodeSegment(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return x, nil
}
