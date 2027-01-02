# Concordance

A search engine over English Wikipedia, written in Go with a little Python. It ranks results by keyword match (BM25) and by meaning (vector embeddings), then blends the two. Every core piece, from the wikitext cleaner to the inverted index and the HNSW vector index, is written from scratch. The full spec is in [docs/SPEC.md](docs/SPEC.md); the step-by-step plan is in [docs/ROADMAP.md](docs/ROADMAP.md).

## What works today

- `ingest/`: a streaming reader for MediaWiki XML dumps, plain or `.bz2`. It hands over one page at a time, so memory stays flat on a dump of any size, and `ReadArticles` skips redirects and non-article namespaces. Tested on small fixtures in the dump's format.

- `ingest.Clean`: turns wikitext into plain text for indexing. It drops templates, references, tables, comments, files and categories, keeps the visible text of links, strips formatting, and skips end sections such as References and External links.

- `ingest.ReadRecords`: the two together. It skips disambiguation pages and pages that clean to nothing, and turns every other article into a `(doc_id, title, url, text)` record. The doc ID is the page's own ID from the dump, so it stays the same across rebuilds.

- `concordance ingest`: writes those records as JSON lines and prints how many pages it kept and why it skipped the rest.

- `analysis/`: splits text into terms the index will store. It lowercases, removes accents, unifies Unicode look-alikes, keeps forms like "3.14", "U.S." and "don't" whole, and drops a short list of stopwords while keeping word positions for phrase queries. It then reduces each English word to its Porter stem, so "connected", "connecting" and "connection" all match. The stemmer is written by hand and gives the published answer for all 42,603 words of the reference vocabulary. The same analyzer runs on articles and on queries, so "Soren" finds "Søren".

- `index/`: the in-memory inverted index. A builder takes analyzed articles and, for every term, records which articles contain it and at which word positions. Each postings list is stored compactly: article numbers and positions are written as the gaps between them, in a variable-length byte code written by hand, so most numbers take one byte. A sorted term dictionary finds a term's list by binary search and also gives prefix ranges. It also keeps each article's title and URL to show in results, and indexes the title with the text.

- Segment files: `index.WriteSegment` saves a whole index to one file and `index.ReadSegment` loads it back. The file holds the term dictionary (front-coded, so neighbouring terms like "comput" and "computer" share their common start), the postings, each article's ID and length, and the stored title and URL. A checksum covers the whole file, and writes go to a temporary file that is synced and renamed into place, so a crash never leaves half a segment. Tests flip every single byte of a segment and check each change is caught.

- `search/` and the `index` and `search` commands: BM25 ranking with adjustable `k1` and `b`, and a hand-written min-heap that keeps the best k results without sorting every match. Scores are checked against the formula worked out by hand, and the heap against a full sort on random data with many ties.

- Multiple segments: `index.Writer` buffers articles in memory and writes them out as a new segment file every 10,000 articles (`-flush`). A small `segments.json` manifest lists the live segments and is replaced atomically, so a crash leaves the old index or the new one. As segments pile up, a tiered merge policy combines every 10 neighbouring segments of similar size (`-merge-factor`), which keeps the count near the logarithm of the index size. Search scores across all segments with statistics summed over the whole index. Tests check that merging three segments gives a file byte for byte identical to indexing everything at once, and that any split scores every query exactly like a single segment.

- Phrase queries: words in double quotes must appear in that order. Every posting already stores the positions of its term in the article, and the analyzer keeps a gap where it drops a stopword, so "tower of london" matches "the Tower of London" but not "Tower London". A phrase is found by walking its terms' postings together and comparing positions only in articles that hold every word, and it is scored like one term whose frequency is the number of times the phrase occurs. A test checks phrase matching against a brute-force scan of 200 random articles.

