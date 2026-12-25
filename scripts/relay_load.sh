#!/usr/bin/env bash
# Reproducible HTTP/PG test on a GitHub-hosted runner. All data lives in a private disposable directory.
set -euo pipefail

if [[ ${GITHUB_ACTIONS:-} != true ]]; then
  echo "This script compiles source. Push your branch and run it in GitHub Actions." >&2
  exit 1
fi
umask 077
cd "$(dirname "$0")/.."

if [[ $EUID == 0 ]]; then
  echo "Run as a non-root user (required by initdb)." >&2
  exit 1
fi
# GOMAXPROCS alone cannot limit the database and cache processes. Inherit
# an existing CPU mask or narrow it to its first two CPUs on Linux.
if [[ -r /proc/self/status ]]; then
  allowed=$(awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status)
  IFS=, read -ra ranges <<< "$allowed"
  first=${ranges[0]%%-*}
  cpus=$first
  if [[ ${ranges[0]} == *-* ]]; then
    cpus+=",$((first + 1))"
  elif (( ${#ranges[@]} > 1 )); then
    cpus+=",${ranges[1]%%-*}"
  fi
  taskset -pc "$cpus" "$$" >&2
fi
if ! command -v initdb >/dev/null && command -v pg_config >/dev/null; then
  export PATH="$(pg_config --bindir):$PATH"
fi
for tool in initdb pg_ctl createdb redis-server redis-cli go; do
  command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done

export GOWORK=off GOMAXPROCS=2 GOMEMLIMIT="${GOMEMLIMIT:-512MiB}"
unset SQL_DSN LOG_SQL_DSN REDIS_CONN_STRING REDISCLI_AUTH PGHOSTADDR PGSERVICE PGSERVICEFILE PGOPTIONS
export PGUSER="$(id -un)" PGPORT=5432 PGDATABASE=postgres
work=$(mktemp -d "${TMPDIR:-/tmp}/relay.XXXXXXXX")
cleanup() {
  if [[ -n ${redis_pid:-} ]]; then
    kill -TERM "$redis_pid" 2>/dev/null || true
    wait "$redis_pid" || true
  fi
  if [[ -f "$work/pg/postmaster.pid" ]]; then
    pg_ctl -D "$work/pg" -w -m fast stop >&2 || return 1
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
# pg_ctl passes its option string through a shell; accept simple local paths only.
if [[ ! $work =~ ^/[a-zA-Z0-9._/-]+$ || ${#work} -gt 84 ]]; then
  echo "Use a short absolute TMPDIR without spaces or special characters." >&2
  exit 1
fi
export PGHOST="$work" TEST_RELAY_PG_SOCKET="$work" TEST_RELAY_REDIS_SOCKET="$work/redis.sock"
go test -p 1 -c -o "$work/relay.test" ./router
initdb -D "$work/pg" -A trust --no-locale -E UTF8 --no-sync >"$work/init.log"
pg_ctl -D "$work/pg" -l "$work/pg.log" -w start \
  -o "-k $work -h '' -p 5432 -c max_connections=50 -c shared_buffers=24MB -c work_mem=1MB -c max_parallel_workers=0 -c max_worker_processes=2 -c jit=off" >&2
createdb relay_benchmark
redis-server --port 0 --unixsocket "$TEST_RELAY_REDIS_SOCKET" --unixsocketperm 700 \
  --dir "$work" --appendonly no --save "" --maxmemory 24mb --logfile "$work/redis.log" &
redis_pid=$!
for _ in {1..100}; do
  [[ -S "$TEST_RELAY_REDIS_SOCKET" ]] && break
  sleep 0.05
done
redis-cli -s "$TEST_RELAY_REDIS_SOCKET" ping >&2
if ! (cd router && "$work/relay.test" -test.v -test.run '^TestRelayLoad$' -test.timeout 4m) >"$work/test.log" 2>&1; then
  tail -80 "$work/test.log" >&2
  exit 1
fi
# Check independent gateway processes outside the measurement window.
# The workers use another schema and Redis DB 1 on the disposable instance.
if [[ $(uname -s) == Linux ]]; then
  if ! (cd router && "$work/relay.test" -test.v -test.run '^TestRelaySharedWallet$' -test.timeout 1m) >"$work/peers.log" 2>&1 ||
     ! grep -q '^--- PASS: TestRelaySharedWallet ' "$work/peers.log"; then
    tail -80 "$work/peers.log" >&2
    exit 1
  fi
fi
# A skipped database subtest still exits with status 0. Require both cache
# modes and every scenario before emitting a result set.
expected=46
if [[ ${TEST_RELAY_LONG_STREAM:-0} == 1 ]]; then
  expected=48
fi
actual=$(grep -c 'RELAY_RESULT ' "$work/test.log" || true)
if [[ $actual != "$expected" ]]; then
  echo "Expected $expected relay measurements, got $actual." >&2
  exit 1
fi
sed -n 's/^.*RELAY_RESULT //p' "$work/test.log"
