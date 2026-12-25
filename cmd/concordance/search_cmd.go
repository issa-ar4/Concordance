package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/issa-ar4/concordance/index"
	"github.com/issa-ar4/concordance/ingest"
	"github.com/issa-ar4/concordance/search"
)

func runIndex(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "-", "JSON-lines records from `concordance ingest`; - means stdin")
	out := fs.String("out", "", "index directory to create")
	flush := fs.Int("flush", 10_000, "documents buffered in memory before each segment is written")
	factor := fs.Int("merge-factor", 10, "segments of one size tier that merge together; below 2 turns merging off")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *out == "" || fs.NArg() > 0 || *flush <= 0 || *factor < 0 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance index [-in FILE] -out DIR [-flush N] [-merge-factor N]")
		return 2
	}
	opts := index.WriterOptions{FlushDocs: *flush, MergeFactor: *factor}
	if *factor < 2 {
		opts.MergeFactor = 1 // no merging; 0 would mean the default
	}
	if err := buildIndex(*in, *out, opts, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance index: %v\n", err)
		return 1
	}
	return 0
}

// buildIndex writes a new index directory at outPath. It refuses a path that
// already exists, and removes what it wrote if anything fails, so a bad
// input never leaves a half-built index behind.
func buildIndex(inPath, outPath string, opts index.WriterOptions, stderr io.Writer) (err error) {
	if _, statErr := os.Stat(outPath); statErr == nil {
		return fmt.Errorf("%s already exists", outPath)
	}
	var r io.Reader = os.Stdin
	if inPath != "-" {
		f, err := os.Open(inPath)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }() // read-only
		r = f
	}
	start := time.Now()
	w, err := index.OpenWriter(outPath, opts)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(outPath)
		}
	}()
	docs := 0
	dec := json.NewDecoder(bufio.NewReaderSize(r, 1<<20))
	for line := 1; ; line++ {
		var rec ingest.Record
		if err := dec.Decode(&rec); err == io.EOF {
			break
		} else if err != nil {
			return fmt.Errorf("record %d: %w", line, err)
		}
		if rec.DocID < 0 {
			return fmt.Errorf("record %d: negative doc_id %d", line, rec.DocID)
		}
		if err := w.Add(uint64(rec.DocID), rec.Title, rec.URL, rec.Text); err != nil {
			return fmt.Errorf("record %d: %w", line, err)
		}
		docs++
	}
	if err := w.Close(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "indexed %d articles into %d segments %v (%s)\n",
		docs, len(w.SegmentDocs()), w.SegmentDocs(), time.Since(start).Round(time.Millisecond))
	return nil
}

// openIndex opens an index directory through memory-mapped segments, or a
// single segment file as written by earlier versions. Call done when the
// segments are no longer needed.
func openIndex(path string) (segments []*index.Index, done func(), err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		seg, err := index.OpenSegment(path)
		if err != nil {
			return nil, nil, err
		}
		return []*index.Index{seg.Index}, func() { _ = seg.Close() }, nil
	}
	r, err := index.OpenReader(path)
	if err != nil {
		return nil, nil, err
	}
	v := r.Acquire()
	return v.Segments, func() { v.Release(); _ = r.Close() }, nil
}

func runSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("index", "", "index directory from `concordance index`")
	k := fs.Int("k", 10, "number of results")
	k1 := fs.Float64("k1", search.DefaultBM25.K1, "BM25 term-frequency saturation")
	b := fs.Float64("b", search.DefaultBM25.B, "BM25 length normalization, 0 to 1")
	asJSON := fs.Bool("json", false, "print results as JSON lines")
	words := fs.Int("snippet", search.DefaultSnippetWords, "words in each result's snippet, 0 for none")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	query := strings.Join(fs.Args(), " ")
	if *path == "" || strings.TrimSpace(query) == "" || *k <= 0 || *k1 < 0 || *b < 0 || *b > 1 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance search -index DIR [-k N] [-k1 X] [-b X] [-json] QUERY")
		return 2
	}
	segments, done, err := openIndex(*path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance search: %v\n", err)
		return 1
	}
	defer done()
	s := search.NewSearcher(segments...)
	s.BM25 = search.BM25{K1: *k1, B: *b}
	s.SnippetWords = max(*words, 0)
	start := time.Now()
	results, err := s.Search(query, *k)
	took := time.Since(start)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance search: %v\n", err)
		return 1
	}
	w := bufio.NewWriter(stdout)
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		for i, r := range results {
			row := map[string]any{
				"rank": i + 1, "doc_id": r.ID, "title": r.Title, "url": r.URL, "score": r.Score,
			}
			if s.SnippetWords > 0 {
				row["snippet"] = r.Snippet.Text
				row["highlights"] = r.Snippet.Highlights
			}
			_ = enc.Encode(row)
		}
	} else {
		for i, r := range results {
			_, _ = fmt.Fprintf(w, "%2d. %-40s %7.3f  %s\n", i+1, r.Title, r.Score, r.URL)
			if s.SnippetWords > 0 && r.Snippet.Text != "" {
				_, _ = fmt.Fprintf(w, "    %s\n", r.Snippet.Mark("[", "]"))
			}
		}
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "%d results in %s\n", len(results), took.Round(time.Microsecond))
	return 0
}
