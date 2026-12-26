#!/usr/bin/env bash
# Sets up and runs the write-compare environment. See README.md next to this file.
#
#   wc.sh create-dbs      copy visst_spike into wc_rails and wc_go and install the snapshot
#   wc.sh snapshot        take a new snapshot of both copies (after a reset; --keep-changes skips it)
#   wc.sh reset           put both copies back to their snapshot, timed
#   wc.sh up              Redis proxy + the Rails under test (visst-wc-rails on :33010)
#   wc.sh down            stop what `up` started
#   wc.sh up-eb           a Rails whose Enable Banking calls go to the fake (visst-wc-rails-eb on :33022)
#   wc.sh down-eb
#   wc.sh up-rates        a Rails whose Frankfurter calls go to the fake (visst-wc-rails-rates on :33024)
#   wc.sh down-rates
#   wc.sh rails-b-up      a second Rails on wc_go (:33011), for the self-check
#   wc.sh rails-b-down
#   wc.sh go              run the Go API on wc_go (:33011) in the foreground
#   wc.sh compare ARGS    run cmd/writecompare (ARGS: -cookie name=path ..., -run, -show, ...)
#   wc.sh self-check ARGS Rails against a second Rails on wc_go: checks the tool itself
#   wc.sh capture-jobs    capture Rails' Sidekiq payloads into internal/railsjobs/testdata
#   wc.sh check-jobs      enqueue jobs from Go and have Rails load them back
#   wc.sh status
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SERVER_DIR="$(cd "$HERE/.." && pwd)"

DB_CONTAINER="${DB_CONTAINER:-visst-spike-db}"
DB_USER="${DB_USER:-visst}"
DB_PASSWORD="${DB_PASSWORD:-spike}"
DB_HOST_PORT="${DB_HOST_PORT:-55432}"
SOURCE_DB="${SOURCE_DB:-visst_spike}"
RAILS_DB="${RAILS_DB:-wc_rails}"
GO_DB="${GO_DB:-wc_go}"

TEMPLATE_RAILS="${TEMPLATE_RAILS:-visst-spike-rails}"
REDIS_CONTAINER="${REDIS_CONTAINER:-visst-spike-redis}"
REDIS_PROXY="${REDIS_PROXY:-visst-wc-redis-proxy}"
REDIS_PROXY_PORT="${REDIS_PROXY_PORT:-36379}"
RAILS_REDIS_DB="${RAILS_REDIS_DB:-2}"
GO_REDIS_DB="${GO_REDIS_DB:-3}"

RAILS_NAME="${RAILS_NAME:-visst-wc-rails}"
RAILS_PORT="${RAILS_PORT:-33010}"
RAILS_B_NAME="${RAILS_B_NAME:-visst-wc-rails-b}"
GO_PORT="${GO_PORT:-33011}"

# The fake Enable Banking server that `compare -fake-eb` starts on the host.
# Rails reaches it from its container, Go from the host; the first path
# segment tells the fake which side called.
FAKE_EB_PORT="${FAKE_EB_PORT:-33023}"
RAILS_EB_NAME="${RAILS_EB_NAME:-visst-wc-rails-eb}"
RAILS_EB_PORT="${RAILS_EB_PORT:-33022}"

# The fake Frankfurter that synccompare starts on the host (-fake-frankfurter).
FAKE_FRANKFURTER_PORT="${FAKE_FRANKFURTER_PORT:-33025}"
RAILS_RATES_NAME="${RAILS_RATES_NAME:-visst-wc-rails-rates}"
RAILS_RATES_PORT="${RAILS_RATES_PORT:-33024}"

psql_in() {
  local db="$1"
  shift
  docker exec -i -e PGOPTIONS="-c client_min_messages=warning" "$DB_CONTAINER" psql -U "$DB_USER" -d "$db" -v ON_ERROR_STOP=1 -qAt "$@"
}

network() {
  docker inspect -f '{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{"\n"}}{{end}}' "$TEMPLATE_RAILS" | head -n1
}

# The environment of the template Rails container that its image does not set.
template_env() {
  local image
  image="$(docker inspect -f '{{.Config.Image}}' "$TEMPLATE_RAILS")"
  comm -23 \
    <(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$TEMPLATE_RAILS" | sort) \
    <(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$image" | sort) |
    grep -v -e '^DATABASE_URL=' -e '^REDIS_URL=' -e '^$'
}

template_env_value() {
  template_env | sed -n "s/^$1=//p"
}

