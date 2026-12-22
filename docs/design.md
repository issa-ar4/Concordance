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

## Records (`ingest/record.go`)

A disambiguation page is a list of links to other articles, and indexing it would put a page with no content of its own near the top of many searches. `IsDisambiguation` catches them by the templates editors put on them (`{{disambiguation}}`, `{{disambig}}`, `{{dab}}`, `{{hndis}}`, `{{geodis}}` and a few others, in any letter case) and by titles ending in "(disambiguation)". The template must close or take parameters right after its name, so `{{Disambiguation needed}}`, which marks an ambiguous link inside a normal article, doesn't count.

Each kept article becomes a record with the page ID as `doc_id`, the title, a URL and the cleaned text. URLs follow MediaWiki: spaces become underscores and the rest is percent-encoded, so "AC/DC" becomes `AC%2FDC`. Pages whose text is empty after cleaning, usually stubs that hold only templates, are dropped and counted.

`concordance ingest` writes records as JSON lines, one article per line, through a 1 MB buffer. JSON lines can be streamed by the indexer later without loading the file, and they are easy to inspect with standard tools. The run ends with a one-line count of kept and skipped pages.

## Text analysis (`analysis/`)

- **One analyzer for documents and queries.** Whatever turns an article into terms also turns a query into terms, so a query matches no matter how it's typed. `Analyzer.Analyze` is that single entry point.
- **Splitting.** A token is a run of letters and digits. Hyphens and other punctuation split, which lets "state-of-the-art" match a search for "art". Three written forms stay whole because splitting them loses the meaning: contractions ("don't" to "dont", and a trailing "'s" is dropped as a possessive), numbers with a decimal point or thousands comma ("3.14", "1,000" to "1000"), and acronyms of single letters with periods ("U.S.A." to "usa").
- **Normalization.** Each token goes through Unicode NFKC, so ligatures, full-width characters and similar look-alikes become plain letters. It is then lowercased and its accents are removed: decomposing with NFD splits "é" into "e" plus an accent mark, which is dropped. A short table handles letters whose accent isn't a separate mark (ø, ł, ß, æ). The Unicode normalization tables come from `golang.org/x/text`. Those tables are data, not tokenizing logic, so using them keeps to the "build from scratch" rule; the splitting and folding rules are all here.
- **Scripts without spaces.** Chinese and Japanese characters are each their own token. That makes CJK search work at a basic level without a dictionary; proper word segmentation is out of scope for an English index.
- **Overlong tokens.** Tokens over 64 characters are dropped. On Wikipedia these are nearly always leftovers like long URLs, and they would only grow the term dictionary.
- **Stopwords.** The list is about 40 words that appear in almost every article (the, of, and, is…). BM25 gives them almost no weight, yet their postings lists would be the biggest in the index. Words that change a query's meaning, such as "who", "when" and "not", stay in. A dropped stopword keeps its position, so "Tower of London" is stored with "tower" and "london" two positions apart, and phrase queries can still tell it from "Tower London".
- **Stemming.** After stopwords are dropped, each term made only of the letters a to z is reduced to its Porter stem ("rivers" to "river", "generalizations" to "gener"). Numbers, words that kept an apostrophe and other scripts are left as they are, since the rules only know English suffixes. Stopwords are matched before stemming, on the word as written. `Analyzer{NoStem: true}` turns stemming off.
- **Which Porter.** `Stem` is the 1980 algorithm exactly as published, with its five steps and the measure *m* of consonant-vowel runs. It does not add the tweaks found in some later versions, such as leaving words of one or two letters alone or the extra "logi" rule. The test checks every word of the reference vocabulary from the Snowball project (42,603 words, gzipped in `analysis/testdata/` with its BSD licence) against the published stems, plus the worked examples from the paper.
- **Offsets.** Each token keeps its byte range in the original text, for highlighting snippets later.

## In-memory index (`index/`)

- **Document numbers.** The builder numbers articles 0, 1, 2… in the order they arrive and keeps each article's own page ID beside its number. Page IDs from the dump are large and not in order; dense numbers in arrival order make every postings list sorted as it is built and keep the gaps between neighbours small.
- **Varints.** Every number in a postings list is written in LEB128: seven bits per byte, low bits first, with the top bit set on every byte but the last. Values below 128 take one byte and values below 16,384 take two. The decoder rejects input that runs out mid-number or needs more than 64 bits, and tests check known byte patterns (300 is `ac 02`) and 10,000 random values.
- **Postings format.** A list is its length, then for each document the gap from the previous document number, the term's frequency there, and its positions as gaps from the previous position. A common term in many nearby articles then costs about one byte per number; the test with 1,000 postings of three positions each comes to 5 bytes a posting, where plain 32-bit numbers would take 20. Block packing with skip data, which lets a query jump ahead without decoding everything, comes with WAND in milestone 5.
- **Positions are stored.** Phrase queries need them, and the analyzer's positions already leave a gap where a stopword was dropped, so "Tower of London" can be told from "Tower London".
- **Strict decoding.** `PostingsReader` decodes one document at a time, as queries will read it. Corrupt input is reported, never trusted: a document or position gap of zero, a frequency of zero, a count larger than the bytes could hold, or bytes left over all return `ErrCorrupt`. A fuzz test feeds the decoder random bytes and checks it never panics and that anything it accepts encodes back to a valid list.
- **Term dictionary.** Terms are sorted, each with its document frequency, total frequency and the offset and length of its postings in one shared byte slice. Lookups are a binary search, and terms with a shared prefix sit together, which the on-disk format and prefix queries will both use. A test checks that the offsets cover the postings bytes exactly, with no gaps or overlaps.
- **Document lengths.** Each article's length is the number of terms indexed, not counting stopwords, which is what BM25 will normalize by. The index also keeps the total, for the average length.

