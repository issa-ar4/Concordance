// Command concordance builds and queries a full-text search index over
// Wikipedia.
//
// Usage:
//
//	concordance ingest -dump simplewiki.xml.bz2 -out records.jsonl
//	concordance index -in records.jsonl -out wiki-index
//	concordance search -index wiki-index -k 10 "closest planet to the sun"
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/issa-ar4/concordance/ingest"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage: concordance <command> [flags]

commands:
  ingest   turn a Wikipedia dump into one JSON record per article
  index    build a search index file from those records
  search   run a query against an index file
  vectors  check a vector file from scripts/embed.py, and build an HNSW index of it
  eval     score the search modes on Natural Questions or a hand-written set
`

// run is main without the process around it, so tests can call it.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "ingest":
		return runIngest(args[1:], stdout, stderr)
	case "index":
		return runIndex(args[1:], stdout, stderr)
	case "search":
		return runSearch(args[1:], stdout, stderr)
	case "eval":
		return runEval(args[1:], stdout, stderr)
	case "vectors":
		return runVectors(args[1:], stdout, stderr)
	case "-h", "-help", "--help", "help":
		_, _ = fmt.Fprint(stdout, usage)
		return 0
	}
	_, _ = fmt.Fprintf(stderr, "concordance: unknown command %q\n\n%s", args[0], usage)
	return 2
}

func runIngest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ingest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dump := fs.String("dump", "", "path to a pages-articles dump (.xml or .xml.bz2)")
	out := fs.String("out", "-", "where to write JSON lines; - means stdout")
	base := fs.String("base-url", ingest.DefaultBaseURL, "prefix for article URLs")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *dump == "" || fs.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance ingest -dump FILE [-out FILE] [-base-url URL]")
		return 2
	}
	if err := ingestDump(*dump, *out, *base, stdout, stderr); err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance ingest: %v\n", err)
		return 1
	}
	return 0
}

func ingestDump(dumpPath, outPath, base string, stdout, stderr io.Writer) (err error) {
	in, closer, err := ingest.OpenDump(dumpPath)
	if err != nil {
		return err
	}
	defer func() { _ = closer.Close() }() // read-only; nothing to lose

	w := stdout
	if outPath != "-" {
		f, err := os.Create(outPath)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		w = f
	}
	bw := bufio.NewWriterSize(w, 1<<20)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)

	start := time.Now()
	st, err := ingest.ReadRecords(in, base, func(r ingest.Record) error {
		return enc.Encode(r)
	})
	if err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stderr,
		"pages %d, records %d, skipped: %d non-article, %d redirects, %d disambiguation, %d empty (%s)\n",
		st.Pages, st.Records, st.NonArticle, st.Redirects, st.Disambiguation, st.Empty,
		time.Since(start).Round(time.Millisecond))
	return nil
}
