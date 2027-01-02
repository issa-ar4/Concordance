package main

import (
	"flag"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/issa-ar4/concordance/vector"
)

func runVectors(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vectors", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "vector file written by scripts/embed.py")
	index := fs.String("index", "", "also build an HNSW index of the vectors and save it here")
	int8s := fs.Bool("int8", false, "with -index, store the index's vectors as int8 codes")
	m := fs.Int("m", vector.DefaultHNSWConfig.M, "with -index, links per node")
	efc := fs.Int("ef-construction", vector.DefaultHNSWConfig.EfConstruction, "with -index, ef while building")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *in == "" || fs.NArg() > 0 || (*int8s && *index == "") {
		_, _ = fmt.Fprintln(stderr, "usage: concordance vectors -in FILE [-index OUT [-int8] [-m M] [-ef-construction EF]]")
		return 2
	}
	f, err := vector.ReadFile(*in)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance vectors: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "model %s, %d dimensions, %d vectors\n", f.Model, f.Dim, f.Len())
	if f.Len() == 0 {
		return 0
	}
	lo, hi, zero := math.Inf(1), 0.0, 0
	for i := 0; i < f.Len(); i++ {
		n := vector.Norm(f.Vector(i))
		lo, hi = math.Min(lo, n), math.Max(hi, n)
		if n == 0 {
			zero++
		}
	}
	_, _ = fmt.Fprintf(stdout, "lengths %.6f to %.6f, %d all zero\n", lo, hi, zero)
	if *index == "" {
		return 0
	}
	start := time.Now()
	h, err := vector.BuildHNSW(f, vector.HNSWConfig{M: *m, EfConstruction: *efc, Seed: vector.DefaultHNSWConfig.Seed})
	if err == nil && *int8s {
		err = h.Quantize()
	}
	if err == nil {
		err = vector.SaveHNSW(*index, h)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "concordance vectors: %v\n", err)
		return 1
	}
	kind := "float32"
	if *int8s {
		kind = "int8"
	}
	_, _ = fmt.Fprintf(stdout, "indexed %d vectors as %s in %s, %d bytes of vectors, saved to %s\n",
		h.Len(), kind, time.Since(start).Round(time.Millisecond), h.VectorBytes(), *index)
	return 0
}