- Query language and snippets: words, "quoted phrases", AND, OR (also what a space means), a minus sign to exclude a word, phrase or group, and parentheses. AND binds tighter than OR, as in most search engines, and only capitalized AND and OR are operators. A query parses into a small tree of term, phrase and boolean nodes that is evaluated per segment. Each result comes with a snippet: the 30-word window of the article holding the most distinct query words, with those words marked (`[planet]` in the terminal, byte ranges in `-json` output so a web page can bold them). Matching is done after stemming, so a query for "planet" marks "planets". To make snippets possible, segments now keep each article's text too, decoded only for the results shown.

- Memory-mapped reads and background merging: segments are opened with `mmap`, so the postings, which are most of an index, are read from disk only as queries touch them. Merges run on a background goroutine while new documents keep arriving. An `index.Reader` hands out views of the segments live at one moment, counts who is using each segment, and unmaps it only after every view holding it is released, so a merge that deletes a segment file never pulls it out from under a running query. Tests search continuously while 300 documents are added and merged, and check the result matches indexing everything at once; a merge that fails leaves the index whole and reports the error.

```sh
concordance ingest -dump simplewiki-latest-pages-articles.xml.bz2 -out records.jsonl
concordance index -in records.jsonl -out wiki-index      # a directory of segments
concordance search -index wiki-index -k 10 "closest planet to the sun"
concordance search -index wiki-index '"tower of london" history'   # a phrase plus a loose word
concordance search -index wiki-index '(mercury OR venus) AND atmosphere -probe'
```

- WAND: a query of plain words skips documents that can't make the top k. Each term's highest possible score in a segment is worked out once and cached; with the k-th best score so far as a threshold, the postings lists jump past every document whose terms together couldn't beat it, and only the rest are scored. Results are identical to scoring everything, down to the last bit of every score, which a test checks over 150 queries on a corpus split into five segments. Phrases, AND and exclusions still score every match.
- Latency benchmark: `bench/latency` times queries with WAND and without, checks both return the same results for every query, and records p50, p95, p99 and mean latency in [bench/RESULTS.md](bench/RESULTS.md):

```sh
go run ./bench/latency -synthetic                      # 200,000 synthetic documents
go run ./bench/latency -index wiki-index -queries queries.txt
```

On the synthetic corpus WAND scores about 1,400 documents per query instead of 24,600 and cuts mean latency from 2.79 ms to 0.42 ms (p99 from 21.4 ms to 2.4 ms). The synthetic corpus stands in for Wikipedia, whose dump the build machine can't download; the Simple English Wikipedia run is listed in RESULTS.md to do on a local machine.

- Block-packed postings: each term's postings are stored in blocks of 128 documents. A block's document gaps and frequencies are packed at the bit width its largest value needs, and positions follow in their own section so queries that don't need them never decode them. A skip table in front gives each block's last document, so jumping ahead skips whole blocks without decoding them. It also gives each block's impacts: the (frequency, length) pairs that no other document in the block beats on both, from which the block's highest possible BM25 score follows exactly for any k1 and b. On the synthetic corpus the postings shrank from 70.1 MB to 56.9 MB. A fuzz test feeds the decoder arbitrary bytes.
- Block-max WAND: after WAND picks a pivot document, the block bounds of the terms involved are added up. If they can't beat the k-th score, every cursor jumps past the end of the shortest of those blocks at once. Results are still identical to scoring everything, which tests check against plain WAND and the exhaustive path.

With blocks, plain WAND got faster on its own, from 0.42 ms to 0.19 ms mean, because each jump skips whole blocks. Block-max WAND scores 40% fewer documents than plain WAND (809 against 1,357 per query) but takes about the same time on this corpus, 0.18 ms, with p95 8% lower. Every synthetic document is random words, so block maxima sit close to the whole-segment maxima and there is little to skip; real text, where a few documents are far more relevant than the rest, is where the block bounds should pay. The Wikipedia run will tell.

