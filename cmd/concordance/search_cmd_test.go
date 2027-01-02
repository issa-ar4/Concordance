package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// buildFromMini runs ingest and index on the test dump and returns the index
// path.
func buildFromMini(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	recs, idx := filepath.Join(dir, "records.jsonl"), filepath.Join(dir, "wiki.cncd")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"ingest", "-dump", "testdata/mini.xml.bz2", "-out", recs}, &stdout, &stderr); code != 0 {
		t.Fatalf("ingest exit %d: %s", code, stderr.String())
	}
	stderr.Reset()
	if code := run([]string{"index", "-in", recs, "-out", idx}, &stdout, &stderr); code != 0 {
		t.Fatalf("index exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "indexed 3 articles") {
		t.Fatalf("index summary = %q", stderr.String())
	}
	return idx
}

func TestSearchEndToEnd(t *testing.T) {
	idx := buildFromMini(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"search", "-index", idx, "-k", "5", "closest", "planet"}, &stdout, &stderr); code != 0 {
		t.Fatalf("search exit %d: %s", code, stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "Mercury (planet)") ||
		!strings.Contains(lines[0], "https://simple.wikipedia.org/wiki/Mercury_%28planet%29") {
		t.Fatalf("output = %q", stdout.String())
	}
	// The second line is the snippet, with the query's words marked.
	if !strings.Contains(lines[1], "[planet]") || !strings.Contains(lines[1], "[closest]") {
		t.Fatalf("snippet = %q", lines[1])
	}
	if !strings.Contains(stderr.String(), "1 results in") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestSearchJSONOutput(t *testing.T) {
	idx := buildFromMini(t)
	var stdout, stderr bytes.Buffer
	// "April" is in the April article's title and text, and in no other.
	if code := run([]string{"search", "-index", idx, "-json", "april", "rock"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var got []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("bad JSON %q: %v", line, err)
		}
		got = append(got, m)
	}
	if len(got) != 2 {
		t.Fatalf("got %d results: %v", len(got), got)
	}
	titles := map[any]bool{got[0]["title"]: true, got[1]["title"]: true}
	if !titles["April"] || !titles["AC/DC"] {
		t.Fatalf("titles = %v, want April and AC/DC", titles)
	}
	if got[0]["rank"] != float64(1) || got[0]["score"].(float64) < got[1]["score"].(float64) {
		t.Fatalf("results out of order: %v", got)
	}
}

func TestSearchNoResults(t *testing.T) {
	idx := buildFromMini(t)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"search", "-index", idx, "zebra"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "0 results") {
		t.Fatalf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func TestSearchAndIndexUsageErrors(t *testing.T) {
	idx := buildFromMini(t)
	for _, args := range [][]string{
		{"search"},
		{"search", "-index", idx},
		{"search", "-index", idx, "-k", "0", "x"},
		{"search", "-index", idx, "-b", "2", "x"},
		{"index"},
		{"index", "-out", "x", "extra"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) exit %d, want 2", args, code)
		}
	}
}

func TestSearchMissingOrBadIndex(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.cncd")
	if err := os.WriteFile(bad, []byte("not an index"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "missing.cncd"), bad} {
		var stdout, stderr bytes.Buffer
		if code := run([]string{"search", "-index", path, "x"}, &stdout, &stderr); code != 1 {
			t.Errorf("%s: exit %d, want 1", path, code)
		}
		if !strings.Contains(stderr.String(), filepath.Base(path)) {
			t.Errorf("%s: error doesn't name the file: %q", path, stderr.String())
		}
	}
}

func TestIndexRejectsBadRecords(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"broken.jsonl":   `{"doc_id": 1, "title": "A", "text": "x"}` + "\n{not json\n",
		"negative.jsonl": `{"doc_id": -4, "title": "A", "text": "x"}` + "\n",
		"repeat.jsonl":   `{"doc_id": 1, "text": "x"}` + "\n" + `{"doc_id": 1, "text": "y"}` + "\n",
	} {
		in := filepath.Join(dir, name)
		if err := os.WriteFile(in, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, name+".cncd")
		var stdout, stderr bytes.Buffer
		if code := run([]string{"index", "-in", in, "-out", out}, &stdout, &stderr); code != 1 {
			t.Errorf("%s: exit %d, want 1 (%s)", name, code, stderr.String())
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: an index file was written anyway", name)
		}
	}
}

