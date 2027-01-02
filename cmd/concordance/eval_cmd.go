package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/issa-ar4/concordance/eval"
	"github.com/issa-ar4/concordance/hybrid"
	"github.com/issa-ar4/concordance/search"
	"github.com/issa-ar4/concordance/vector"
)

const evalUsage = `usage: concordance eval -index DIR -questions FILE [flags]

Scores BM25, vector and hybrid search on questions whose answering article
is in the index. FILE is Natural Questions JSON lines (gzipped or not), or a
hand-written "question<TAB>title" file ending in .tsv.

Vector and hybrid modes need the article index and the questions' vectors:

  concordance eval -index DIR -questions nq.jsonl.gz -prepare questions.jsonl
  python scripts/embed.py --in questions.jsonl --out questions.vec
  concordance eval -index DIR -questions nq.jsonl.gz -vectors articles.hnsw -query-vectors questions.vec
`

func runEval(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	idx := fs.String("index", "", "index directory or segment file")
	qpath := fs.String("questions", "", "Natural Questions JSON lines, or a .tsv of question<TAB>title")
	limit := fs.Int("limit", 0, "score only the first N questions found in the index; 0 means all")
	prepare := fs.String("prepare", "", "write the matched questions as records for scripts/embed.py, and stop")
	vecPath := fs.String("vectors", "", "article HNSW index from `concordance vectors -index`")
	qvecPath := fs.String("query-vectors", "", "the questions' vector file, embedded from -prepare's output")
	bw := fs.Float64("bm25-weight", 1, "weight of the BM25 list in hybrid mode")
	vw := fs.Float64("vector-weight", 1, "weight of the vector list in hybrid mode")
	ef := fs.Int("ef", 128, "HNSW search width")
	record := fs.String("record", "", "append the results to bench/RESULTS.md under this title")
	results := fs.String("results", filepath.Join("bench", "RESULTS.md"), "results file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *idx == "" || *qpath == "" || fs.NArg() > 0 || (*vecPath == "") != (*qvecPath == "") {
		_, _ = fmt.Fprint(stderr, evalUsage)
		return 2
	}
	fail := func(err error) int {
		_, _ = fmt.Fprintf(stderr, "concordance eval: %v\n", err)
		return 1
	}
	segments, done, err := openIndex(*idx)
	if err != nil {
		return fail(err)
	}
	defer done()
	s := search.NewSearcher(segments...)

	qs, err := loadQuestions(*qpath)
	if err != nil {
		return fail(err)
	}
	judged, missing := eval.Match(qs, eval.Titles(s))
	if *limit > 0 && len(judged) > *limit {
		judged = judged[:*limit]
	}
	_, _ = fmt.Fprintf(stderr, "%d questions, %d with their article in the index, scoring %d\n", len(qs), len(qs)-missing, len(judged))
	if *prepare != "" {
		if err := writeQuestionRecords(*prepare, judged); err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintf(stderr, "wrote %d questions to %s for scripts/embed.py\n", len(judged), *prepare)
		return 0
	}

	engine := hybrid.New(s, nil)
	engine.BM25Weight, engine.VectorWeight, engine.Ef = *bw, *vw, *ef
	modes := []hybrid.Mode{hybrid.ModeBM25}
	if *vecPath != "" {
		if engine.Vectors, err = vector.LoadHNSW(*vecPath); err != nil {
			return fail(err)
		}
		qf, err := vector.ReadFile(*qvecPath)
		if err != nil {
			return fail(err)
		}
		if err := attachVectors(judged, qf); err != nil {
			return fail(err)
		}
		modes = append(modes, hybrid.ModeVector, hybrid.ModeHybrid)
	}
	start := time.Now()
	scores, err := eval.Evaluate(engine, judged, modes)
	if err != nil {
		return fail(err)
	}

	var b strings.Builder
	title := *record
	if title == "" {
		title = "Evaluation"
	}
	fmt.Fprintf(&b, "## %s\n\n", title)
	fmt.Fprintf(&b, "- Date: %s\n", time.Now().UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&b, "- Command: `concordance eval %s`\n", strings.Join(args, " "))
	fmt.Fprintf(&b, "- Questions: %d read, %d with their article in the index (%d not), %d scored; %s in all\n",
		len(qs), len(qs)-missing, missing, len(judged), time.Since(start).Round(time.Millisecond))
	if *vecPath != "" {
		fmt.Fprintf(&b, "- Hybrid: reciprocal rank fusion, k0 %.0f, depth %d, BM25 weight %g, vector weight %g, ef %d\n",
			engine.K0, engine.Depth, *bw, *vw, *ef)
	}
	b.WriteString("\n" + eval.Table(scores) + "\n")
	_, _ = fmt.Fprint(stdout, b.String())
	for _, sc := range scores {
		for _, m := range sc.Misses {
			_, _ = fmt.Fprintf(stderr, "%s missed: %q (want %s)\n", sc.Mode, m.Text, m.Title)
		}
	}
	if *record != "" {
		f, err := os.OpenFile(*results, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
		if err != nil {
			return fail(err)
		}
		_, err = f.WriteString("\n" + b.String())
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fail(err)
		}
		_, _ = fmt.Fprintf(stderr, "appended to %s\n", *results)
	}
	return 0
}

func loadQuestions(path string) ([]eval.Question, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if strings.HasSuffix(path, ".tsv") {
		return eval.LoadTSV(f)
	}
	return eval.LoadNQ(f)
}

// writeQuestionRecords writes the questions in the record format
// scripts/embed.py reads, each question as a title with no text, so the
// script embeds the question alone. Its doc_id is its position, which is
// how attachVectors lines the vectors back up.
func writeQuestionRecords(path string, qs []eval.Judged) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for i, q := range qs {
		if err := enc.Encode(map[string]any{"doc_id": i, "title": q.Text, "url": "", "text": ""}); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func attachVectors(qs []eval.Judged, f *vector.File) error {
	if f.Len() != len(qs) {
		return fmt.Errorf("the query vector file has %d vectors for %d questions; run -prepare again with the same flags", f.Len(), len(qs))
	}
	for i := range qs {
		if f.IDs[i] != int64(i) {
			return fmt.Errorf("query vector %d has id %d; it doesn't come from -prepare's output", i, f.IDs[i])
		}
		qs[i].Vector = f.Vector(i)
	}
	return nil
}
