#!/usr/bin/env bash
# Run in a clean checkout of the tag. CI attaches both archives to one draft.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?usage: bash release/package.sh v0.1.2}
[[ $version =~ ^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]] || { echo 'Expected vMAJOR.MINOR.PATCH' >&2; exit 2; }
name=homie-$version-linux-amd64
mkdir -p dist
stage=$(mktemp -d)
trap 'rm -rf -- "$stage"' EXIT
mkdir "$stage/$name"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$version" -o "$stage/$name/homie" ./cmd/homie
cp bin/lab release/{update,transfer,replace}.sh "$stage/$name/"
printf '%s\n' "$version" > "$stage/$name/VERSION"
(
 cd "$stage/$name"
 shasum -a 256 VERSION homie lab update.sh transfer.sh replace.sh > SHA256SUMS
)
COPYFILE_DISABLE=1 tar -C "$stage" -czf "dist/$name.tar.gz" "$name"
echo "dist/$name.tar.gz"

# A fresh node needs provisioning files. Keep these out of routine updates.
installer=homie-install-linux-amd64
mkdir "$stage/$installer"
git ls-files -z -- install.sh guest-setup.sh bin/lab config lab-template |
  COPYFILE_DISABLE=1 tar -cf - --null -T - | tar -xf - -C "$stage/$installer"
cp "$stage/$name/"{homie,VERSION} "$stage/$installer/"
(
 cd "$stage/$installer"
 find . -type f ! -name SHA256SUMS -print | LC_ALL=C sort | while IFS= read -r file; do
   shasum -a 256 "$file"
 done > SHA256SUMS
)
COPYFILE_DISABLE=1 tar -C "$stage" -czf "dist/$installer.tar.gz" "$installer"
echo "dist/$installer.tar.gz"
