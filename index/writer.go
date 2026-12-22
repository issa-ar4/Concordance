package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/issa-ar4/concordance/analysis"
)

// ManifestName is the file in an index directory that lists its live
// segments, oldest first. A segment file the manifest doesn't name is left
// over from an interrupted flush or merge and is deleted.
const ManifestName = "segments.json"

const segmentSuffix = ".cseg"

type segmentMeta struct {
	Name string `json:"name"`
	Docs int    `json:"docs"`
}

type manifest struct {
	Version  int           `json:"version"`
	Next     int           `json:"next"` // number of the next segment file
	Segments []segmentMeta `json:"segments"`
}

// WriterOptions tunes a Writer. Zero values take the defaults.
type WriterOptions struct {
	// FlushDocs is how many documents the in-memory buffer holds before it
	// is written out as a segment. Default 10,000.
	FlushDocs int
	// MergeFactor is how many segments of the same tier merge together.
	// Default 10. Below 2 turns merging off.
	MergeFactor int
	Analyzer    analysis.Analyzer
}

// Writer builds an index directory: documents collect in an in-memory
// buffer, which is flushed to a new immutable segment file when it fills,
// and the tiered policy merges segments as they accumulate. Each change
// becomes visible when the manifest is replaced, which happens atomically
// after the new segment file is safely on disk.
type Writer struct {
	dir    string
	opts   WriterOptions
	policy TieredPolicy
	buf    *Builder
	man    manifest
	seen   map[uint64]bool
	closed bool
}

