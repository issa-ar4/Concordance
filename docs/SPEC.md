# Concordance spec

Copied from Issa's "Build specs for four resume projects" doc (2026-12-14).

## Search engine over English Wikipedia (Go, plus a little Python)

Concordance indexes every article in English Wikipedia and answers queries in milliseconds. It ranks results two ways, by keyword match (BM25) and by meaning (vector embeddings), then blends the two lists. It's served through an HTTP API and a minimal web page.

**Stack.** Go for the indexer, query engine and server. Python only for the offline step that turns article text into embedding vectors, using sentence-transformers with a small model such as all-MiniLM-L6-v2.

**Build from scratch.** Wikitext cleaning, the tokenizer and stemmer, the inverted index file format, postings compression, segment merging, BM25 scoring, top-k retrieval with WAND, phrase queries, the HNSW vector index and result fusion. No Lucene, Bleve, Tantivy, FAISS or hnswlib.

**Data.** Develop against the Simple English Wikipedia dump, which is small enough to rebuild quickly. Switch to the full English dump (`enwiki-latest-pages-articles-multistream.xml.bz2` from dumps.wikimedia.org) only in the scale-up phase. Skip redirects, disambiguation pages and non-article namespaces.

## Architecture

- `ingest/`: a streaming bz2 and XML reader that never loads the whole dump into memory. Converts wikitext to plain text by stripping templates, references, tables and markup. Outputs (docID, title, url, text) records.
- `analysis/`: tokenizer (Unicode normalization, lowercasing, splitting), stopword list, and a Porter stemmer written by hand and tested against the reference word list.
- `index/`: a segment-based inverted index in the style of Lucene. An in-memory buffer flushes to immutable on-disk segments. Each segment has a sorted term dictionary, postings with delta and varint encoding (block-packed later), term positions for phrase queries, per-document lengths and stored fields. Segments merge in the background and are read through memory mapping.
- `search/`: a query parser (terms, "quoted phrases", AND, OR, -exclusion), BM25 scoring with configurable k1 and b, top-k with a min-heap, then WAND and block-max WAND to skip documents that can't make the top k. Snippets with the query terms highlighted.
- `vector/`: an HNSW index (insert, search with an ef parameter, save and load) with int8 scalar quantization to cut memory. Each article's embedding comes from its title plus first paragraph, produced by `scripts/embed.py`.
- `hybrid/`: reciprocal rank fusion of the BM25 and vector result lists, with tunable weights.
- `server/`: a JSON API at `/search?q=&k=&mode=bm25|vector|hybrid`, health and metrics endpoints, and one static HTML page for demos.

**Evaluation.** Use Google's Natural Questions dataset, which pairs real search questions with the Wikipedia article that answers them. Match those articles to your index by title and report Recall@10 and MRR@10 for BM25, vector and hybrid modes. Add a small hand-written query set for sanity checks.

## Milestones

1. Foundations: repo layout, CI, the streaming dump reader and wikitext cleaner, tested on Simple English Wikipedia.
2. Text analysis: tokenizer, stopwords and the Porter stemmer, with tests.
3. First index: a single-segment inverted index, term dictionary, varint postings, BM25 search and a CLI to run queries.
4. Real index: multiple segments, a merge policy, memory-mapped reads, positions and phrase queries, the full query parser and snippets.
5. Speed: WAND, then block-max WAND, with a latency benchmark before and after each.
6. Meaning-based search: the embed script, HNSW with quantization, hybrid fusion and the Natural Questions evaluation harness.
7. Serving: the HTTP server and demo page, plus a load generator measuring p50, p95 and p99 latency at several concurrency levels.
8. Full scale **[Run locally]**: index all of English Wikipedia. Record index build time, index size compared with the raw text, query latency under load and the evaluation scores in `bench/RESULTS.md`.

**Done means.** All of English Wikipedia is indexed and searchable, rebuilt from the dump with one command. The evaluation compares all three modes, and if hybrid doesn't beat BM25, the README says so and explains why. p99 latency under load is measured and recorded.

**Out of scope.** Web crawling, a distributed index, personalization. Spelling correction is an optional stretch goal.
