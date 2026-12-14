package ingest

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func collect(t *testing.T, read func(io.Reader, func(Page) error) error, r io.Reader) []Page {
	t.Helper()
	var got []Page
	if err := read(r, func(p Page) error { got = append(got, p); return nil }); err != nil {
		t.Fatal(err)
	}
	return got
}

func openSample(t *testing.T, name string) io.Reader {
	t.Helper()
	r, c, err := OpenDump("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return r
}

func TestReadPagesReturnsEveryPage(t *testing.T) {
	pages := collect(t, ReadPages, openSample(t, "sample.xml"))
	if len(pages) != 4 {
		t.Fatalf("got %d pages, want 4", len(pages))
	}
	april := pages[0]
	if april.ID != 1 || april.NS != 0 || april.Title != "April" || april.Redirect {
		t.Fatalf("unexpected first page: %+v", april)
	}
	// Entities are decoded and the page id is not confused with the
	// revision or contributor ids nested inside it.
	if !strings.Contains(april.Text, "year & has 30 days") {
		t.Fatalf("text not decoded: %q", april.Text)
	}
	if !pages[2].Redirect {
		t.Fatal("redirect page not flagged")
	}
	if pages[1].NS != 1 {
		t.Fatalf("talk page namespace = %d, want 1", pages[1].NS)
	}
}

func TestReadArticlesSkipsRedirectsAndOtherNamespaces(t *testing.T) {
	pages := collect(t, ReadArticles, openSample(t, "sample.xml"))
	var titles []string
	for _, p := range pages {
		titles = append(titles, p.Title)
	}
	if strings.Join(titles, ",") != "April,Mathematics" {
		t.Fatalf("got titles %v", titles)
	}
}

func TestBzip2DumpMatchesPlain(t *testing.T) {
	plain := collect(t, ReadPages, openSample(t, "sample.xml"))
	packed := collect(t, ReadPages, openSample(t, "sample.xml.bz2"))
	if len(plain) != len(packed) {
		t.Fatalf("plain %d pages, bz2 %d pages", len(plain), len(packed))
	}
	for i := range plain {
		if plain[i] != packed[i] {
			t.Fatalf("page %d differs: %+v vs %+v", i, plain[i], packed[i])
		}
	}
}

func TestCallbackErrorStopsReading(t *testing.T) {
	stop := errors.New("stop")
	n := 0
	err := ReadPages(openSample(t, "sample.xml"), func(Page) error {
		n++
		return stop
	})
	if !errors.Is(err, stop) || n != 1 {
		t.Fatalf("err=%v after %d pages", err, n)
	}
}

func TestMalformedXMLIsAnError(t *testing.T) {
	err := ReadPages(strings.NewReader("<mediawiki><page><title>x</title>"), func(Page) error { return nil })
	if err == nil {
		t.Fatal("expected an error for truncated XML")
	}
}

func TestOpenDumpMissingFile(t *testing.T) {
	if _, _, err := OpenDump("testdata/does-not-exist.xml"); err == nil {
		t.Fatal("expected an error")
	}
}

// A dump with many pages streams through without holding them all.
func TestManyPagesStream(t *testing.T) {
	var b strings.Builder
	b.WriteString("<mediawiki>")
	for i := 0; i < 5000; i++ {
		b.WriteString("<page><title>T</title><ns>0</ns><id>7</id><revision><text>body</text></revision></page>")
	}
	b.WriteString("</mediawiki>")
	count := 0
	if err := ReadArticles(strings.NewReader(b.String()), func(Page) error { count++; return nil }); err != nil {
		t.Fatal(err)
	}
	if count != 5000 {
		t.Fatalf("got %d pages", count)
	}
}
