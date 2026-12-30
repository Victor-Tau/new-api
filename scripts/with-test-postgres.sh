#!/usr/bin/env bash
# GitHub-hosted Linux runners only. Expose the disposable server on loopback
# for the duration of one command, never on a Docker host interface.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true ]]
proxy=/usr/lib/systemd/systemd-socket-proxyd
test -x "$proxy"

start_database() {
  docker run --rm --name "$container" --cpuset-cpus="$cpus" --network "$network" -d \
    -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=transport_test \
    "$@" "postgres:${TEST_POSTGRES_VERSION:-16}"
}

# Shards can start the server during artifact/cache downloads. No socket
# is exposed until the foreground invocation has checked the container.
cpus=$(awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status)
mode=${1:-}
if [[ "$mode" == --prepared ]]; then
  shift
  network=${CI_POSTGRES_NETWORK:?}
  container=${CI_POSTGRES_CONTAINER:?}
else
  if [[ "$mode" != --prepare ]]; then
    [[ "$cpus" == 0-1 ]]
    cpus=0,1
  fi
  container="test-db-$GITHUB_RUN_ID-$RANDOM"
  network=$(docker network create --internal "$container")
fi
cleanup() {
  if [[ -n ${pid:-} ]]; then
    kill "$pid" || true
    wait "$pid" || true
  fi
  if [[ -n ${container:-} ]]; then docker rm -f "$container"; fi
  docker network rm "$network"
  echo "Removed PostgreSQL test container and internal network"
}
if [[ "$mode" == --prepare ]]; then
  echo "CI_POSTGRES_NETWORK=$network" >> "$GITHUB_ENV"
  echo "CI_POSTGRES_CONTAINER=$container" >> "$GITHUB_ENV"
  start_database --tmpfs /var/lib/postgresql/data:rw,size=2g \
    < /dev/null > "$RUNNER_TEMP/postgres-start.log" 2>&1 &
  exit 0
fi

trap cleanup EXIT
if [[ "$mode" != --prepared ]]; then
  start_database
fi
if ! timeout 120 bash -c 'until docker exec "$1" pg_isready -h127.0.0.1 -U postgres >/dev/null 2>&1; do sleep 1; done' _ "$container"; then
  if [[ -f "$RUNNER_TEMP/postgres-start.log" ]]; then cat "$RUNNER_TEMP/postgres-start.log"; fi
  exit 1
fi
docker inspect -f '{{.HostConfig.CpusetCpus}}' "$container" | grep -Fx "$cpus"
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
