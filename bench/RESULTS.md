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

## Natural Questions evaluation, Simple English Wikipedia

Not run yet. It needs the Simple English Wikipedia index and MiniLM vectors above, and the Natural Questions dev set, none of which the build machine can download:

```sh
go run ./cmd/concordance eval -index wiki-index -questions eval/testdata/simplewiki.tsv -record "Hand-written questions, Simple English Wikipedia"
go run ./cmd/concordance eval -index wiki-index -questions nq-dev.jsonl.gz -prepare nq-questions.jsonl
python scripts/embed.py --in nq-questions.jsonl --out nq-questions.vec
go run ./cmd/concordance vectors -in simplewiki.vec -index simplewiki.hnsw
go run ./cmd/concordance eval -index wiki-index -questions nq-dev.jsonl.gz -vectors simplewiki.hnsw -query-vectors nq-questions.vec -record "Natural Questions dev, Simple English Wikipedia"
```

This note can be deleted once the sections are recorded.
## Query latency, block-max WAND against WAND and exhaustive, synthetic corpus of 200,000 documents

- Date: 2026-12-27 20:34 UTC
- Machine: linux/amd64; cpu Intel(R) Xeon(R) Processor @ 2.30GHz, 4 threads; ram 16 GiB; go1.24.7
- Command: `go run ./bench/latency -synthetic -record 'Query latency, block-max WAND against WAND and exhaustive, synthetic corpus of 200,000 documents'`
- Data: synthetic: 200000 documents of 120 words on average, 100000 distinct words (Zipf exponent 1.1), 4 segment(s), built in 10s
- Postings: 56.9 MB, block-packed with a skip table (segment format 3)
- Queries: 500, top 10 each, 3 timed rounds after one warm-up, one at a time

| mode | p50 (ms) | p95 (ms) | p99 (ms) | mean (ms) | documents scored per query |
|---|---|---|---|---|---|
| exhaustive | 1.285 | 10.080 | 21.046 | 2.759 | 24566 |
| WAND | 0.149 | 0.414 | 0.519 | 0.185 | 1357 |
| block-max WAND | 0.152 | 0.380 | 0.505 | 0.182 | 809 |

WAND's mean latency is 0.07x the exhaustive path's (14.9x faster). Block-max WAND's is 0.99x plain WAND's (1.0x faster) and 15.1x faster than exhaustive.

The step 13 run above was on the old varint postings (70.1 MB on this corpus); this one is on block-packed postings (56.9 MB). Plain WAND's mean went from 0.417 ms to 0.185 ms because skipping now jumps whole blocks. Block-max WAND scores 40% fewer documents than plain WAND but runs at about the same speed here, since block bounds on random-word documents sit close to the whole-segment bounds.

## HNSW, synthetic vectors, 50,000 x 384

- Date: 2026-12-29 20:28 UTC
- Machine: linux/amd64, 4 CPUs, go1.24.7; one query at a time on one goroutine
- Command: `go run ./bench/hnsw -synthetic -record HNSW, synthetic vectors, 50,000 x 384`
- Vectors: synthetic, 50000 vectors of 384 numbers around 200 random centres
- Index: M 16, ef construction 200; built in 80.8 s (619 vectors/s)
- Exact search over every vector: mean 33683 µs, p99 39989 µs per query

| ef | recall@10 | mean | p99 |
|---|---|---|---|
| 10 | 0.8592 | 219 µs | 416 µs |
| 20 | 0.9680 | 272 µs | 523 µs |
| 40 | 0.9970 | 362 µs | 734 µs |
| 80 | 0.9998 | 509 µs | 1017 µs |
| 160 | 1.0000 | 741 µs | 928 µs |
| 320 | 1.0000 | 1683 µs | 2297 µs |

