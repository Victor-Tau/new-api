#!/usr/bin/env bash
# GitHub-hosted Linux runners only. Expose the disposable server on loopback
# for the duration of one command, never on a Docker host interface.
set -euo pipefail
[[ ${GITHUB_ACTIONS:-} == true ]]
cpus=0,1
storage=()
if [[ ${1:-} == --tmpfs ]]; then
  shift
  storage=(--tmpfs /var/lib/postgresql/data:rw,size=2g)
  cpus=$(awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status)
else
  grep -Ex 'Cpus_allowed_list:[[:space:]]*0-1' /proc/self/status
fi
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
container=$(docker run --rm --cpuset-cpus="$cpus" --network "$network" "${storage[@]}" -d \
  -e POSTGRES_HOST_AUTH_METHOD=trust -e POSTGRES_DB=transport_test "postgres:${TEST_POSTGRES_VERSION:-16}")
docker inspect -f '{{.HostConfig.CpusetCpus}}' "$container" | grep -Fx "$cpus"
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
