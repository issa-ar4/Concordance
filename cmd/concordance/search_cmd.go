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

	"github.com/issa-ar4/concordance/analysis"
	"github.com/issa-ar4/concordance/index"
	"github.com/issa-ar4/concordance/ingest"
	"github.com/issa-ar4/concordance/search"
)

func runIndex(args []string, _, stderr io.Writer) int {
	fs := flag.NewFlagSet("index", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "-", "JSON-lines records from `concordance ingest`; - means stdin")
	out := fs.String("out", "", "index file to write")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *out == "" || fs.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance index [-in FILE] -out FILE")
		return 2
	}
	if err := buildIndex(*in, *out, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance index: %v\n", err)
		return 1
	}
	return 0
}

func buildIndex(inPath, outPath string, stderr io.Writer) error {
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
	b := index.NewBuilder(analysis.Analyzer{})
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
		if _, err := b.AddDocument(uint64(rec.DocID), rec.Title, rec.URL, rec.Text); err != nil {
			return fmt.Errorf("record %d: %w", line, err)
		}
	}
	x, err := b.Build()
	if err != nil {
		return err
	}
	if err := index.WriteSegment(outPath, x); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr, "indexed %d articles, %d terms, %d bytes of postings (%s)\n",
		x.Docs(), x.Dictionary().Len(), x.PostingsSize(), time.Since(start).Round(time.Millisecond))
	return nil
}

func runSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("index", "", "index file from `concordance index`")
	k := fs.Int("k", 10, "number of results")
	k1 := fs.Float64("k1", search.DefaultBM25.K1, "BM25 term-frequency saturation")
	b := fs.Float64("b", search.DefaultBM25.B, "BM25 length normalization, 0 to 1")
	asJSON := fs.Bool("json", false, "print results as JSON lines")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	query := strings.Join(fs.Args(), " ")
	if *path == "" || strings.TrimSpace(query) == "" || *k <= 0 || *k1 < 0 || *b < 0 || *b > 1 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance search -index FILE [-k N] [-k1 X] [-b X] [-json] QUERY")
		return 2
	}
	x, err := index.ReadSegment(*path)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance search: %v\n", err)
		return 1
	}
	s := search.NewSearcher(x)
	s.BM25 = search.BM25{K1: *k1, B: *b}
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
			_ = enc.Encode(map[string]any{
				"rank": i + 1, "doc_id": r.ID, "title": r.Title, "url": r.URL, "score": r.Score,
			})
		}
	} else {
		for i, r := range results {
			_, _ = fmt.Fprintf(w, "%2d. %-40s %7.3f  %s\n", i+1, r.Title, r.Score, r.URL)
		}
	}
	if err := w.Flush(); err != nil {
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "%d results in %s\n", len(results), took.Round(time.Microsecond))
	return 0
}