func TestIndexWritesSegmentsAndSearchReadsThem(t *testing.T) {
	dir := t.TempDir()
	recs := filepath.Join(dir, "records.jsonl")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"ingest", "-dump", "testdata/mini.xml.bz2", "-out", recs}, &stdout, &stderr); code != 0 {
		t.Fatalf("ingest exit %d: %s", code, stderr.String())
	}
	search := func(idx string) string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := run([]string{"search", "-index", idx, "-json", "planet", "rock", "sun"}, &out, &errs); code != 0 {
			t.Fatalf("search exit %d: %s", code, errs.String())
		}
		return out.String()
	}
	one, split := filepath.Join(dir, "one"), filepath.Join(dir, "split")
	for _, c := range []struct {
		out   string
		flush string
		want  string
	}{
		{one, "100", "into 1 segments [3]"},
		{split, "1", "into 3 segments [1 1 1]"},
	} {
		stderr.Reset()
		if code := run([]string{"index", "-in", recs, "-out", c.out, "-flush", c.flush}, &stdout, &stderr); code != 0 {
			t.Fatalf("index exit %d: %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), c.want) {
			t.Fatalf("index summary = %q, want %q", stderr.String(), c.want)
		}
	}
	if a, b := search(one), search(split); a != b || a == "" {
		t.Fatalf("one segment and three segments disagree:\n%s\n%s", a, b)
	}
	stderr.Reset()
	if code := run([]string{"index", "-in", recs, "-out", one}, &stdout, &stderr); code != 1 {
		t.Fatalf("indexing into an existing directory: exit %d, want 1", code)
	}
}

func TestSearchBooleanAndPhraseFromTheCommandLine(t *testing.T) {
	idx := buildFromMini(t)
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{"-snippet", "0", "planet", "-mercury"}, 0},
		{[]string{"-snippet", "0", "planet", "AND", "closest"}, 1},
		{[]string{"-snippet", "0", `"closest to the sun"`}, 1},
	} {
		var stdout, stderr bytes.Buffer
		args := append([]string{"search", "-index", idx}, c.args...)
		if code := run(args, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit %d: %s", c.args, code, stderr.String())
		}
		got := 0
		if out := strings.TrimSpace(stdout.String()); out != "" {
			got = len(strings.Split(out, "\n"))
		}
		if got != c.want {
			t.Fatalf("%v: %d results, want %d: %q", c.args, got, c.want, stdout.String())
		}
	}
}

func TestEvalOnTheMiniDump(t *testing.T) {
	idx := buildFromMini(t)
	results := filepath.Join(t.TempDir(), "RESULTS.md")
	var out, errOut bytes.Buffer
	args := []string{"eval", "-index", idx, "-questions", "testdata/mini_questions.tsv", "-record", "Mini", "-results", results}
	if code := run(args, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	// Mercury (element) isn't in the mini dump, so three of four are scored,
	// and BM25 finds all three at rank 1.
	if !strings.Contains(errOut.String(), "4 questions, 3 with their article in the index, scoring 3") {
		t.Fatalf("stderr %q", errOut.String())
	}
	if !strings.Contains(out.String(), "| bm25 | 3 | 1.0000 | 1.0000 |") {
		t.Fatalf("stdout %q", out.String())
	}
	b, err := os.ReadFile(results)
	if err != nil || !strings.Contains(string(b), "## Mini") {
		t.Fatalf("results file: %q %v", b, err)
	}

	// -prepare writes one embed.py record per scored question, in order.
	prep := filepath.Join(t.TempDir(), "questions.jsonl")
	out.Reset()
	errOut.Reset()
	if code := run([]string{"eval", "-index", idx, "-questions", "testdata/mini_questions.tsv", "-prepare", prep}, &out, &errOut); code != 0 {
		t.Fatalf("prepare exit %d: %s", code, errOut.String())
	}
	data, _ := os.ReadFile(prep)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	var first struct {
		DocID int    `json:"doc_id"`
		Title string `json:"title"`
	}
	if len(lines) != 3 || json.Unmarshal([]byte(lines[0]), &first) != nil || first.DocID != 0 || first.Title != "what is the closest planet to the sun" {
		t.Fatalf("prepared records %q", data)
	}

	// Vectors that don't line up with the questions are refused.
	vecFile := filepath.Join(t.TempDir(), "q.vec")
	if err := os.WriteFile(vecFile, mustReadFile(t, "../../vector/testdata/mini.vec"), 0o644); err != nil {
		t.Fatal(err)
	}
	hnsw := filepath.Join(t.TempDir(), "a.hnsw")
	if code := run([]string{"vectors", "-in", "../../vector/testdata/mini.vec", "-index", hnsw}, &out, &errOut); code != 0 {
		t.Fatal(errOut.String())
	}
	errOut.Reset()
	if code := run([]string{"eval", "-index", idx, "-questions", "testdata/mini_questions.tsv", "-vectors", hnsw, "-query-vectors", vecFile}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "doesn't come from -prepare") {
		t.Fatalf("mismatched query vectors: exit %d, %q", code, errOut.String())
	}
	if code := run([]string{"eval", "-index", idx, "-questions", "testdata/mini_questions.tsv", "-vectors", hnsw}, &out, &errOut); code != 2 {
		t.Fatalf("-vectors without -query-vectors: exit %d", code)
	}
}

func mustReadFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
