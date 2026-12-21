#!/usr/bin/env bash
# Restore a backup made by backup.sh into this stack. Existing data is replaced.
# Usage (from this folder):  ./restore.sh backups/wids-<timestamp>.dump
# The matching -blobs.tar.gz next to the dump is restored too, if present.
set -euo pipefail
cd "$(dirname "$0")"

dump="${1:?usage: ./restore.sh <file.dump>}"
dir="$(cd "$(dirname "$dump")" && pwd)"
base="$(basename "$dump" .dump)"
blobs="$dir/$base-blobs.tar.gz"
project="$(docker compose config --format json | sed -n 's/^ *"name": *"\([^"]*\)".*/\1/p' | head -1)"

read -r -p "This replaces all data in project '$project'. Type 'restore' to continue: " ok
[ "$ok" = "restore" ] || { echo "Cancelled."; exit 1; }

docker compose stop serve worker caddy
docker compose up -d postgres
until docker compose exec -T postgres pg_isready -U wids -d wids >/dev/null 2>&1; do sleep 1; done

echo "Restoring database..."
docker compose exec -T postgres pg_restore -U wids -d wids --clean --if-exists --no-owner < "$dir/$base.dump"

if [ -f "$blobs" ]; then
  echo "Restoring evidence files..."
  MSYS_NO_PATHCONV=1 docker run --rm \
    -v "${project}_blobs:/data" -v "$dir:/backup:ro" \
    alpine sh -c "rm -rf /data/* && tar xzf /backup/$base-blobs.tar.gz -C /data && chown -R 65532:65532 /data"
fi

docker compose up -d
echo "Restored from $dump"
