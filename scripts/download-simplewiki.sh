#!/usr/bin/env bash
# Download the latest Simple English Wikipedia articles dump into data/.
#
#   scripts/download-simplewiki.sh            # saves data/simplewiki-latest-pages-articles-multistream.xml.bz2
#   DATA_DIR=/mnt/big scripts/download-simplewiki.sh
#
# A partial download resumes where it stopped. The file is about 300 MB.
set -euo pipefail

FILE="simplewiki-latest-pages-articles-multistream.xml.bz2"
URL="${DUMP_URL:-https://dumps.wikimedia.org/simplewiki/latest/$FILE}"
DATA_DIR="${DATA_DIR:-data}"
DEST="$DATA_DIR/$FILE"

mkdir -p "$DATA_DIR"
echo "downloading $URL"
# -C - resumes a partial file. curl exits 33 when the server can't resume
# because the file is already complete, so treat that as success.
curl --fail --location --retry 3 -C - -o "$DEST.part" "$URL" || {
	status=$?
	[ "$status" -eq 33 ] || exit "$status"
}

echo "checking the bzip2 stream"
if ! bzip2 -tq "$DEST.part"; then
	# Start over next time instead of resuming onto a bad file.
	rm -f "$DEST.part"
	echo "download is corrupt; removed it, run the script again" >&2
	exit 1
fi
mv "$DEST.part" "$DEST"

echo "saved $DEST ($(du -h "$DEST" | cut -f1))"
echo "next: go run ./cmd/concordance ingest -dump $DEST -out $DATA_DIR/simplewiki.jsonl"
