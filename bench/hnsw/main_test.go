package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyntheticRunRecords(t *testing.T) {
	results := filepath.Join(t.TempDir(), "RESULTS.md")
	var out bytes.Buffer
	err := run([]string{"-synthetic", "-n", "500", "-dim", "16", "-clusters", "5", "-queries", "20", "-ef", "10,50", "-record", "Smoke", "-results", results}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "| 50 | ") {
		t.Fatalf("no row for ef=50:\n%s", out.String())
	}
	b, _ := os.ReadFile(results)
	if !strings.Contains(string(b), "## Smoke") {
		t.Fatal("nothing recorded")
	}
}

func TestVectorFileRun(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"-vectors", "../../vector/testdata/mini.vec", "-queries", "1", "-ef", "5"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "2 indexed, last 1 held out") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
	if err := run([]string{"-vectors", "../../vector/testdata/mini.vec", "-queries", "3"}, &out); err == nil {
		t.Fatal("holding out every vector was accepted")
	}
	if err := run([]string{}, &out); err == nil {
		t.Fatal("no data source accepted")
	}
}