create_dbs() {
  local db
  for db in "$RAILS_DB" "$GO_DB"; do
    echo "creating $db from $SOURCE_DB"
    psql_in postgres -c "DROP DATABASE IF EXISTS $db WITH (FORCE)"
    psql_in postgres -c "CREATE DATABASE $db OWNER $DB_USER"
    docker exec "$DB_CONTAINER" pg_dump -U "$DB_USER" --no-owner "$SOURCE_DB" | psql_in "$db" >/dev/null
    psql_in "$db" <"$HERE/snapshot.sql"
  done
}

# A new snapshot of what is in the copies now. Each copy is first put back to
# its current snapshot, so leftovers of the last case are not kept; change the
# data in between (with psql) to snapshot something else, on both copies alike.
snapshot() {
  local db
  for db in "$RAILS_DB" "$GO_DB"; do
    echo "snapshot of $db"
    if [ "${1:-}" != "--keep-changes" ]; then
      psql_in "$db" -c "SELECT writecompare.reset()" >/dev/null 2>&1 || true
    fi
    psql_in "$db" <"$HERE/snapshot.sql"
  done
}

reset_dbs() {
  local db
  for db in "$RAILS_DB" "$GO_DB"; do
    psql_in "$db" -c '\timing on' -c 'SELECT writecompare.reset()'
  done
}

wait_up() {
  local url="$1" i
  for i in $(seq 1 120); do
    if curl -fs -o /dev/null "$url/up"; then
      echo "up: $url"
      return 0
    fi
    sleep 1
  done
  echo "not up after 120s: $url" >&2
  return 1
}

redis_proxy_up() {
  if docker ps -q -f "name=^${REDIS_PROXY}$" | grep -q .; then
    return 0
  fi
  docker rm -f "$REDIS_PROXY" >/dev/null 2>&1 || true
  docker run -d --name "$REDIS_PROXY" --network "$(network)" -p "127.0.0.1:${REDIS_PROXY_PORT}:6379" \
    alpine/socat -d tcp-listen:6379,fork,reuseaddr "tcp-connect:${REDIS_CONTAINER}:6379" >/dev/null
  echo "redis proxy: localhost:${REDIS_PROXY_PORT} -> ${REDIS_CONTAINER}:6379"
}

# start_rails NAME HOST_PORT DATABASE REDIS_DB [extra docker run arguments]
start_rails() {
  local name="$1" port="$2" db="$3" redis_db="$4"
  shift 4
  local env_args=()
  while IFS= read -r line; do
    env_args+=(-e "$line")
  done < <(template_env)
  docker rm -f "$name" >/dev/null 2>&1 || true
  docker run -d --name "$name" --network "$(network)" -p "127.0.0.1:${port}:3000" \
    "${env_args[@]}" \
    -e "DATABASE_URL=postgres://${DB_USER}:${DB_PASSWORD}@${DB_CONTAINER}:5432/${db}" \
    -e "REDIS_URL=redis://${REDIS_CONTAINER}:6379/${redis_db}" \
    "$@" \
    "$(docker inspect -f '{{.Config.Image}}' "$TEMPLATE_RAILS")" ./bin/rails server >/dev/null
  wait_up "http://localhost:${port}"
}

stop_container() {
  docker rm -f "$1" >/dev/null 2>&1 && echo "stopped $1" || true
}

run_go() {
  cd "$SERVER_DIR"
  # GO_SCHEDULER off: Go's cron would rewrite sidekiq-cron keys in the compared Redis DB mid-case.
  SECRET_KEY_BASE="$(template_env_value SECRET_KEY_BASE)" \
    SELF_HOSTED="$(template_env_value SELF_HOSTED)" \
    RAILS_ASSUME_SSL="$(template_env_value RAILS_ASSUME_SSL)" \
    RAILS_FORCE_SSL="$(template_env_value RAILS_FORCE_SSL)" \
    DATABASE_URL="postgres://${DB_USER}:${DB_PASSWORD}@localhost:${DB_HOST_PORT}/${GO_DB}?sslmode=disable" \
    REDIS_URL="redis://localhost:${REDIS_PROXY_PORT}/${GO_REDIS_DB}" \
    RAILS_URL="${GO_RAILS_URL:-http://127.0.0.1:9}" \
    ENABLE_BANKING_BASE_URL="${GO_ENABLE_BANKING_BASE_URL:-http://127.0.0.1:${FAKE_EB_PORT}/go}" \
    FRANKFURTER_URL="${GO_FRANKFURTER_URL:-http://127.0.0.1:${FAKE_FRANKFURTER_PORT}/go}" \
    GO_SCHEDULER="${GO_SCHEDULER:-0}" \
    ADDR=":${GO_PORT}" \
    exec go run ./cmd/visst-api
}

