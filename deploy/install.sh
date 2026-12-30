#!/bin/sh
# The published script includes the exact stack initializer from the tagged source.
set -eu
umask 077
if [ "$#" -ne 4 ]; then
  echo "usage: sh install.sh NEW_DIRECTORY PLATFORM_ORIGIN RETAIL_ORIGIN ENTERPRISE_ORIGIN" >&2
  exit 2
fi
if [ -e "$1" ] || [ -L "$1" ]; then
  echo "Choose a new directory. Existing installations cannot be imported." >&2
  exit 1
fi
stack_script=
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
ref=$(awk '/^  image: ghcr[.]io\/victor-tau\/new-api@sha256:/ {print $2}' "$tmp/compose.yaml")
printf '%s\n' "$ref" | grep -Eq '^ghcr[.]io/victor-tau/new-api@sha256:[0-9a-f]{64}$'
if ! docker pull --platform linux/amd64 "$ref"; then
  echo "Downloading the verified Docker archive from GitHub Releases."
  archive="new-api-docker-$release-linux-amd64.tar.gz"
  fetch "$archive" "$archive_sha"
  docker load -i "$tmp/$archive"
  docker image inspect "$image:$release" >/dev/null
  sed "s|image: $ref|image: $image:$release|" "$tmp/compose.yaml" > "$tmp/local.yaml"
  mv "$tmp/local.yaml" "$tmp/compose.yaml"
  ref="$image:$release"
fi
mkdir "$tmp/scripts"
mv "$tmp/compose.yaml" "$tmp/docker-compose.yml"
printf '%s' "$stack_script" | base64 -d > "$tmp/scripts/domain-stack"
bash "$tmp/scripts/domain-stack" init "$1" "$ref" "$2" "$3" "$4"
