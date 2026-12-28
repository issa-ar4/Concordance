#!/usr/bin/env python3
"""Turn cleaned articles into embedding vectors for Concordance's vector index.

Reads the JSON-lines records that `concordance ingest` writes, embeds each
article's title plus its first paragraph, and writes one vector file in the
format that `vector.ReadFile` (vector/file.go) reads.

    pip install -r scripts/requirements.txt
    python scripts/embed.py --in records.jsonl --out vectors.vec

The default model is sentence-transformers/all-MiniLM-L6-v2 (384 dimensions).
`--model hashing` swaps in a feature-hashing encoder that needs nothing
beyond the standard library. It knows no meaning, only shared words, and
exists so tests and CI can check the pipeline and the file format without
downloading a model. `--dry-run` prints the text each article would be
embedded from and writes nothing.

Vector file layout, all integers little-endian:

    magic    8 bytes  b"CONCVEC\\x00"
    version  uint32   1
    dim      uint32   numbers per vector
    model    uint16 length, then that many bytes of UTF-8: the model's name
    records  count x (int64 doc_id, dim x float32)
    count    uint64   number of records
    crc      uint32   CRC-32 (IEEE, as zlib computes it) of every byte before it

The count sits at the end so the file can be written in one pass without
knowing how many articles there are. Records keep the input order; doc IDs
must be unique.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
import struct
import sys
import time
import zlib
from typing import Iterable, Iterator, Sequence

MAGIC = b"CONCVEC\x00"
VERSION = 1
DEFAULT_MODEL = "sentence-transformers/all-MiniLM-L6-v2"
HASHING_MODEL = "hashing"
HASHING_DIM = 384
# A first paragraph longer than this is cut at a word boundary. MiniLM reads
# at most 256 word pieces anyway, and shorter inputs embed faster.
MAX_PARAGRAPH_CHARS = 1000


def first_paragraph(text: str, limit: int = MAX_PARAGRAPH_CHARS) -> str:
    """The text up to the first blank line, which is how `ingest.Clean`
    separates paragraphs, cut to at most `limit` characters."""
    para = text.split("\n\n", 1)[0].strip()
    para = " ".join(para.split())
    if len(para) > limit:
        cut = para.rfind(" ", 0, limit + 1)
        para = para[: cut if cut > 0 else limit]
    return para


def embedding_text(record: dict) -> str:
    """What an article is embedded from: its title and first paragraph."""
    title = record["title"].strip()
    para = first_paragraph(record.get("text", ""))
    return f"{title}\n{para}" if para else title


def read_records(path: str, limit: int | None = None) -> Iterator[dict]:
    with open(path, encoding="utf-8") as f:
        for n, line in enumerate(f):
            if limit is not None and n >= limit:
                return
            if line.strip():
                yield json.loads(line)


class HashingEncoder:
    """Each lowercase word adds +1 or -1 to one of `dim` slots, chosen by a
    hash of the word; the sum is scaled to length 1. Deterministic on every
    machine and Python version."""

    def __init__(self, dim: int = HASHING_DIM):
        self.dim = dim
        self.name = HASHING_MODEL

    def encode(self, texts: Sequence[str]) -> list[bytes]:
        return [self._one(t) for t in texts]

    def _one(self, text: str) -> bytes:
        vec = [0.0] * self.dim
        word = []
        for ch in text.lower() + " ":
            if ch.isalnum():
                word.append(ch)
            elif word:
                h = int.from_bytes(
                    hashlib.blake2b("".join(word).encode(), digest_size=8).digest(), "little"
                )
                vec[h % self.dim] += 1.0 if (h >> 63) & 1 else -1.0
                word = []
        norm = math.sqrt(sum(v * v for v in vec))
        if norm > 0:
            vec = [v / norm for v in vec]
        return struct.pack(f"<{self.dim}f", *vec)


class SentenceTransformerEncoder:
    """Wraps a sentence-transformers model. Vectors are normalized to length
    1, so a dot product is the cosine similarity."""

    def __init__(self, name: str, device: str | None, batch_size: int):
        from sentence_transformers import SentenceTransformer  # imported here: optional

        self.model = SentenceTransformer(name, device=device)
        self.dim = self.model.get_sentence_embedding_dimension()
        self.name = name
        self.batch_size = batch_size

    def encode(self, texts: Sequence[str]) -> list[bytes]:
        vecs = self.model.encode(
            list(texts),
            batch_size=self.batch_size,
            normalize_embeddings=True,
            convert_to_numpy=True,
            show_progress_bar=False,
        )
        return [v.astype("<f4").tobytes() for v in vecs]


class VectorWriter:
    """Writes a vector file in one pass. The file appears under its final
    name only once it is complete and synced to disk."""

    def __init__(self, path: str, dim: int, model: str):
        name = model.encode("utf-8")
        if len(name) > 0xFFFF:
            raise ValueError("model name too long")
        self.path, self.dim = path, dim
        self.tmp = path + ".tmp"
        self.f = open(self.tmp, "wb")
        self.crc = 0
        self.count = 0
        self.seen: set[int] = set()
        self._write(MAGIC + struct.pack("<IIH", VERSION, dim, len(name)) + name)

    def _write(self, b: bytes) -> None:
        self.f.write(b)
        self.crc = zlib.crc32(b, self.crc)

    def add(self, doc_id: int, vec: bytes) -> None:
        if len(vec) != 4 * self.dim:
            raise ValueError(f"doc {doc_id}: vector has {len(vec) // 4} numbers, want {self.dim}")
        if doc_id in self.seen:
            raise ValueError(f"doc {doc_id} appears twice")
        self.seen.add(doc_id)
        self._write(struct.pack("<q", doc_id) + vec)
        self.count += 1

    def close(self) -> None:
        self._write(struct.pack("<Q", self.count))
        self.f.write(struct.pack("<I", self.crc & 0xFFFFFFFF))
        self.f.flush()
        os.fsync(self.f.fileno())
        self.f.close()
        os.replace(self.tmp, self.path)

    def abort(self) -> None:
        self.f.close()
        os.remove(self.tmp)


def batches(items: Iterable[dict], size: int) -> Iterator[list[dict]]:
    batch: list[dict] = []
    for item in items:
        batch.append(item)
        if len(batch) == size:
            yield batch
            batch = []
    if batch:
        yield batch


def main(argv: Sequence[str] | None = None) -> int:
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    p.add_argument("--in", dest="inp", required=True, help="records from `concordance ingest`")
    p.add_argument("--out", help="vector file to write")
    p.add_argument("--model", default=DEFAULT_MODEL, help=f"model name, or {HASHING_MODEL!r}")
    p.add_argument("--batch", type=int, default=256, help="articles per encode call")
    p.add_argument("--device", help="cpu, cuda or mps; the library picks if unset")
    p.add_argument("--limit", type=int, help="embed only the first N articles")
    p.add_argument("--dry-run", action="store_true", help="print the texts and write nothing")
    args = p.parse_args(argv)

    records = read_records(args.inp, args.limit)
    if args.dry_run:
        for r in records:
            print(json.dumps({"doc_id": r["doc_id"], "text": embedding_text(r)}, ensure_ascii=False))
        return 0
    if not args.out:
        p.error("--out is required unless --dry-run is set")

    if args.model == HASHING_MODEL:
        encoder = HashingEncoder()
    else:
        encoder = SentenceTransformerEncoder(args.model, args.device, args.batch)
    writer = VectorWriter(args.out, encoder.dim, encoder.name)
    start = time.monotonic()
    try:
        for batch in batches(records, args.batch):
            vecs = encoder.encode([embedding_text(r) for r in batch])
            for r, v in zip(batch, vecs):
                writer.add(int(r["doc_id"]), v)
            if writer.count % 10_000 < len(batch):
                rate = writer.count / max(time.monotonic() - start, 1e-9)
                print(f"{writer.count:,} articles, {rate:,.0f}/s", file=sys.stderr)
    except BaseException:
        writer.abort()
        raise
    writer.close()
    elapsed = time.monotonic() - start
    print(
        f"wrote {writer.count:,} vectors of {encoder.dim} numbers ({encoder.name}) "
        f"to {args.out} in {elapsed:.1f}s",
        file=sys.stderr,
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