## Segment files (`index/segment.go`)

- **One file per segment.** A header (magic and format version), then five sections back to back: the term dictionary, the postings, a document table (external ID and length), the stored fields (title and URL), and a fixed-width table of where each document's stored fields start. A fixed-size footer at the end records where every section begins and how long it is, the term and document counts and the total length, followed by a CRC-32C of everything before it and the magic again. A reader finds everything from the footer without scanning.
- **Front-coded dictionary.** Sorted terms share long prefixes, so each is stored as the length it shares with the previous term plus the rest. Postings offsets aren't stored at all: each list starts where the previous one ends, so only lengths are written. A test with six "comput…" words checks the dictionary comes out smaller than the raw terms.
- **Stored fields.** Each article's title and URL, returned with results. The title is also indexed, ahead of the text, so an article can be found by its own name. The start table gives random access to any document's fields, which result pages need.
- **Never trust the file.** Reading checks the magic at both ends, the version, the checksum, that the sections sit exactly back to back between header and footer, and then everything that decodes: terms strictly increasing, every count non-zero and consistent, postings sizes adding up to the postings section, document lengths adding up to the recorded total, and no bytes left over anywhere. Tests flip every single byte of a segment, truncate it at many points, and tamper with footer values while recomputing the checksum; all are refused. A fuzz test feeds random bytes, both raw and with a valid checksum, and checks the reader never panics.
- **Crash-safe writes.** `WriteSegment` writes a temporary file in the target directory, calls fsync, renames it over the target and syncs the directory, so a crash leaves the old file or the new one and never a partial one. Segments are immutable once written; merging later writes new ones.
- **Loading.** For now `ReadSegment` reads the whole file into memory and the postings are used in place. Memory mapping comes in step 10.

## BM25 and top-k (`search/`)

- **Scoring.** Okapi BM25. A term's weight is its IDF, `ln(1 + (N - df + 0.5) / (df + 0.5))`, the form Lucene uses: rare terms count more, and the 1 inside the log keeps a term found in every article from going negative. That is multiplied by `tf * (k1 + 1) / (tf + k1 * (1 - b + b * len / avgLen))`. `k1` (default 1.2) makes repeated occurrences count less and less, and `b` (default 0.75) discounts long articles, which mention more terms by chance. Both are flags on the `search` command. Tests check single terms and whole queries against the formula by hand, and check the limits: `b = 0` ignores length, `k1 = 0` ignores frequency.
- **Queries.** The query goes through the same analyzer as the articles, so case, accents and word endings match. Any article holding at least one query term is a candidate, and its score is the sum over the distinct query terms it holds; typing a word twice doesn't double it. AND, OR, exclusion and phrases come with the query parser in milestone 4.
- **Top k.** A binary min-heap, written by hand, holds the best k hits so far with the weakest at the root. A new hit only has to beat the root to get in, so most candidates are turned away after one comparison and memory stays at k entries. Ties go to the lower document number so results repeat exactly. A test compares the heap against a full sort on 200 random inputs with few distinct scores, and the heap exposes its current threshold for WAND to use later.
- **This is the simple version.** Scores are accumulated term by term into a map, visiting every article that contains any query term. That is fine for Simple English Wikipedia; WAND and block-max WAND in milestone 5 skip articles that can't reach the top k.
- **CLI.** `concordance index` reads the JSON-lines records and writes one segment file; `concordance search` loads it and prints rank, title, score and URL, or JSON lines with `-json`, plus the query time. An end-to-end test runs ingest, index and search on the small test dump.

## Segments and merging (`index/writer.go`, `index/merge.go`)

- **Why segments.** Building one index in memory needs memory for every postings list at once, and changing it means rewriting all of it. Instead the writer fills a buffer, writes it out as an immutable segment, and starts a fresh buffer. Old segments are never edited, only merged into new ones, which keeps writes simple and crash-safe. This is how Lucene works.
- **The manifest is the commit point.** `segments.json` names the live segments, oldest first. A flush or merge writes the new segment file first, then replaces the manifest (temporary file, fsync, rename, directory fsync), and only then deletes the segments it replaced. A crash before the rename leaves the old manifest and an orphan file; a crash after leaves the new manifest and old files. Either way the manifest describes a complete index, and opening the writer deletes any file it doesn't list.
- **Merging keeps document order.** A merge concatenates its segments' documents in order and walks the sorted term dictionaries together with one cursor per segment, decoding one term's postings at a time and shifting document numbers by each segment's offset. Since only neighbouring segments merge, document numbers stay in the order articles were added. A test checks that merging segments gives exactly the bytes that indexing everything at once does.
- **The tiered policy.** A segment's tier is how many times the merge factor its size is over the flush size: a fresh flush is tier 0, ten flushes merged are tier 1. When ten neighbouring segments share a tier they merge into one of the next tier. The segment list then behaves like a counter in base ten, so an index of N articles has about log10(N / 10,000) tiers with at most nine segments each, and each article is rewritten once per tier. Merging only neighbours is simpler than Lucene's TieredMergePolicy, which can pick any segments of similar size, and keeps document order.
- **Scoring across segments.** BM25 needs the number of documents, the average length and each term's document frequency. The searcher sums all three over every segment before scoring, so an article scores the same however the index is split. A test indexes the same articles into one segment and into six and compares every score exactly.
- **Merging runs in the foreground for now.** `Flush` merges before it returns. Step 10 moves merging to a background goroutine and reads segments through memory mapping.