- Embeddings: `scripts/embed.py` reads the records from `concordance ingest` and embeds each article's title plus its first paragraph with sentence-transformers (all-MiniLM-L6-v2 by default, 384 numbers per article, scaled to length 1 so a dot product is the cosine similarity). It writes them to one vector file in a single pass: a header with the model name and dimension, one record per article (doc ID, then the vector), and the count and a CRC-32 at the end. `vector.ReadFile` reads it back in Go and checks the checksum, that the sizes add up, that no doc ID repeats and that every number is finite. `concordance vectors` prints a file's model, size and range of vector lengths.

```sh
pip install -r scripts/requirements.txt
python scripts/embed.py --in data/simplewiki.jsonl --out data/simplewiki.vec
go run ./cmd/concordance vectors -in data/simplewiki.vec
```

The script was tested on a three-article sample with `--model hashing`, a stand-in encoder that only needs Python's standard library and knows shared words but not meaning. The build machine can't download the real model, so the MiniLM run over Simple English Wikipedia is a local step, like the other Wikipedia runs. Tests check that Go reads the script's output and writes it back byte for byte, that rerunning the script reproduces the committed sample file, that the embedded text stops at the first blank line and is cut at a word boundary, that a failed run leaves no file behind, and that damaging any single bit or cutting the file short is caught.

- HNSW vector index: `vector.HNSW` is a hierarchical navigable small world graph, written from the 2018 paper. Each vector is a node on the bottom layer and on a random number of sparser layers above it, linked to up to 16 near neighbours per layer (32 on the bottom one). A search walks greedily down from the top layer, then on the bottom layer keeps the `ef` closest nodes found and keeps expanding them until nothing closer turns up; a bigger `ef` finds more of the true nearest neighbours for more work. Vectors are scaled to length 1, so scores are cosine similarities. Neighbours are chosen with the paper's heuristic, which spreads a node's links across directions instead of spending them all inside one cluster. Tests check recall@10 against exact search rising with `ef` (0.98 at 64, 1.00 at 256 on clustered test vectors), exact results on a small index, link limits and that every node can be reached from the entry point, identical results from the same seed, cosine scores worked out by hand, and searches running while vectors are still being added.
- Saving the index and int8 vectors: `vector.SaveHNSW` writes the whole graph, vectors and links, to one file with a CRC-32 at the end, through a temporary file that is synced and renamed into place, and `LoadHNSW` reads it back, checking that every link points at a real node on a layer that node is on. Loading takes a fraction of a second where building takes minutes. `Quantize` replaces the stored vectors with one signed byte per number, each dimension with its own range learned from the vectors, so they take a quarter of the memory; searches then score from the bytes directly, with the query's part of the arithmetic worked out once per query. `concordance vectors -in FILE -index OUT [-int8]` builds and saves an index. Tests check a saved index answers every query exactly as the original and takes new vectors after loading, an empty index round-trips, a flipped byte, a cut-off file, a bad header, a link to a node that doesn't exist and trailing bytes are all rejected, the quantizer is never off by more than half a step, and on 4,000 clustered 64-number vectors the int8 index finds 96% of the true top 10 at `ef` 100, against 97% for float vectors, in 25% of the memory.
- Hybrid ranking: `hybrid.Fuse` blends result lists by reciprocal rank fusion, scoring each article by the sum of weight / (60 + rank) over the lists it is in. It uses ranks only, since BM25 scores and cosine similarities are on scales that don't add up, and `hybrid.Engine` runs a query in `bm25`, `vector` or `hybrid` mode, taking the top 100 of each list for fusion and reporting each hit's rank in both, with titles for vector-only hits looked up by article ID. The weights are tunable. With the usual constant of 60, though, a weight has to be very uneven to beat an article both lists agree on: three times the BM25 weight still doesn't lift BM25's first result over the article second in both lists. The query's vector comes from the same model as the articles', supplied by the caller. Tests work the scores out by hand, check ties go to the better best rank and then the lower ID, that weights and the constant move the order as the arithmetic says, and run all three modes on a small index where the vector list finds an article about felines that never says "cat".
- Evaluation: `concordance eval` scores each mode on questions whose answering article is in the index. It reads Google's Natural Questions, which pair real search queries with the Wikipedia article a person judged to answer them (gzipped JSON lines, taking the title from `document_title` or from the article URL), or a hand-written `question<TAB>title` file. Titles are matched the way Wikipedia compares them: NFC, underscores as spaces and the first letter's case ignored. Each question has one right article, so it reports Recall@10, the share of questions whose article is in the top 10, and MRR@10, the mean of 1/rank with 0 below 10, and counts separately the questions whose article the index lacks, since Simple English Wikipedia lacks many of them. For the vector and hybrid modes, `-prepare` writes the questions in the format `scripts/embed.py` reads, so they are embedded by the same model as the articles, and the run then loads the article index and the question vectors. `eval/testdata/simplewiki.tsv` holds 25 hand-written questions on well-known topics, a sanity check any working mode should mostly pass. Tests check both readers (plain and gzipped, both URL forms, lines skipped for missing fields), title normalisation, the metrics worked out by hand on a four-article index where only the vector list can answer "king of the jungle", and the command end to end on the test dump.

