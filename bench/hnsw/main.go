// Command hnsw measures the HNSW index: build time, and recall@k and
// latency at several values of ef, against exact search over every vector.
//
//	go run ./bench/hnsw -synthetic
//	go run ./bench/hnsw -vectors data/simplewiki.vec -record "HNSW, Simple English Wikipedia (MiniLM)"
//
// With -vectors, the last -queries vectors of the file are held out as
// queries and the rest are indexed, so no query finds itself. With
// -synthetic, vectors are drawn around random centres, a rough stand-in for
// embeddings, which bunch by topic. Queries run one at a time on one
// goroutine. Only numbers this program prints go in RESULTS.md.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/issa-ar4/concordance/vector"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "hnsw:", err)
		os.Exit(1)
	}
}

type options struct {
	vectors, efs, record, results string
	synthetic                     bool
	n, dim, clusters, queries, k  int
	m, efc                        int
	seed                          int64
}

func parse(args []string) (options, error) {
	var o options
	fs := flag.NewFlagSet("hnsw", flag.ContinueOnError)
	fs.StringVar(&o.vectors, "vectors", "", "vector file from scripts/embed.py")
	fs.BoolVar(&o.synthetic, "synthetic", false, "use generated vectors")
	fs.IntVar(&o.n, "n", 50000, "synthetic vectors to index")
	fs.IntVar(&o.dim, "dim", 384, "synthetic dimension")
	fs.IntVar(&o.clusters, "clusters", 200, "synthetic centres")
	fs.IntVar(&o.queries, "queries", 500, "queries to time")
	fs.IntVar(&o.k, "k", 10, "results per query")
	fs.IntVar(&o.m, "m", vector.DefaultHNSWConfig.M, "links per node")
	fs.IntVar(&o.efc, "ef-construction", vector.DefaultHNSWConfig.EfConstruction, "ef while building")
	fs.StringVar(&o.efs, "ef", "10,20,40,80,160,320", "ef values to measure, comma-separated")
	fs.Int64Var(&o.seed, "seed", 1, "seed for synthetic data and levels")
	fs.StringVar(&o.record, "record", "", "append the results to RESULTS.md under this title")
	fs.StringVar(&o.results, "results", filepath.Join("bench", "RESULTS.md"), "results file")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if o.synthetic == (o.vectors != "") {
		return o, fmt.Errorf("give exactly one of -synthetic and -vectors")
	}
	return o, nil
}

func clustered(n, dim, centres int, r *rand.Rand) [][]float32 {
	cs := make([][]float32, centres)
	for i := range cs {
		cs[i] = make([]float32, dim)
		for j := range cs[i] {
			cs[i][j] = float32(r.NormFloat64())
		}
	}
	out := make([][]float32, n)
	for i := range out {
		c := cs[r.Intn(centres)]
		v := make([]float32, dim)
		for j := range v {
			v[j] = c[j] + float32(r.NormFloat64()*0.6)
		}
		out[i] = v
	}
	return out
}

