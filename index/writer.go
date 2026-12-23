package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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
// and a background goroutine merges segments as the tiered policy asks.
// Each change becomes visible when the manifest is replaced, which happens
// atomically after the new segment file is safely on disk.
//
// Add, Flush, WaitForMerges and Close may be called from one goroutine at a
// time; merging runs alongside them. Call Close when done, which flushes,
// waits for merging to finish and stops the merge goroutine.
type Writer struct {
	dir    string
	opts   WriterOptions
	policy TieredPolicy

	// mu guards everything below. cond wakes the merge goroutine when there
	// may be work, and wakes WaitForMerges when it has finished.
	mu        sync.Mutex
	cond      *sync.Cond
	buf       *Builder
	man       manifest
	seen      map[uint64]bool
	closed    bool
	wantMerge bool            // a flush happened since the last merge pass began
	merging   bool            // a merge is reading and writing files right now
	pending   map[string]bool // segment files written but not yet in the manifest
	mergeErr  error
	stopping  bool
	stopped   chan struct{}

	// writeSegment writes a segment file; tests swap it to inject failures.
	writeSegment func(path string, x *Index) error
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
		dir:          dir,
		opts:         opts,
		policy:       TieredPolicy{FlushDocs: opts.FlushDocs, Factor: opts.MergeFactor},
		buf:          NewBuilder(opts.Analyzer),
		man:          manifest{Version: 1, Next: 1},
		seen:         map[uint64]bool{},
		pending:      map[string]bool{},
		stopped:      make(chan struct{}),
		writeSegment: WriteSegment,
		wantMerge:    true, // an index left mid-tier by a crash merges on open
	}
	w.cond = sync.NewCond(&w.mu)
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
	// No merge is running yet, so temporary files are safe to delete too.
	if err := w.removeUnlisted(true); err != nil {
		return nil, err
	}
	go w.merger()
	return w, nil
}

// Add analyzes and buffers a document under its external id, flushing the
// buffer if it is full.
func (w *Writer) Add(id uint64, title, url, text string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("index: writer is closed")
	}
	if w.mergeErr != nil {
		return w.mergeErr
	}
	if w.seen[id] {
		return fmt.Errorf("index: document id %d added twice", id)
	}
	if _, err := w.buf.AddDocument(id, title, url, text); err != nil {
		return err
	}
	w.seen[id] = true
	if w.buf.Docs() >= w.opts.FlushDocs {
		return w.flushLocked()
	}
	return nil
}

// Flush writes the buffered documents as a new segment and lets the merge
// goroutine know. It does nothing if the buffer is empty.
func (w *Writer) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.mergeErr != nil {
		return w.mergeErr
	}
	return w.flushLocked()
}

func (w *Writer) flushLocked() error {
	if w.buf.Docs() == 0 {
		return nil
	}
	x, err := w.buf.Build()
	if err != nil {
		return err
	}
	name := w.newNameLocked()
	if err := w.writeSegment(filepath.Join(w.dir, name), x); err != nil {
		return err
	}
	if err := w.replaceLocked(nil, segmentMeta{Name: name, Docs: x.Docs()}); err != nil {
		return err
	}
	w.buf = NewBuilder(w.opts.Analyzer)
	w.wantMerge = true
	w.cond.Broadcast()
	return nil
}

// WaitForMerges blocks until the merge goroutine has nothing left to do, and
// returns the error that stopped it, if any.
func (w *Writer) WaitForMerges() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wantMerge = true
	w.cond.Broadcast()
	for (w.wantMerge || w.merging) && w.mergeErr == nil {
		w.cond.Wait()
	}
	return w.mergeErr
}

// Close flushes what is buffered, waits for merging to finish and stops the
// merge goroutine. The index stays readable afterwards.
func (w *Writer) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	err := w.flushLocked()
	w.mu.Unlock()
	if mergeErr := w.WaitForMerges(); err == nil {
		err = mergeErr
	}
	w.mu.Lock()
	w.closed = true
	w.stopping = true
	w.cond.Broadcast()
	w.mu.Unlock()
	<-w.stopped
	return err
}

// Dir is the index directory.
func (w *Writer) Dir() string { return w.dir }

// SegmentDocs lists the document count of each live segment, oldest first.
func (w *Writer) SegmentDocs() []int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sizesLocked()
}

