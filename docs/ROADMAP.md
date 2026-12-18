# Concordance roadmap

Milestones from docs/SPEC.md split into 26 steps, each sized for one run. A run does the next unticked step, keeps the tests green, ticks it here, and pushes to `main`. See docs/RULES.md.

`[Run locally]` steps: write the scripts and instructions, test them on a small sample, and stop there.

- [x] Step 1 · M1 · Go module, CI (lint + tests), README, design notes, and the streaming bz2 + XML page reader with namespace and redirect filtering
- [x] Step 2 · M1 · Wikitext cleaner: templates, references, tables, links and markup
- [x] Step 3 · M1 · Disambiguation skip, (docID, title, url, text) records, `concordance ingest` CLI, Simple English download script; integration test
- [x] Step 4 · M2 · Tokenizer (Unicode normalization, lowercasing, splitting) and stopword list
- [x] Step 5 · M2 · Hand-written Porter stemmer tested against the reference word list
- [ ] Step 6 · M3 · In-memory inverted index builder, term dictionary, delta + varint postings encode/decode
- [ ] Step 7 · M3 · Single-segment file format: write and read, document lengths, stored fields
- [ ] Step 8 · M3 · BM25 scoring, top-k min-heap and a `concordance search` CLI
- [ ] Step 9 · M4 · Multiple segments: buffer flush and a tiered merge policy
- [ ] Step 10 · M4 · Memory-mapped segment reads and background merging
- [ ] Step 11 · M4 · Term positions and phrase queries
- [ ] Step 12 · M4 · Full query parser (terms, phrases, AND, OR, -exclusion) and highlighted snippets
- [ ] Step 13 · M5 · Latency benchmark harness, then WAND, with before/after numbers
- [ ] Step 14 · M5 · Block-max WAND with block-packed postings, with before/after numbers
- [ ] Step 15 · M6 · `scripts/embed.py` (sentence-transformers) and the vector file format; test on a small sample
- [ ] Step 16 · M6 · HNSW insert and search with an ef parameter
- [ ] Step 17 · M6 · HNSW save/load and int8 scalar quantization, recall vs exact search tests
- [ ] Step 18 · M6 · Hybrid reciprocal rank fusion with tunable weights
- [ ] Step 19 · M6 · Natural Questions evaluation harness (Recall@10, MRR@10) and a hand-written query set
- [ ] Step 20 · M7 · HTTP server: `/search`, health and metrics endpoints
- [ ] Step 21 · M7 · Static demo page
- [ ] Step 22 · M7 · Load generator measuring p50, p95, p99 at several concurrency levels
- [ ] Step 23 · M8 · [Run locally] One-command full English Wikipedia build script; test on a small sample
- [ ] Step 24 · M8 · [Run locally] Scripts that record build time, index size, latency and eval scores to bench/RESULTS.md; test on a small sample
- [ ] Step 25 · -- · Hardening: performance fixes and test gaps
- [ ] Step 26 · -- · Final pass: README, design notes, results instructions (no invented numbers)
