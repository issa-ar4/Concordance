# Concordance design notes

Plain-language reasons for the main decisions. Each entry is updated in the same commit as the change it explains.

## Reading the dump (`ingest/`)

The full English dump is over 20 GB compressed and roughly five times that unpacked, so nothing may hold the whole file in memory.

**Token-by-token XML, one page at a time.** The reader uses Go's streaming XML decoder and only materialises a `<page>` element once it reaches one, then hands it to a callback and forgets it. Memory use is bounded by the largest single article, not by the dump.

**Callback instead of returning a slice.** A callback lets the caller decide what to keep (later, the indexer will tokenise and drop the text straight away) and lets it stop early by returning an error.

**Decompress on the fly.** `.bz2` files go through the standard library's bzip2 reader, so the dump never has to be unpacked on disk. That matters on a machine with limited disk. bzip2 decoding is single-threaded and slow; if it becomes the bottleneck at full scale, the multistream dump's index file allows decoding blocks in parallel, which is a change to make then, with a measurement.

**Filtering is separate from reading.** `ReadPages` returns everything; `ReadArticles` applies the article rule (main namespace, not a redirect). Disambiguation pages need the wikitext to detect, so that filter lives with the cleaner.

## Cleaning wikitext (`ingest/clean.go`)

Wikitext is not a regular language: templates nest inside templates, links nest inside file captions, and tables nest inside tables. A full parser would be a project of its own, and search does not need a faithful rendering, only the words a reader sees in the prose.

**Fixed order of passes.** Comments go first, so markup inside them never counts. Then references and other tags whose content is not prose (math, galleries). Then templates, then tables, then links, then everything line-based. Each pass can assume the earlier kinds of markup are gone, which keeps every pass simple.

**Nesting by counting, not regular expressions.** Templates, tables and links are matched with a depth counter. A regular expression cannot balance `{{outer|{{inner}}}}`, and getting that wrong leaves half an infobox in the text. Unclosed markup runs to the end of the text for templates (as MediaWiki shows it) and is kept as plain text for links.

**Templates are dropped entirely.** Most templates are infoboxes, navigation boxes, citation helpers and maintenance tags, none of which is prose. A few produce visible words (unit conversions, dates), and those words are lost. Expanding templates would mean reimplementing MediaWiki's template engine and fetching every template's source, which is far out of proportion for a few words per article.

**End sections are skipped.** References, External links, See also and similar sections are lists of titles and URLs. Indexing them would make an article match words it is not about. Simple English Wikipedia calls its external links section "Other websites", so that name is on the list too. A skipped section ends at the next heading of the same or a higher level, so a later real section still gets indexed.

**Link text, not link targets.** `[[Northern Hemisphere|the north]]` becomes "the north", which is what the reader sees. Link trails work for free: `[[bus]]es` becomes "buses". Category, file and interlanguage links show no text in the article, so they disappear.
