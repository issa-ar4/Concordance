# Results

Every number here was printed by a program in `bench/`. Newest runs go at the bottom.

## Query latency before and after WAND, synthetic corpus of 200,000 documents

- Date: 2026-12-26 20:28 UTC
- Machine: linux/amd64; cpu Intel(R) Xeon(R) Processor @ 2.30GHz, 4 threads; ram 16 GiB; go1.24.7
- Command: `go run ./bench/latency -synthetic -record 'Query latency before and after WAND, synthetic corpus of 200,000 documents'`
- Data: synthetic: 200000 documents of 120 words on average, 100000 distinct words (Zipf exponent 1.1), 4 segment(s), built in 8s
- Queries: 500, top 10 each, 3 timed rounds after one warm-up, one at a time

| mode | p50 (ms) | p95 (ms) | p99 (ms) | mean (ms) | documents scored per query |
|---|---|---|---|---|---|
| exhaustive | 1.318 | 10.234 | 21.388 | 2.786 | 24566 |
| WAND | 0.258 | 1.412 | 2.387 | 0.417 | 1357 |

WAND's mean latency is 0.15x the exhaustive path's (6.7x faster).

## Simple English Wikipedia latency

Not run yet. The build machine can't download from dumps.wikimedia.org, so this run has to happen on a local machine:

```sh
go run ./cmd/concordance ingest -dump simplewiki-latest-pages-articles.xml.bz2 -out simplewiki.jsonl
go run ./cmd/concordance index -in simplewiki.jsonl -out wiki-index
go run ./bench/latency -index wiki-index -queries queries.txt -record "Query latency before and after WAND, Simple English Wikipedia"
```

`queries.txt` holds one query per line. This note can be deleted once the section is recorded.
