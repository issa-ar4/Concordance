package index

import "encoding/binary"

// Index is an inverted index held in memory: the term dictionary, every
// postings list encoded back to back in one byte slice, and per-document
// external IDs and lengths.
type Index struct {
	dict        Dictionary
	postings    []byte
	ids         []uint64
	lengths     []uint32
	stored      []Stored
	totalLength uint64
	// A decoded segment leaves stored fields encoded where they are and
	// decodes one document's when asked: with article text kept for
	// snippets, decoding every one up front would copy the whole corpus
	// into memory.
	storedData   []byte
	storedStarts []byte
}

// Stored is what the index keeps of a document besides its terms, to show in
// results.
type Stored struct {
	Title string
	URL   string
	Text  string // the article body, for snippets
}

// Docs is the number of documents.
func (x *Index) Docs() int { return len(x.ids) }

// Dictionary is the term dictionary.
func (x *Index) Dictionary() *Dictionary { return &x.dict }

// Postings opens the postings list of term. ok is false if no document
// contains it.
func (x *Index) Postings(term string) (r *PostingsReader, ok bool, err error) {
	info, found := x.dict.Lookup(term)
	if !found {
		return nil, false, nil
	}
	r, err = NewPostingsReader(x.postings[info.Offset : info.Offset+info.Length])
	return r, err == nil, err
}

// ID is the external ID of document number doc.
func (x *Index) ID(doc uint32) uint64 { return x.ids[doc] }

// Length is how many terms document number doc has, the document length that
// BM25 normalizes by.
func (x *Index) Length(doc uint32) uint32 { return x.lengths[doc] }

// AverageLength is the mean document length, or 0 for an empty index.
func (x *Index) AverageLength() float64 {
	if len(x.lengths) == 0 {
		return 0
	}
	return float64(x.totalLength) / float64(len(x.lengths))
}

// TotalLength is the sum of every document's length.
func (x *Index) TotalLength() uint64 { return x.totalLength }

// PostingsSize is the total size of the encoded postings in bytes.
func (x *Index) PostingsSize() int { return len(x.postings) }

// Stored returns document number doc's stored fields.
func (x *Index) Stored(doc uint32) Stored {
	if x.stored != nil {
		return x.stored[doc]
	}
	at := binary.LittleEndian.Uint64(x.storedStarts[8*doc:])
	s, _ := readStored(x.storedData[at:])
	return s
}
