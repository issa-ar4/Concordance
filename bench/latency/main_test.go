package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmallRunAndRecord(t *testing.T) {
	results := filepath.Join(t.TempDir(), "RESULTS.md")
	var out strings.Builder
	args := []string{"-synthetic", "-docs", "2000", "-vocab", "3000", "-mean-len", "40",
		"-per-segment", "700", "-n", "30", "-rounds", "1", "-record", "Smoke", "-results", results}
	if err := run(args, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"| exhaustive |", "| WAND |", "| block-max WAND |", "3 segment(s)", "Postings:"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	data, err := os.ReadFile(results)
	if err != nil || !strings.HasPrefix(string(data), "# Results") || !strings.Contains(string(data), "## Smoke") {
		t.Fatalf("results file: %v\n%s", err, data)
	}
}

func TestNeedsExactlyOneSource(t *testing.T) {
	for _, args := range [][]string{{}, {"-synthetic", "-index", "x"}, {"-index", "x"}} {
		if err := run(args, &strings.Builder{}); err == nil {
			t.Fatalf("%v: no error", args)
		}
	}
}

func TestShellJoin(t *testing.T) {
	got := shellJoin([]string{"-record", "A title, with spaces", "-n", "5", "it's"})
	want := `-record 'A title, with spaces' -n 5 'it'\''s'`
	if got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