func run(args []string, stdout io.Writer) error {
	o, err := parse(args)
	if err != nil {
		return err
	}
	var ids []int64
	var base, queries [][]float32
	var source string
	if o.synthetic {
		r := rand.New(rand.NewSource(o.seed))
		all := clustered(o.n+o.queries, o.dim, o.clusters, r)
		base, queries = all[:o.n], all[o.n:]
		for i := range base {
			ids = append(ids, int64(i))
		}
		source = fmt.Sprintf("synthetic, %d vectors of %d numbers around %d random centres", o.n, o.dim, o.clusters)
	} else {
		f, err := vector.ReadFile(o.vectors)
		if err != nil {
			return err
		}
		if f.Len() <= o.queries {
			return fmt.Errorf("%s has %d vectors, need more than -queries %d", o.vectors, f.Len(), o.queries)
		}
		cut := f.Len() - o.queries
		for i := 0; i < f.Len(); i++ {
			if i < cut {
				ids = append(ids, f.IDs[i])
				base = append(base, f.Vector(i))
			} else {
				queries = append(queries, f.Vector(i))
			}
		}
		source = fmt.Sprintf("`%s` (%s, %d numbers), %d indexed, last %d held out as queries", o.vectors, f.Model, f.Dim, cut, o.queries)
	}
	var efs []int
	for _, s := range strings.Split(o.efs, ",") {
		ef, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || ef <= 0 {
			return fmt.Errorf("bad -ef value %q", s)
		}
		efs = append(efs, ef)
	}

	h, err := vector.NewHNSW(len(base[0]), vector.HNSWConfig{M: o.m, EfConstruction: o.efc, Seed: o.seed})
	if err != nil {
		return err
	}
	start := time.Now()
	for i, v := range base {
		if err := h.Insert(ids[i], v); err != nil {
			return err
		}
	}
	build := time.Since(start)

	exact := make([]map[int64]bool, len(queries))
	exactTimes := make([]time.Duration, len(queries))
	for i, q := range queries {
		t := time.Now()
		res, err := h.Exact(q, o.k)
		exactTimes[i] = time.Since(t)
		if err != nil {
			return err
		}
		exact[i] = map[int64]bool{}
		for _, r := range res {
			exact[i][r.ID] = true
		}
	}

	var rows []string
	for _, ef := range efs {
		times := make([]time.Duration, len(queries))
		hit, total := 0, 0
		for i, q := range queries {
			t := time.Now()
			res, err := h.Search(q, o.k, ef)
			times[i] = time.Since(t)
			if err != nil {
				return err
			}
			for _, r := range res {
				if exact[i][r.ID] {
					hit++
				}
			}
			total += len(exact[i])
		}
		rows = append(rows, fmt.Sprintf("| %d | %.4f | %s | %s |", ef, float64(hit)/float64(total), us(mean(times)), us(pct(times, 0.99))))
	}

	var b strings.Builder
	title := o.record
	if title == "" {
		title = "HNSW"
	}
	fmt.Fprintf(&b, "## %s\n\n", title)
	fmt.Fprintf(&b, "- Date: %s\n", time.Now().UTC().Format("2006-01-02 15:04 UTC"))
	fmt.Fprintf(&b, "- Machine: %s/%s, %d CPUs, %s; one query at a time on one goroutine\n", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	fmt.Fprintf(&b, "- Command: `go run ./bench/hnsw %s`\n", strings.Join(args, " "))
	fmt.Fprintf(&b, "- Vectors: %s\n", source)
	fmt.Fprintf(&b, "- Index: M %d, ef construction %d; built in %.1f s (%.0f vectors/s)\n", o.m, o.efc, build.Seconds(), float64(len(base))/build.Seconds())
	fmt.Fprintf(&b, "- Exact search over every vector: mean %s, p99 %s per query\n\n", us(mean(exactTimes)), us(pct(exactTimes, 0.99)))
	fmt.Fprintf(&b, "| ef | recall@%d | mean | p99 |\n|---|---|---|---|\n", o.k)
	for _, r := range rows {
		b.WriteString(r + "\n")
	}
	b.WriteString("\n")
	if _, err := fmt.Fprint(stdout, b.String()); err != nil {
		return err
	}
	if o.record != "" {
		f, err := os.OpenFile(o.results, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
		if err != nil {
			return err
		}
		if _, err := f.WriteString("\n" + b.String()); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "appended to %s\n", o.results)
		return err
	}
	return nil
}

func mean(ts []time.Duration) time.Duration {
	var s time.Duration
	for _, t := range ts {
		s += t
	}
	return s / time.Duration(len(ts))
}

func pct(ts []time.Duration, p float64) time.Duration {
	s := slices.Clone(ts)
	slices.Sort(s)
	i := int(p*float64(len(s))+0.5) - 1
	return s[max(0, min(len(s)-1, i))]
}

func us(d time.Duration) string { return fmt.Sprintf("%.0f µs", float64(d.Nanoseconds())/1000) }
