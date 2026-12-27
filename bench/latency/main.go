// Command latency measures query latency, with WAND and without, and can
// record the numbers in bench/RESULTS.md.
//
//	go run ./bench/latency -synthetic -docs 200000 -record "Synthetic corpus, 200k documents"
//	go run ./bench/latency -index wiki-index -queries queries.txt -record "Simple English Wikipedia"
//
// Every query runs once to warm up (which also works out WAND's per-term
// bounds), then the whole list is timed in each mode, one query at a time
// on one goroutine, several rounds. Both modes must return identical results
// for every query, or the run stops. Only numbers this program prints go in
// RESULTS.md.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/issa-ar4/concordance/index"
	"github.com/issa-ar4/concordance/internal/synth"
	"github.com/issa-ar4/concordance/search"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "latency:", err)
		os.Exit(1)
	}
}

type options struct {
	indexDir, queriesPath, record, results string
	synthetic                              bool
	docs, vocab, meanLen, perSegment       int
	nQueries, k, rounds                    int
	postingsBytes                          int // filled in after loading
	seed                                   uint64
}

func parse(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("latency", flag.ContinueOnError)
	fs.StringVar(&o.indexDir, "index", "", "index directory or segment file")
	fs.BoolVar(&o.synthetic, "synthetic", false, "build a synthetic corpus in memory instead")
	fs.IntVar(&o.docs, "docs", 200000, "synthetic: documents")
	fs.IntVar(&o.vocab, "vocab", 100000, "synthetic: distinct words")
	fs.IntVar(&o.meanLen, "mean-len", 120, "synthetic: average document length in words")
	fs.IntVar(&o.perSegment, "per-segment", 50000, "synthetic: documents per segment")
	fs.StringVar(&o.queriesPath, "queries", "", "file with one query per line (default: generated)")
	fs.IntVar(&o.nQueries, "n", 500, "generated queries")
	fs.IntVar(&o.k, "k", 10, "results per query")
	fs.IntVar(&o.rounds, "rounds", 3, "timed passes over the queries in each mode")
	fs.Uint64Var(&o.seed, "seed", 1, "random seed for the corpus and queries")
	fs.StringVar(&o.record, "record", "", "append the results to RESULTS.md under this title")
	fs.StringVar(&o.results, "results", filepath.Join("bench", "RESULTS.md"), "results file")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.synthetic == (o.indexDir != "") {
		return o, fmt.Errorf("give exactly one of -index and -synthetic")
	}
	if o.k <= 0 || o.rounds <= 0 || o.nQueries <= 0 {
		return o, fmt.Errorf("-k, -rounds and -n must be positive")
	}
	return o, nil
}

type modeResult struct {
	name      string
	latencies []time.Duration
	scored    float64 // mean documents scored per query
}

func run(args []string, stdout io.Writer) error {
	o, err := parse(args)
	if err != nil {
		return err
	}
	segments, words, describe, done, err := load(o)
	if err != nil {
		return err
	}
	defer done()
	for _, x := range segments {
		o.postingsBytes += x.PostingsSize()
	}
	queries, err := loadQueries(o, words)
	if err != nil {
		return err
	}
	wand := search.NewSearcher(segments...)
	wand.PlainWAND = true
	bmw := search.NewSearcher(segments...)
	full := search.NewSearcher(segments...)
	full.Exhaustive = true

	parsed := make([]search.Query, len(queries))
	for i, q := range queries {
		parsed[i] = search.Parse(wand.Analyzer, q)
	}
	// Warm up all three, and check they agree on every query.
	matching := 0
	for i, q := range parsed {
		a, _, err := wand.SearchWithStats(q, o.k)
		if err != nil {
			return err
		}
		c, _, err := bmw.SearchWithStats(q, o.k)
		if err != nil {
			return err
		}
		b, err := full.SearchQuery(q, o.k)
		if err != nil {
			return err
		}
		if fmt.Sprint(a) != fmt.Sprint(b) || fmt.Sprint(c) != fmt.Sprint(b) {
			return fmt.Errorf("query %q: WAND, block-max WAND and exhaustive results differ", queries[i])
		}
		matching += countMatching(full, q, segments)
	}
	var results []modeResult
	for _, m := range []struct {
		name string
		s    *search.Searcher
	}{{"exhaustive", full}, {"WAND", wand}, {"block-max WAND", bmw}} {
		r := modeResult{name: m.name}
		scored := 0
		for round := 0; round < o.rounds; round++ {
			for _, q := range parsed {
				start := time.Now()
				_, ws, err := m.s.SearchWithStats(q, o.k)
				r.latencies = append(r.latencies, time.Since(start))
				if err != nil {
					return err
				}
				scored += ws.Scored
			}
		}
		if m.name == "exhaustive" {
			r.scored = float64(matching) / float64(len(parsed))
		} else {
			r.scored = float64(scored) / float64(len(parsed)*o.rounds)
		}
		results = append(results, r)
	}
	section := markdown(o, describe, len(queries), results, args)
	_, _ = io.WriteString(stdout, section)
	if o.record != "" {
		if err := appendResults(o.results, section); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "appended to %s\n", o.results)
	}
	return nil
}

// countMatching is how many documents match q at all, which is how many the
// exhaustive path scores.
func countMatching(s *search.Searcher, q search.Query, segments []*index.Index) int {
	docs := 0
	for _, x := range segments {
		docs += x.Docs()
	}
	all, _ := s.SearchQuery(q, docs)
	return len(all)
}

