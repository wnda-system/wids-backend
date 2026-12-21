#!/usr/bin/env bash
# Back up the database and evidence files of the running stack.
# Usage (from this folder):  ./backup.sh [output-dir]
# Produces <output-dir>/wids-<timestamp>.dump and wids-<timestamp>-blobs.tar.gz.
# Copy them OFF this machine: a backup on the same disk is not a backup.
set -euo pipefail
cd "$(dirname "$0")"

out="${1:-./backups}"
mkdir -p "$out"
out="$(cd "$out" && pwd)"
ts="$(date +%Y%m%d-%H%M%S)"
project="$(docker compose config --format json | sed -n 's/^ *"name": *"\([^"]*\)".*/\1/p' | head -1)"

echo "Dumping database..."
docker compose exec -T postgres pg_dump -U wids -d wids -Fc > "$out/wids-$ts.dump"

echo "Archiving evidence files..."
MSYS_NO_PATHCONV=1 docker run --rm \
  -v "${project}_blobs:/data:ro" -v "$out:/backup" \
  alpine tar czf "/backup/wids-$ts-blobs.tar.gz" -C /data .

echo "Done: $out/wids-$ts.dump, $out/wids-$ts-blobs.tar.gz"
