package vector

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sample(t *testing.T, n, dim int, seed int64) *File {
	t.Helper()
	r := rand.New(rand.NewSource(seed))
	f := &File{Model: "test-model", Dim: dim}
	for i := 0; i < n; i++ {
		vec := make([]float32, dim)
		for j := range vec {
			vec[j] = float32(r.NormFloat64())
		}
		if err := f.Add(int64(r.Intn(1<<40))-(1<<39), vec); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestRoundTrip(t *testing.T) {
	for _, n := range []int{0, 1, 50} {
		f := sample(t, n, 7, int64(n))
		path := filepath.Join(t.TempDir(), "v.vec")
		if err := WriteFile(path, f); err != nil {
			t.Fatal(err)
		}
		got, err := ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Model != f.Model || got.Dim != f.Dim || got.Len() != n {
			t.Fatalf("n=%d: read %q dim %d len %d", n, got.Model, got.Dim, got.Len())
		}
		if n > 0 && (!reflect.DeepEqual(got.IDs, f.IDs) || !reflect.DeepEqual(got.Vectors, f.Vectors)) {
			t.Fatalf("n=%d: contents changed in a round trip", n)
		}
	}
}

func TestEveryDamagedByteIsCaught(t *testing.T) {
	b, err := sample(t, 3, 4, 1).Encode()
	if err != nil {
		t.Fatal(err)
	}
	for i := range b {
		for _, bit := range []byte{0x01, 0x80} {
			d := append([]byte(nil), b...)
			d[i] ^= bit
			if _, err := Decode(d); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("flipping bit %#x of byte %d went unnoticed: %v", bit, i, err)
			}
		}
	}
	for n := 0; n < len(b); n++ {
		if _, err := Decode(b[:n]); !errors.Is(err, ErrCorrupt) {
			t.Fatalf("a file cut to %d of %d bytes was accepted", n, len(b))
		}
	}
}

// resign rewrites the checksum, to test the checks behind it.
func resign(b []byte) []byte {
	body := len(b) - 4
	out := append([]byte(nil), b[:body]...)
	return binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(out))
}

func TestChecksBehindTheChecksum(t *testing.T) {
	f := &File{Model: "m", Dim: 2}
	_ = f.Add(1, []float32{1, 0})
	_ = f.Add(1, []float32{0, 1})
	b, _ := f.Encode()
	if _, err := Decode(b); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate doc: %v", err)
	}

	f = &File{Model: "m", Dim: 2}
	_ = f.Add(1, []float32{float32(math.NaN()), 0})
	b, _ = f.Encode()
	if _, err := Decode(b); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "non-finite") {
		t.Fatalf("NaN: %v", err)
	}

	f = &File{Model: "m", Dim: 2}
	_ = f.Add(1, []float32{1, 0})
	b, _ = f.Encode()
	v2 := append([]byte(nil), b...)
	v2[8] = 2
	if _, err := Decode(resign(v2)); !errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "version") {
		t.Fatalf("version 2: %v", err)
	}
	huge := append([]byte(nil), b...)
	huge[14] = 0xff
	if _, err := Decode(resign(huge)); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("huge dimension: %v", err)
	}
	if err := f.Add(2, []float32{1}); err == nil {
		t.Fatal("a vector of the wrong length was added")
	}
}

// The fixture was written by scripts/embed.py with the hashing encoder from
// the three articles in testdata/mini.jsonl. Go has to read Python's bytes,
// and writing what it read has to give the same bytes back.
func TestReadsWhatThePythonScriptWrites(t *testing.T) {
	want, err := os.ReadFile("testdata/mini.vec")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Decode(want)
	if err != nil {
		t.Fatal(err)
	}
	if f.Model != "hashing" || f.Dim != 384 || !reflect.DeepEqual(f.IDs, []int64{1, 5, 7}) {
		t.Fatalf("model %q dim %d ids %v", f.Model, f.Dim, f.IDs)
	}
	for i := range f.IDs {
		if n := Norm(f.Vector(i)); math.Abs(n-1) > 1e-6 {
			t.Fatalf("doc %d has length %v, want 1", f.IDs[i], n)
		}
	}
	got, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("Go's encoding of the fixture differs from Python's bytes")
	}
}

func python(t *testing.T) string {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	return py
}

// Running the script on the sample again gives the fixture byte for byte,
// so the fixture can't drift from what the script does.
func TestScriptReproducesTheFixture(t *testing.T) {
	py := python(t)
	out := filepath.Join(t.TempDir(), "mini.vec")
	cmd := exec.Command(py, "../scripts/embed.py", "--in", "testdata/mini.jsonl", "--out", out, "--model", "hashing", "--batch", "2")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("embed.py: %v\n%s", err, msg)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile("testdata/mini.vec")
	if !bytes.Equal(got, want) {
		t.Fatal("embed.py no longer reproduces testdata/mini.vec")
	}
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("embed.py left its temporary file behind")
	}
}

// Each article is embedded from its title and its first paragraph only.
func TestScriptEmbedsTitleAndFirstParagraph(t *testing.T) {
	py := python(t)
	in := filepath.Join(t.TempDir(), "in.jsonl")
	long := strings.Repeat("word ", 400)
	recs := []map[string]any{
		{"doc_id": 1, "title": "April", "text": "April is a month.\n\nEvents\nEaster often falls in April."},
		{"doc_id": 2, "title": "Empty", "text": ""},
		{"doc_id": 3, "title": "Long", "text": long},
	}
	var lines []string
	for _, r := range recs {
		b, _ := json.Marshal(r)
		lines = append(lines, string(b))
	}
	if err := os.WriteFile(in, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(py, "../scripts/embed.py", "--in", in, "--dry-run").Output()
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var r struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, r.Text)
	}
	if texts[0] != "April\nApril is a month." {
		t.Errorf("first article embedded from %q", texts[0])
	}
	if texts[1] != "Empty" {
		t.Errorf("an empty article embedded from %q, want its title", texts[1])
	}
	if n := len(texts[2]); n > len("Long\n")+1000 || !strings.HasSuffix(texts[2], "word") {
		t.Errorf("a long paragraph wasn't cut at a word boundary under 1000 characters: %d bytes", n)
	}
}

func TestScriptRefusesDuplicateIDs(t *testing.T) {
	py := python(t)
	dir := t.TempDir()
	in := filepath.Join(dir, "in.jsonl")
	rec := `{"doc_id": 4, "title": "A", "text": "a"}` + "\n"
	if err := os.WriteFile(in, []byte(rec+rec), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "v.vec")
	if err := exec.Command(py, "../scripts/embed.py", "--in", in, "--out", out, "--model", "hashing").Run(); err == nil {
		t.Fatal("embed.py accepted a doc ID twice")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("a failed run left a vector file")
	}
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("a failed run left its temporary file")
	}
}
