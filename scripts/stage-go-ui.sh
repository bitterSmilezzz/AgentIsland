#!/bin/sh
# Stage the static UI into the desktop Go module so it can be embedded.
# The copy is gitignored; app/ui stays the single source of truth.

set -eu

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
SRC="$REPO/app/ui"
DST="$REPO/go-desktop/internal/uiassets/assets"

test -f "$SRC/index.html"
test ! -L "$DST"
rm -rf -- "$DST"
cp -R "$SRC" "$DST"
echo "staged $(find "$DST" -type f | wc -l | tr -d ' ') files into $DST"
