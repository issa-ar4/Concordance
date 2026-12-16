package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/issa-ar4/concordance/ingest"
)

// readRecords parses JSON lines back into records.
func readRecords(t *testing.T, data []byte) []ingest.Record {
	t.Helper()
	var recs []ingest.Record
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var r ingest.Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad JSON line %q: %v", sc.Text(), err)
		}
		recs = append(recs, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return recs
}

// TestIngestEndToEnd runs the CLI on a compressed dump with one page of
// every kind and checks the records that come out.
func TestIngestEndToEnd(t *testing.T) {
	for _, dump := range []string{"testdata/mini.xml.bz2", "testdata/mini.xml"} {
		t.Run(filepath.Base(dump), func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "records.jsonl")
			var stdout, stderr bytes.Buffer
			if code := run([]string{"ingest", "-dump", dump, "-out", out}, &stdout, &stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("unexpected stdout: %q", stdout.String())
			}
			summary := "pages 7, records 3, skipped: 1 non-article, 1 redirects, 1 disambiguation, 1 empty"
			if !strings.Contains(stderr.String(), summary) {
				t.Errorf("summary = %q, want it to contain %q", stderr.String(), summary)
			}

			data, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			recs := readRecords(t, data)
			want := []ingest.Record{
				{
					DocID: 1, Title: "April", URL: "https://simple.wikipedia.org/wiki/April",
					Text: "April is the fourth month of the year in the Gregorian calendar. It has 30 days.\n\n" +
						"Events\nEaster often falls in April.",
				},
				{
					DocID: 5, Title: "Mercury (planet)", URL: "https://simple.wikipedia.org/wiki/Mercury_%28planet%29",
					Text: "Mercury is the smallest planet in the Solar System and the closest to the Sun.",
				},
				{
					DocID: 7, Title: "AC/DC", URL: "https://simple.wikipedia.org/wiki/AC%2FDC",
					Text: "AC/DC is a rock band from Australia.",
				},
			}
			if len(recs) != len(want) {
				t.Fatalf("got %d records, want %d: %+v", len(recs), len(want), recs)
			}
			for i := range want {
				if recs[i] != want[i] {
					t.Errorf("record %d:\n got %+v\nwant %+v", i, recs[i], want[i])
				}
			}
		})
	}
}

func TestIngestToStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	args := []string{"ingest", "-dump", "testdata/mini.xml", "-base-url", "https://en.wikipedia.org/wiki/"}
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	recs := readRecords(t, stdout.Bytes())
	if len(recs) != 3 || recs[0].URL != "https://en.wikipedia.org/wiki/April" {
		t.Fatalf("got %+v", recs)
	}
}

func TestUsageErrors(t *testing.T) {
	cases := [][]string{
		nil,
		{"search"},
		{"ingest"},
		{"ingest", "-dump", "x.xml", "extra"},
		{"ingest", "-nope"},
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Errorf("run(%q) = %d, want 2", args, code)
		}
		if stderr.Len() == 0 {
			t.Errorf("run(%q) printed no usage", args)
		}
	}
}

func TestIngestMissingDump(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"ingest", "-dump", "testdata/missing.xml"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "missing.xml") {
		t.Errorf("error does not name the file: %q", stderr.String())
	}
}
