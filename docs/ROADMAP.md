# Concordance roadmap

Milestones from docs/SPEC.md split into one step per day, 2026-12-14 to 2027-01-08. A run does the earliest unticked step dated today or earlier, keeps the tests green, ticks it here, and pushes to `main`. See docs/RULES.md.

`[Run locally]` steps: write the scripts and instructions, test them on a small sample, and stop there.

- [x] 2026-12-14 · M1 · Go module, CI (lint + tests), README, design notes, and the streaming bz2 + XML page reader with namespace and redirect filtering
- [ ] 2026-12-15 · M1 · Wikitext cleaner: templates, references, tables, links and markup
- [ ] 2026-12-16 · M1 · Disambiguation skip, (docID, title, url, text) records, `concordance ingest` CLI, Simple English download script; integration test
- [ ] 2026-12-17 · M2 · Tokenizer (Unicode normalization, lowercasing, splitting) and stopword list
- [ ] 2026-12-18 · M2 · Hand-written Porter stemmer tested against the reference word list
- [ ] 2026-12-19 · M3 · In-memory inverted index builder, term dictionary, delta + varint postings encode/decode
- [ ] 2026-12-20 · M3 · Single-segment file format: write and read, document lengths, stored fields
- [ ] 2026-12-21 · M3 · BM25 scoring, top-k min-heap and a `concordance search` CLI
- [ ] 2026-12-22 · M4 · Multiple segments: buffer flush and a tiered merge policy
- [ ] 2026-12-23 · M4 · Memory-mapped segment reads and background merging
- [ ] 2026-12-24 · M4 · Term positions and phrase queries
- [ ] 2026-12-25 · M4 · Full query parser (terms, phrases, AND, OR, -exclusion) and highlighted snippets
- [ ] 2026-12-26 · M5 · Latency benchmark harness, then WAND, with before/after numbers
- [ ] 2026-12-27 · M5 · Block-max WAND with block-packed postings, with before/after numbers
- [ ] 2026-12-28 · M6 · `scripts/embed.py` (sentence-transformers) and the vector file format; test on a small sample
- [ ] 2026-12-29 · M6 · HNSW insert and search with an ef parameter
- [ ] 2026-12-30 · M6 · HNSW save/load and int8 scalar quantization, recall vs exact search tests
- [ ] 2026-12-31 · M6 · Hybrid reciprocal rank fusion with tunable weights
- [ ] 2027-01-01 · M6 · Natural Questions evaluation harness (Recall@10, MRR@10) and a hand-written query set
- [ ] 2027-01-02 · M7 · HTTP server: `/search`, health and metrics endpoints
- [ ] 2027-01-03 · M7 · Static demo page
- [ ] 2027-01-04 · M7 · Load generator measuring p50, p95, p99 at several concurrency levels
- [ ] 2027-01-05 · M8 · [Run locally] One-command full English Wikipedia build script; test on a small sample
- [ ] 2027-01-06 · M8 · [Run locally] Scripts that record build time, index size, latency and eval scores to bench/RESULTS.md; test on a small sample
- [ ] 2027-01-07 · -- · Hardening: performance fixes and test gaps
- [ ] 2027-01-08 · -- · Final pass: README, design notes, results instructions (no invented numbers)