compare() {
  cd "$SERVER_DIR"
  local db="postgres://${DB_USER}:${DB_PASSWORD}@localhost:${DB_HOST_PORT}"
  go run ./cmd/writecompare -secret-key-base "$(template_env_value SECRET_KEY_BASE)" \
    -rails "http://localhost:${RAILS_PORT}" -go "http://localhost:${GO_PORT}" \
    -rails-db "${db}/${RAILS_DB}?sslmode=disable" -go-db "${db}/${GO_DB}?sslmode=disable" \
    -rails-redis "redis://localhost:${REDIS_PROXY_PORT}/${RAILS_REDIS_DB}" \
    -go-redis "redis://localhost:${REDIS_PROXY_PORT}/${GO_REDIS_DB}" \
    -source-db "$SOURCE_DB" "$@"
}

self_check() {
  redis_proxy_up
  start_rails "$RAILS_B_NAME" "$GO_PORT" "$GO_DB" "$GO_REDIS_DB"
  trap 'stop_container "$RAILS_B_NAME"' EXIT
  compare -go-is-rails "$@"
}

rails_redis() {
  docker exec "$REDIS_CONTAINER" redis-cli -n "$RAILS_REDIS_DB" "$@"
}

capture_jobs() {
  local out="$SERVER_DIR/internal/railsjobs/testdata/captured.jsonl"
  docker exec "$RAILS_NAME" ./bin/rails runner "$(cat "$SERVER_DIR/internal/railsjobs/testdata/capture.rb")" 2>/dev/null |
    grep '^{"name"' >"$out.tmp"
  mv "$out.tmp" "$out"
  echo "$(wc -l <"$out") payloads in $out"
}

check_jobs() {
  rails_redis FLUSHDB >/dev/null
  (cd "$SERVER_DIR" && RAILSJOBS_REDIS_URL="redis://localhost:${REDIS_PROXY_PORT}/${RAILS_REDIS_DB}" \
    go test -count=1 -run TestEnqueueForRails ./internal/railsjobs/)
  docker exec "$RAILS_NAME" ./bin/rails runner "$(cat "$SERVER_DIR/internal/railsjobs/testdata/roundtrip.rb")" 2>&1 |
    grep -e '^ok ' -e '^FAIL' -e 'jobs loaded back' -e 'did not load back'
}

status() {
  docker ps -a --filter "name=visst-wc-" --format '{{.Names}}\t{{.Status}}\t{{.Ports}}'
  psql_in postgres -c "SELECT datname FROM pg_database WHERE datname IN ('$RAILS_DB', '$GO_DB')"
}

case "${1:-}" in
  create-dbs) create_dbs ;;
  snapshot) snapshot "${2:-}" ;;
  reset) reset_dbs ;;
  up)
    redis_proxy_up
    start_rails "$RAILS_NAME" "$RAILS_PORT" "$RAILS_DB" "$RAILS_REDIS_DB"
    ;;
  down)
    stop_container "$RAILS_NAME"
    stop_container "$REDIS_PROXY"
    ;;
  rails-b-up)
    redis_proxy_up
    start_rails "$RAILS_B_NAME" "$GO_PORT" "$GO_DB" "$GO_REDIS_DB"
    ;;
  rails-b-down) stop_container "$RAILS_B_NAME" ;;
  up-eb)
    redis_proxy_up
    start_rails "$RAILS_EB_NAME" "$RAILS_EB_PORT" "$RAILS_DB" "$RAILS_REDIS_DB" \
      -v "$HERE/enable_banking_base_url.rb:/rails/config/initializers/zz_writecompare_enable_banking.rb:ro" \
      -e "ENABLE_BANKING_BASE_URL=http://host.docker.internal:${FAKE_EB_PORT}/rails"
    ;;
  down-eb) stop_container "$RAILS_EB_NAME" ;;
  up-rates)
    redis_proxy_up
    start_rails "$RAILS_RATES_NAME" "$RAILS_RATES_PORT" "$RAILS_DB" "$RAILS_REDIS_DB" \
      -v "$HERE/frankfurter_base_url.rb:/rails/config/initializers/zz_writecompare_frankfurter.rb:ro" \
      -e "FRANKFURTER_URL=http://host.docker.internal:${FAKE_FRANKFURTER_PORT}/rails"
    ;;
  down-rates) stop_container "$RAILS_RATES_NAME" ;;
  go) run_go ;;
  compare) shift; compare "$@" ;;
  self-check) shift; self_check "$@" ;;
  capture-jobs) capture_jobs ;;
  check-jobs) check_jobs ;;
  status) status ;;
  *)
    sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac
