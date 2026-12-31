#!/usr/bin/env bash
# Compare three isolated executables using the same local mTLS and HTTPS peers.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOWORK=off GOMAXPROCS=4 CGO_ENABLED=1
cpus=${RELAY_LOAD_CPUS:-0-3}
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

# Keep allocator variants out of the normal release archive. A checkout at
# HEAD also excludes uncommitted source from the comparison.
for build in old current; do
  revision=HEAD
  [[ $build != old ]] || revision=v1.1.1
  mkdir "$work/$build"
  git archive "$revision" | tar -C "$work/$build" -xf -
done
cp "$work/current/internal/sharedrelay/load_test.go" "$work/old/internal/sharedrelay/"
cp "$work/current/scripts/testdata/relay-v1.1.1.go.txt" "$work/old/internal/sharedrelay/load_legacy_test.go"
(cd "$work/old" && go test -buildvcs=false -c -tags relay_load -o "$work/go.test" ./internal/sharedrelay)
(
  cd "$work/current"
  make build-shared-relay RELAY_CARGO_FLAGS=--no-default-features
  go test -buildvcs=false -c -tags relay_load,relay_rust -ldflags=-buildid=relay-system -o "$work/sys.test" ./internal/sharedrelay
  make build-shared-relay
  go test -buildvcs=false -c -tags relay_load,relay_rust -ldflags=-buildid=relay-jemalloc -o "$work/jem.test" ./internal/sharedrelay
)
for round in 'go jem sys' 'jem sys go' 'sys go jem'; do
  for mode in busy large; do
    for variant in $round; do
      TEST_RELAY_LOAD="$mode" taskset -c "$cpus" "$work/$variant.test" -test.v -test.run='^TestGatewayLoad$' -test.timeout=5m
    done
  done
done
