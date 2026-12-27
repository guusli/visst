#!/bin/sh
# Backs up the database and .env; runs as the `backup` service of
# compose.example.yml. `create` makes a backup that is kept. Without arguments
# it makes one a day in a folder per weekday, so a week of them is kept.
set -eu
umask 077

backup() {
  target="/backups/$1"
  mkdir -p "$target"
  pg_dump --format=custom --file="$target/db.dump.partial"
  cp /config/.env "$target/.env"
  mv "$target/db.dump.partial" "$target/db.dump"
  echo "backup: wrote $target"
}

case "${1:-}" in
  create)
    backup "manual-$(date -u +%Y-%m-%d_%H%M%S)"
    ;;
  daily)
    backup "daily-$(date -u +%a)"
    ;;
  "")
    while true; do
      # A new shell, because set -e is off inside a condition.
      if sh "$0" daily; then
        sleep 86400
      else
        echo "backup: failed; trying again in an hour" >&2
        sleep 3600
      fi
    done
    ;;
  *)
    echo "usage: backup.sh [create]" >&2
    exit 1
    ;;
esac
