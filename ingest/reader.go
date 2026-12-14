// Package ingest streams articles out of a MediaWiki XML dump.
//
// The reader walks the XML one token at a time and hands each <page> to a
// callback as soon as it is complete, so memory use stays flat no matter how
// large the dump is.
package ingest

import (
	"bufio"
	"compress/bzip2"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
)

// Page is one <page> element from the dump, before any filtering.
type Page struct {
	ID       int64
	NS       int
	Title    string
	Redirect bool
	Text     string
}

// IsArticle reports whether the page is a real article: main namespace and
// not a redirect.
func (p Page) IsArticle() bool { return p.NS == 0 && !p.Redirect }

// rawPage mirrors the dump's XML for one page. Only the fields we use are
// listed; the decoder skips the rest.
type rawPage struct {
	Title    string    `xml:"title"`
	NS       int       `xml:"ns"`
	ID       int64     `xml:"id"`
	Redirect *struct{} `xml:"redirect"`
	Revision struct {
		Text string `xml:"text"`
	} `xml:"revision"`
}

// ReadPages decodes every <page> in r and calls fn for each, in order.
// It stops at the first error from the decoder or from fn.
func ReadPages(r io.Reader, fn func(Page) error) error {
	dec := xml.NewDecoder(r)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("ingest: reading dump: %w", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "page" {
			continue
		}
		var rp rawPage
		if err := dec.DecodeElement(&rp, &start); err != nil {
			return fmt.Errorf("ingest: decoding page: %w", err)
		}
		p := Page{
			ID:       rp.ID,
			NS:       rp.NS,
			Title:    rp.Title,
			Redirect: rp.Redirect != nil,
			Text:     rp.Revision.Text,
		}
		if err := fn(p); err != nil {
			return err
		}
	}
}

// ReadArticles is ReadPages restricted to main-namespace, non-redirect pages.
func ReadArticles(r io.Reader, fn func(Page) error) error {
	return ReadPages(r, func(p Page) error {
		if !p.IsArticle() {
			return nil
		}
		return fn(p)
	})
}

// OpenDump opens a dump file for streaming, decompressing it on the fly when
// the name ends in .bz2. Close the returned closer when done.
func OpenDump(path string) (io.Reader, io.Closer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	var r io.Reader = bufio.NewReaderSize(f, 1<<20)
	if strings.HasSuffix(path, ".bz2") {
		r = bzip2.NewReader(r)
	}
	return r, f, nil
}
