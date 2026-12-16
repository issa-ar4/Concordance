package ingest

import (
	"errors"
	"strings"
	"testing"
)

func TestIsDisambiguation(t *testing.T) {
	cases := []struct {
		title, text string
		want        bool
	}{
		{"Mercury", "'''Mercury''' may mean:\n* [[Mercury (planet)]]\n{{disambig}}", true},
		{"Mercury", "{{Disambiguation}}", true},
		{"Mercury", "{{ disambiguation | date=May 2020 }}", true},
		{"Mercury", "{{dab}}", true},
		{"Smith", "{{hndis|Smith}}", true},
		{"Springfield", "{{geodis}}", true},
		{"Springfield", "{{Place name disambiguation}}", true},
		{"Mercury (disambiguation)", "list of links", true},
		{"Mercury (planet)", "{{Infobox planet}} Mercury is a planet.", false},
		{"Disambiguation", "'''Disambiguation''' means removing ambiguity.", false},
		{"Mercury", "{{Disambiguation needed}} text", false},
		{"Mercury", "{{distinguish|Mars}}", false},
	}
	for _, tc := range cases {
		if got := IsDisambiguation(tc.title, tc.text); got != tc.want {
			t.Errorf("IsDisambiguation(%q, %q) = %v, want %v", tc.title, tc.text, got, tc.want)
		}
	}
}

func TestArticleURL(t *testing.T) {
	cases := map[string]string{
		"April":             "https://simple.wikipedia.org/wiki/April",
		"New York City":     "https://simple.wikipedia.org/wiki/New_York_City",
		"AC/DC":             "https://simple.wikipedia.org/wiki/AC%2FDC",
		"Café":              "https://simple.wikipedia.org/wiki/Caf%C3%A9",
		"What? (song)":      "https://simple.wikipedia.org/wiki/What%3F_%28song%29",
		"C++ (programming)": "https://simple.wikipedia.org/wiki/C++_%28programming%29",
	}
	for title, want := range cases {
		if got := ArticleURL(DefaultBaseURL, title); got != want {
			t.Errorf("ArticleURL(%q) = %q, want %q", title, got, want)
		}
	}
}

const recordsDump = `<mediawiki>
  <page><title>April</title><ns>0</ns><id>1</id>
    <revision><text>'''April''' is the fourth [[month]].</text></revision></page>
  <page><title>Talk:April</title><ns>1</ns><id>2</id>
    <revision><text>Discussion</text></revision></page>
  <page><title>Apr</title><ns>0</ns><id>3</id><redirect title="April"/>
    <revision><text>#REDIRECT [[April]]</text></revision></page>
  <page><title>Mercury</title><ns>0</ns><id>4</id>
    <revision><text>Mercury may mean:
* [[Mercury (planet)]]
{{disambig}}</text></revision></page>
  <page><title>Stub</title><ns>0</ns><id>5</id>
    <revision><text>{{stub}}&lt;ref&gt;only a reference&lt;/ref&gt;</text></revision></page>
  <page><title>New York City</title><ns>0</ns><id>6</id>
    <revision><text>'''New York City''' is a city in [[New York (state)|New York]].</text></revision></page>
</mediawiki>`

func TestReadRecords(t *testing.T) {
	var got []Record
	st, err := ReadRecords(strings.NewReader(recordsDump), DefaultBaseURL, func(r Record) error {
		got = append(got, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{Pages: 6, NonArticle: 1, Redirects: 1, Disambiguation: 1, Empty: 1, Records: 2}
	if st != want {
		t.Fatalf("stats = %+v, want %+v", st, want)
	}
	wantRecs := []Record{
		{1, "April", DefaultBaseURL + "April", "April is the fourth month."},
		{6, "New York City", DefaultBaseURL + "New_York_City", "New York City is a city in New York."},
	}
	if len(got) != len(wantRecs) {
		t.Fatalf("got %d records, want %d: %+v", len(got), len(wantRecs), got)
	}
	for i := range wantRecs {
		if got[i] != wantRecs[i] {
			t.Errorf("record %d = %+v, want %+v", i, got[i], wantRecs[i])
		}
	}
}

func TestReadRecordsStopsOnCallbackError(t *testing.T) {
	stop := errors.New("stop")
	calls := 0
	st, err := ReadRecords(strings.NewReader(recordsDump), DefaultBaseURL, func(Record) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v, want %v", err, stop)
	}
	if calls != 1 || st.Pages != 1 {
		t.Fatalf("calls=%d pages=%d, want 1 and 1", calls, st.Pages)
	}
}
