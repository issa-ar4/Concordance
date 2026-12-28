package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVectorsSummary(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"vectors", "-in", "../../vector/testdata/mini.vec"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	want := "model hashing, 384 dimensions, 3 vectors\nlengths 1.000000 to 1.000000, 0 all zero\n"
	if out.String() != want {
		t.Fatalf("got\n%s\nwant\n%s", out.String(), want)
	}
}

func TestVectorsRejectsDamagedFile(t *testing.T) {
	b, err := os.ReadFile("../../vector/testdata/mini.vec")
	if err != nil {
		t.Fatal(err)
	}
	b[100] ^= 1
	path := filepath.Join(t.TempDir(), "bad.vec")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"vectors", "-in", path}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "checksum") {
		t.Fatalf("exit %d, stderr %q", code, errOut.String())
	}
	if code := run([]string{"vectors"}, &out, &errOut); code != 2 {
		t.Fatalf("no -in: exit %d, want 2", code)
	}
}