func (w *Writer) sizesLocked() []int {
	sizes := make([]int, len(w.man.Segments))
	for i, s := range w.man.Segments {
		sizes[i] = s.Docs
	}
	return sizes
}

// merger runs merges until the policy finds none, each time it is woken.
// Reading and writing the files happens without the lock, so flushes carry
// on during a merge; a flush only ever adds segments at the end, so the run
// being merged stays together in the manifest.
func (w *Writer) merger() {
	defer close(w.stopped)
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		for !w.wantMerge && !w.stopping {
			w.cond.Wait()
		}
		if w.stopping {
			return
		}
		w.wantMerge = false
		for w.mergeErr == nil {
			start, end, ok := w.policy.Find(w.sizesLocked())
			if !ok {
				break
			}
			inputs := append([]segmentMeta(nil), w.man.Segments[start:end]...)
			name := w.newNameLocked()
			w.pending[name] = true
			w.merging = true
			w.mu.Unlock()
			docs, err := w.mergeFiles(inputs, name)
			w.mu.Lock()
			w.merging = false
			if err == nil {
				err = w.replaceLocked(inputs, segmentMeta{Name: name, Docs: docs})
			}
			delete(w.pending, name)
			if err != nil {
				_ = os.Remove(filepath.Join(w.dir, name))
				w.mergeErr = fmt.Errorf("index: merge: %w", err)
			}
		}
		w.cond.Broadcast()
	}
}

// mergeFiles merges the input segments into a new file called name. Inputs
// are memory-mapped and closed again once the merged segment, which owns
// copies of everything, has been built.
func (w *Writer) mergeFiles(inputs []segmentMeta, name string) (int, error) {
	parts := make([]*Index, 0, len(inputs))
	for _, s := range inputs {
		seg, err := OpenSegment(filepath.Join(w.dir, s.Name))
		if err != nil {
			return 0, err
		}
		defer func() { _ = seg.Close() }()
		parts = append(parts, seg.Index)
	}
	merged, err := Merge(parts...)
	if err != nil {
		return 0, err
	}
	return merged.Docs(), w.writeSegment(filepath.Join(w.dir, name), merged)
}

// newNameLocked reserves the next segment file name. The counter is saved
// with the next manifest commit.
func (w *Writer) newNameLocked() string {
	name := fmt.Sprintf("seg_%06d%s", w.man.Next, segmentSuffix)
	w.man.Next++
	return name
}

// replaceLocked commits a manifest in which seg takes the place of the
// segments named in old, or goes at the end if old is empty. old must still
// sit together in the manifest. Replaced files are deleted only after the
// new manifest is on disk, so a crash at any point leaves a complete index:
// the old one or the new one.
func (w *Writer) replaceLocked(old []segmentMeta, seg segmentMeta) error {
	prev := w.man
	at := len(prev.Segments)
	if len(old) > 0 {
		at = slices.IndexFunc(prev.Segments, func(s segmentMeta) bool { return s.Name == old[0].Name })
		if at < 0 || at+len(old) > len(prev.Segments) || !slices.Equal(prev.Segments[at:at+len(old)], old) {
			return fmt.Errorf("index: segments %v are no longer together in the manifest", old)
		}
	}
	segs := append([]segmentMeta(nil), prev.Segments[:at]...)
	segs = append(segs, seg)
	segs = append(segs, prev.Segments[at+len(old):]...)
	w.man = manifest{Version: 1, Next: prev.Next, Segments: segs}
	if err := w.commit(); err != nil {
		w.man = prev
		_ = os.Remove(filepath.Join(w.dir, seg.Name))
		return err
	}
	return w.removeUnlisted(false)
}

// commit replaces the manifest atomically.
func (w *Writer) commit() error {
	data, err := json.MarshalIndent(w.man, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(w.dir, ManifestName), append(data, '\n'))
}

// removeUnlisted deletes segment files the manifest doesn't list and that no
// running merge is writing. Temporary files are deleted only when temps is
// set, at open, since a merge may be writing one at any other time.
func (w *Writer) removeUnlisted(temps bool) error {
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
		stale := strings.HasSuffix(name, segmentSuffix) && !live[name] && !w.pending[name]
		temp := temps && strings.HasPrefix(name, ".") && strings.Contains(name, ".tmp-")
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
