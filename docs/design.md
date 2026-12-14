# Concordance design notes

Plain-language reasons for the main decisions. Each entry is updated in the same commit as the change it explains.

## Reading the dump (`ingest/`)

The full English dump is over 20 GB compressed and roughly five times that unpacked, so nothing may hold the whole file in memory.

**Token-by-token XML, one page at a time.** The reader uses Go's streaming XML decoder and only materialises a `<page>` element once it reaches one, then hands it to a callback and forgets it. Memory use is bounded by the largest single article, not by the dump.

**Callback instead of returning a slice.** A callback lets the caller decide what to keep (later, the indexer will tokenise and drop the text straight away) and lets it stop early by returning an error.

**Decompress on the fly.** `.bz2` files go through the standard library's bzip2 reader, so the dump never has to be unpacked on disk. That matters on a machine with limited disk. bzip2 decoding is single-threaded and slow; if it becomes the bottleneck at full scale, the multistream dump's index file allows decoding blocks in parallel, which is a change to make then, with a measurement.

**Filtering is separate from reading.** `ReadPages` returns everything; `ReadArticles` applies the article rule (main namespace, not a redirect). Disambiguation pages need the wikitext to detect, so that filter lives with the cleaner.