```sh
go run ./bench/hnsw -synthetic
go run ./bench/hnsw -vectors data/simplewiki.vec    # the MiniLM vectors, once embedded
```

On 50,000 synthetic vectors of 384 numbers, an exact search over all of them takes 34 ms, and HNSW finds 99.7% of the true top 10 in 0.36 ms at `ef` 40 (96.8% in 0.27 ms at `ef` 20). Building the index took 81 seconds on one core. The synthetic vectors sit in tight clusters, which makes the search easier than real embeddings will; the run on the MiniLM vectors is the number to trust. The table is in [bench/RESULTS.md](bench/RESULTS.md).

Serving is not written yet.


```sh
concordance eval -index wiki-index -questions eval/testdata/simplewiki.tsv
concordance eval -index wiki-index -questions nq-dev.jsonl.gz -prepare nq-questions.jsonl
python scripts/embed.py --in nq-questions.jsonl --out nq-questions.vec
concordance vectors -in simplewiki.vec -index simplewiki.hnsw
concordance eval -index wiki-index -questions nq-dev.jsonl.gz -vectors simplewiki.hnsw -query-vectors nq-questions.vec -record "Natural Questions dev, Simple English Wikipedia"
```

The scores need the Wikipedia index and the Natural Questions dev set, neither of which the build machine can download, so they are a local run, listed in [bench/RESULTS.md](bench/RESULTS.md). The spec asks that if hybrid doesn't beat BM25, this README says so and why; that waits for the numbers.

## Getting the data

```sh
scripts/download-simplewiki.sh   # about 300 MB into data/, resumes if interrupted
go run ./cmd/concordance ingest \
  -dump data/simplewiki-latest-pages-articles-multistream.xml.bz2 \
  -out data/simplewiki.jsonl
```

`-base-url` changes the prefix of article URLs, for example to `https://en.wikipedia.org/wiki/` for the full English dump. The script is tested against a local copy of a small dump (set `DUMP_URL` to point it elsewhere); the full download is run locally.

## Running the tests

Requires Go 1.24 or newer.

```sh
go test -race ./...
golangci-lint run ./...   # optional locally; CI runs it on every push
```

## Progress

- [x] 1. Foundations: CI, streaming dump reader, wikitext cleaner
- [x] 2. Text analysis: tokenizer, stopwords, Porter stemmer
- [x] 3. First index: single segment, varint postings, BM25, CLI
- [x] 4. Real index: segments, merging, mmap, phrases, query parser, snippets
- [x] 5. Speed: WAND and block-max WAND
- [x] 6. Meaning-based search: embeddings, HNSW, hybrid fusion, Natural Questions eval
- [ ] 7. Serving: HTTP API, demo page, load generator
- [ ] 8. Full English Wikipedia (run locally)