func load(o options) ([]*index.Index, []string, string, func(), error) {
	if o.synthetic {
		start := time.Now()
		c, err := synth.Build(synth.Spec{
			Docs: o.docs, Vocab: o.vocab, MeanLen: o.meanLen, Zipf: 1.1, Seed: o.seed,
		}, o.perSegment)
		if err != nil {
			return nil, nil, "", nil, err
		}
		d := fmt.Sprintf("synthetic: %d documents of %d words on average, %d distinct words "+
			"(Zipf exponent 1.1), %d segment(s), built in %s",
			o.docs, o.meanLen, o.vocab, len(c.Segments), time.Since(start).Round(time.Second))
		return c.Segments, c.Words, d, func() {}, nil
	}
	r, err := index.OpenReader(o.indexDir)
	if err != nil {
		return nil, nil, "", nil, err
	}
	v := r.Acquire()
	docs := 0
	for _, x := range v.Segments {
		docs += x.Docs()
	}
	d := fmt.Sprintf("index %s: %d documents in %d segments", o.indexDir, docs, len(v.Segments))
	return v.Segments, nil, d, func() { v.Release(); _ = r.Close() }, nil
}

func loadQueries(o options, words []string) ([]string, error) {
	if o.queriesPath == "" {
		if words == nil {
			return nil, fmt.Errorf("-queries is needed with -index")
		}
		return synth.Queries(words, o.nQueries, o.seed), nil
	}
	f, err := os.Open(o.queriesPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var qs []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if q := strings.TrimSpace(sc.Text()); q != "" {
			qs = append(qs, q)
		}
	}
	if len(qs) == 0 {
		return nil, fmt.Errorf("%s has no queries", o.queriesPath)
	}
	return qs, sc.Err()
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	i := int(p*float64(len(sorted))+0.5) - 1
	return sorted[min(max(i, 0), len(sorted)-1)]
}

func ms(d time.Duration) string { return fmt.Sprintf("%.3f", float64(d)/float64(time.Millisecond)) }

func markdown(o options, describe string, nq int, results []modeResult, args []string) string {
	var b strings.Builder
	title := o.record
	if title == "" {
		title = "Query latency"
	}
	fmt.Fprintf(&b, "## %s\n\n", title)
	fmt.Fprintf(&b, "- Date: %s UTC\n", time.Now().UTC().Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "- Machine: %s\n", machine())
	fmt.Fprintf(&b, "- Command: `go run ./bench/latency %s`\n", shellJoin(args))
	fmt.Fprintf(&b, "- Data: %s\n", describe)
	fmt.Fprintf(&b, "- Postings: %.1f MB, block-packed with a skip table (segment format %d)\n",
		float64(o.postingsBytes)/1e6, index.SegmentVersion)
	fmt.Fprintf(&b, "- Queries: %d, top %d each, %d timed rounds after one warm-up, one at a time\n\n", nq, o.k, o.rounds)
	b.WriteString("| mode | p50 (ms) | p95 (ms) | p99 (ms) | mean (ms) | documents scored per query |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	var means []time.Duration
	for _, r := range results {
		s := slices.Clone(r.latencies)
		slices.Sort(s)
		var total time.Duration
		for _, d := range s {
			total += d
		}
		mean := total / time.Duration(len(s))
		means = append(means, mean)
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %.0f |\n", r.name,
			ms(percentile(s, 0.5)), ms(percentile(s, 0.95)), ms(percentile(s, 0.99)), ms(mean), r.scored)
	}
	if len(means) >= 2 && means[1] > 0 {
		fmt.Fprintf(&b, "\nWAND's mean latency is %.2fx the exhaustive path's (%.1fx faster).",
			float64(means[1])/float64(means[0]), float64(means[0])/float64(means[1]))
	}
	if len(means) >= 3 && means[2] > 0 {
		fmt.Fprintf(&b, " Block-max WAND's is %.2fx plain WAND's (%.1fx faster) and %.1fx faster than exhaustive.",
			float64(means[2])/float64(means[1]), float64(means[1])/float64(means[2]),
			float64(means[0])/float64(means[2]))
	}
	b.WriteString("\n")
	b.WriteString("\n")
	return b.String()
}

// shellJoin quotes the arguments that need it, so the recorded command can be
// pasted back into a shell.
func shellJoin(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t'\"$`\\*?;&|<>()") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

func machine() string {
	cpu := runtime.GOARCH
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "model name") {
				cpu = strings.TrimSpace(strings.SplitN(line, ":", 2)[1])
				break
			}
		}
	}
	mem := ""
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		var kb int
		if _, err := fmt.Sscanf(strings.SplitN(string(data), "\n", 2)[0], "MemTotal: %d kB", &kb); err == nil {
			mem = fmt.Sprintf("; ram %d GiB", (kb+(1<<19))>>20)
		}
	}
	return fmt.Sprintf("%s/%s; cpu %s, %d threads%s; %s", runtime.GOOS, runtime.GOARCH, cpu,
		runtime.NumCPU(), mem, runtime.Version())
}

func appendResults(path, section string) error {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		header := "# Results\n\nEvery number here was printed by a program in `bench/`. Newest runs go at the bottom.\n\n"
		if err := os.WriteFile(path, []byte(header), 0o644); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.WriteString(f, section); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