// OpenWriter opens the index in dir, creating dir and an empty index if
// needed. Documents already in the index count as added.
func OpenWriter(dir string, opts WriterOptions) (*Writer, error) {
	if opts.FlushDocs <= 0 {
		opts.FlushDocs = 10_000
	}
	if opts.MergeFactor == 0 {
		opts.MergeFactor = 10
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	w := &Writer{
		dir:    dir,
		opts:   opts,
		policy: TieredPolicy{FlushDocs: opts.FlushDocs, Factor: opts.MergeFactor},
		buf:    NewBuilder(opts.Analyzer),
		man:    manifest{Version: 1, Next: 1},
		seen:   map[uint64]bool{},
	}
	m, err := readManifest(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := w.commit(); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		w.man = m
		for _, s := range m.Segments {
			x, err := ReadSegment(filepath.Join(dir, s.Name))
			if err != nil {
				return nil, err
			}
			for _, id := range x.ids {
				w.seen[id] = true
			}
		}
	}
	return w, w.removeUnlisted()
}

// Add analyzes and buffers a document under its external id, flushing the
// buffer if it is full.
func (w *Writer) Add(id uint64, title, url, text string) error {
	if w.closed {
		return errors.New("index: writer is closed")
	}
	if w.seen[id] {
		return fmt.Errorf("index: document id %d added twice", id)
	}
	if _, err := w.buf.AddDocument(id, title, url, text); err != nil {
		return err
	}
	w.seen[id] = true
	if w.buf.Docs() >= w.opts.FlushDocs {
		return w.Flush()
	}
	return nil
}

// Flush writes the buffered documents as a new segment and runs any merges
// the policy asks for. It does nothing if the buffer is empty.
func (w *Writer) Flush() error {
	if w.buf.Docs() == 0 {
		return nil
	}
	x, err := w.buf.Build()
	if err != nil {
		return err
	}
	if err := w.addSegment(x, len(w.man.Segments), len(w.man.Segments)); err != nil {
		return err
	}
	w.buf = NewBuilder(w.opts.Analyzer)
	return w.mergeAll()
}

// Close flushes what is buffered. The index stays readable afterwards.
func (w *Writer) Close() error {
	if w.closed {
		return nil
	}
	err := w.Flush()
	w.closed = true
	return err
}

// Dir is the index directory.
func (w *Writer) Dir() string { return w.dir }

// SegmentDocs lists the document count of each live segment, oldest first.
func (w *Writer) SegmentDocs() []int {
	sizes := make([]int, len(w.man.Segments))
	for i, s := range w.man.Segments {
		sizes[i] = s.Docs
	}
	return sizes
}

// mergeAll merges until the policy finds nothing more to merge.
func (w *Writer) mergeAll() error {
	for {
		start, end, ok := w.policy.Find(w.SegmentDocs())
		if !ok {
			return nil
		}
		parts := make([]*Index, 0, end-start)
		for _, s := range w.man.Segments[start:end] {
			x, err := ReadSegment(filepath.Join(w.dir, s.Name))
			if err != nil {
				return err
			}
			parts = append(parts, x)
		}
		merged, err := Merge(parts...)
		if err != nil {
			return err
		}
		if err := w.addSegment(merged, start, end); err != nil {
			return err
		}
	}
}

// addSegment writes x as a new segment file and commits a manifest in which
// it replaces the segments at positions [start, end). Replaced files are
// deleted only after the new manifest is on disk, so a crash at any point
// leaves a complete index: the old one or the new one.
func (w *Writer) addSegment(x *Index, start, end int) error {
	name := fmt.Sprintf("seg_%06d%s", w.man.Next, segmentSuffix)
	if err := WriteSegment(filepath.Join(w.dir, name), x); err != nil {
		return err
	}
	old := w.man
	segs := append([]segmentMeta(nil), old.Segments[:start]...)
	segs = append(segs, segmentMeta{Name: name, Docs: x.Docs()})
	segs = append(segs, old.Segments[end:]...)
	w.man = manifest{Version: 1, Next: old.Next + 1, Segments: segs}
	if err := w.commit(); err != nil {
		w.man = old
		_ = os.Remove(filepath.Join(w.dir, name))
		return err
	}
	return w.removeUnlisted()
}

// commit replaces the manifest atomically.
func (w *Writer) commit() error {
	data, err := json.MarshalIndent(w.man, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(w.dir, ManifestName), append(data, '\n'))
}

// removeUnlisted deletes segment files and temporary files the manifest
// doesn't account for.
func (w *Writer) removeUnlisted() error {
	live := map[string]bool{}
	for _, s := range w.man.Segments {
		live[s.Name] = true
	}
	entries, err := os.ReadDir(w.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		stale := strings.HasSuffix(name, segmentSuffix) && !live[name]
		temp := strings.HasPrefix(name, ".") && strings.Contains(name, ".tmp-")
		if e.Type().IsRegular() && (stale || temp) {
			if err := os.Remove(filepath.Join(w.dir, name)); err != nil {
				return err
			}
		}
	}
	return nil
}

// OpenSegments loads every live segment of the index in dir, oldest first.
func OpenSegments(dir string) ([]*Index, error) {
	m, err := readManifest(dir)
	if err != nil {
		return nil, err
	}
	xs := make([]*Index, 0, len(m.Segments))
	for _, s := range m.Segments {
		x, err := ReadSegment(filepath.Join(dir, s.Name))
		if err != nil {
			return nil, err
		}
		if x.Docs() != s.Docs {
			return nil, fmt.Errorf("index: %s holds %d documents, manifest says %d", s.Name, x.Docs(), s.Docs)
		}
		xs = append(xs, x)
	}
	return xs, nil
}

func readManifest(dir string) (manifest, error) {
	var m manifest
	data, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("index: %s: %w", ManifestName, err)
	}
	if m.Version != 1 {
		return m, fmt.Errorf("index: %s has version %d, want 1", ManifestName, m.Version)
	}
	for _, s := range m.Segments {
		if s.Name != filepath.Base(s.Name) || !strings.HasSuffix(s.Name, segmentSuffix) {
			return m, fmt.Errorf("index: %s lists a bad segment name %q", ManifestName, s.Name)
		}
	}
	return m, nil
}

// writeFileAtomic writes data to a temporary file beside path, syncs it and
// renames it over path, then syncs the directory so the rename lasts.
func writeFileAtomic(path string, data []byte) (err error) {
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
	if _, err = tmp.Write(data); err != nil {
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
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
