#!/usr/bin/env bash
# Runs cmd/importcompare against this environment: wc_rails_split (Rails, in
# visst-wc-rails-eb, Redis DB 4) and wc_go_split (Go, Redis DB 5), the fake
# Enable Banking server on :33023. Extra arguments go to the tool
# (-run REGEXP, -show, -scenarios FILE).
#
#   importcompare/run.sh -run smoke -show
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
exec go run ./cmd/importcompare \
  -rails-db "postgres://visst:spike@localhost:55432/wc_rails_split?sslmode=disable" \
  -go-db "postgres://visst:spike@localhost:55432/wc_go_split?sslmode=disable" \
  -rails-redis redis://localhost:36379/4 -go-redis redis://localhost:36379/5 \
  -fake-eb 127.0.0.1:33023 -rails-container visst-wc-rails-eb \
  -test-key writecompare/enable_banking_test_key.pem "$@"
