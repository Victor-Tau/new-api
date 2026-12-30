#!/usr/bin/env bash
# GitHub-hosted Linux runners only. Expose the disposable server on loopback
# for the duration of one command, never on a Docker host interface.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true ]]
# Unit shards run on Ubuntu 24.04, which ships PostgreSQL 16. Create a
# separate cluster, never start the machine's default database service.
if [[ ${1:-} == --native ]]; then
  shift
  export PATH="/usr/lib/postgresql/16/bin:$PATH"
  postgres --version | grep -E 'PostgreSQL.* 16\.'
  data=$(mktemp -d /dev/shm/newapi-postgres.XXXXXXXX)
  cleanup_cluster() {
    if [[ -f "$data/postmaster.pid" ]]; then
      pg_ctl -D "$data" -m fast -w stop || return 1
    fi
    rm -rf -- "$data"
  }
  trap cleanup_cluster EXIT
  initdb -D "$data" -U postgres -A trust -E UTF8 --no-sync > "$RUNNER_TEMP/initdb.log"
  pg_ctl -D "$data" -l "$RUNNER_TEMP/postgres.log" -w start \
    -o "-h 127.0.0.1 -p 54321 -k $data -c jit=off"
  createdb -h "$data" -p 54321 -U postgres transport_test
  createdb -h "$data" -p 54321 -U postgres cpr_rollback
  export TEST_POSTGRES_DSN='postgres://postgres@127.0.0.1:54321/transport_test?sslmode=disable'
  export CPR_ROLLBACK_POSTGRES='postgres://postgres@127.0.0.1:54321/cpr_rollback?sslmode=disable'
  "$@"
  exit 0
fi

grep -Ex 'Cpus_allowed_list:[[:space:]]*0-1' /proc/self/status
proxy=/usr/lib/systemd/systemd-socket-proxyd
test -x "$proxy"
network=$(docker network create --internal "test-db-$GITHUB_RUN_ID-$RANDOM")
cleanup() {
  if [[ -n ${pid:-} ]]; then
    kill "$pid" || true
    wait "$pid" || true
  fi
  if [[ -n ${container:-} ]]; then docker rm -f "$container"; fi
  docker network rm "$network"
  echo "Removed PostgreSQL test container and internal network"
}
trap cleanup EXIT
container=$(docker run --rm --cpuset-cpus=0,1 --network "$network" -d \
  -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=transport_test "postgres:${TEST_POSTGRES_VERSION:-16}")
docker inspect -f '{{.HostConfig.CpusetCpus}}' "$container" | grep -x '0,1'
timeout 120 bash -c 'until docker exec "$1" pg_isready -h127.0.0.1 -U postgres; do sleep 1; done' _ "$container"
docker exec "$container" postgres --version
docker exec "$container" createdb -U postgres cpr_rollback
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$container")
test -n "$ip"
systemd-socket-activate -l 127.0.0.1:54321 "$proxy" "$ip:5432" &
pid=$!
export TEST_POSTGRES_DSN='postgres://postgres@127.0.0.1:54321/transport_test?sslmode=disable'
export CPR_ROLLBACK_POSTGRES='postgres://postgres@127.0.0.1:54321/cpr_rollback?sslmode=disable'
timeout 15 bash -c 'until pg_isready -q -d "$TEST_POSTGRES_DSN"; do sleep 1; done'
kill -0 "$pid"
"$@"
