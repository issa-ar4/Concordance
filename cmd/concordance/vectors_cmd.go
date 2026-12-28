package main

import (
	"flag"
	"fmt"
	"io"
	"math"

	"github.com/issa-ar4/concordance/vector"
)

func runVectors(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vectors", flag.ContinueOnError)
	fs.SetOutput(stderr)
	in := fs.String("in", "", "vector file written by scripts/embed.py")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *in == "" || fs.NArg() > 0 {
		_, _ = fmt.Fprintln(stderr, "usage: concordance vectors -in FILE")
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
	return 0
}
