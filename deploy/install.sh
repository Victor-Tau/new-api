#!/bin/sh
# Run from an empty installation directory.
set -eu
umask 077
for path in .env docker-compose.yml docker-compose.yaml compose.yml compose.yaml data updates logs; do
  if [ -e "$path" ] || [ -L "$path" ]; then echo "Existing installation detected ($path). Follow the migration guide." >&2; exit 1; fi
done
docker compose version >/dev/null
# The release workflow pins the tag and both downloads.
release=latest
archive_sha=
compose_sha=
base=https://github.com/Victor-Tau/new-api/releases
if [ "$release" = latest ]; then
  echo "Download install.sh from a published release." >&2
  exit 1
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fetch() {
  curl -fsSL --proto '=https' --proto-redir '=https' "$base/download/$release/$1" -o "$tmp/$1"
  printf '%s  %s\n' "$2" "$tmp/$1" | sha256sum -c -
}
fetch compose.yaml "$compose_sha"
image=ghcr.io/victor-tau/new-api
ref=$(awk '/^    image: ghcr[.]io\/victor-tau\/new-api@sha256:/ {print $2}' "$tmp/compose.yaml")
printf '%s\n' "$ref" | grep -Eq '^ghcr[.]io/victor-tau/new-api@sha256:[0-9a-f]{64}$'
if ! docker pull --platform linux/amd64 "$ref"; then
  echo "Downloading the verified Docker archive from GitHub Releases."
  archive="new-api-docker-$release-linux-amd64.tar.gz"
  fetch "$archive" "$archive_sha"
  docker load -i "$tmp/$archive"
  docker image inspect "$image:$release" >/dev/null
  sed "s|image: $ref|image: $image:$release|" "$tmp/compose.yaml" > "$tmp/local.yaml"
  mv "$tmp/local.yaml" "$tmp/compose.yaml"
fi
{
  secret=$(openssl rand -hex 32)
  echo "SESSION_SECRET=$secret"
  # Compose uses the same URL-safe password for PostgreSQL and SQL_DSN.
  dbpass=$(openssl rand -hex 24)
  echo "POSTGRES_PASSWORD=$dbpass"
  cachepass=$(openssl rand -hex 24)
  echo "REDIS_PASSWORD=$cachepass"
} > .env
cp "$tmp/compose.yaml" compose.yaml
docker compose up -d
