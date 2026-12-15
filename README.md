# Concordance

A search engine over English Wikipedia, written in Go with a little Python. It ranks results by keyword match (BM25) and by meaning (vector embeddings), then blends the two. Every core piece, from the wikitext cleaner to the inverted index and the HNSW vector index, is written from scratch. The full spec is in [docs/SPEC.md](docs/SPEC.md); the step-by-step plan is in [docs/ROADMAP.md](docs/ROADMAP.md).

## What works today

- `ingest/`: a streaming reader for MediaWiki XML dumps, plain or `.bz2`. It hands over one page at a time, so memory stays flat on a dump of any size, and `ReadArticles` skips redirects and non-article namespaces. Tested on a small fixture in the dump's format; an integration test on a real Simple English Wikipedia sample comes with the download script.

- `ingest.Clean`: turns wikitext into plain text for indexing. It drops templates, references, tables, comments, files and categories, keeps the visible text of links, strips formatting, and skips end sections such as References and External links.

The index, search and serving are not written yet.

## Running the tests

Requires Go 1.24 or newer.

```sh
go test -race ./...
golangci-lint run ./...   # optional locally; CI runs it on every push
```

## Progress

- [ ] 1. Foundations: CI, streaming dump reader, wikitext cleaner
- [ ] 2. Text analysis: tokenizer, stopwords, Porter stemmer
- [ ] 3. First index: single segment, varint postings, BM25, CLI
- [ ] 4. Real index: segments, merging, mmap, phrases, query parser, snippets
- [ ] 5. Speed: WAND and block-max WAND
- [ ] 6. Meaning-based search: embeddings, HNSW, hybrid fusion, Natural Questions eval
- [ ] 7. Serving: HTTP API, demo page, load generator
- [ ] 8. Full English Wikipedia (run locally)
