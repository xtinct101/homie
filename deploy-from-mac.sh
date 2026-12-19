#!/usr/bin/env bash
# Build Homie, copy it to the Proxmox node and run the installer there.
#   ./deploy-from-mac.sh user@node [installer options...]
#   e.g. ./deploy-from-mac.sh admin@pve.example.org --into ops
# Needs Go on this machine. You'll be asked for your sudo password on the node.
set -euo pipefail
NODE="${1:?usage: ./deploy-from-mac.sh user@node [installer options...]}"
[[ $NODE =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.@-]*$ ]] || { echo 'Invalid SSH destination' >&2; exit 2; }
shift
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
command -v go >/dev/null || { echo "Install Go first (https://go.dev/dl/)" >&2; exit 1; }
echo "-- building Homie for Linux"
(
  cd "$HERE"
  version=dev
  tag=$(git describe --tags --exact-match HEAD 2>/dev/null || true)
  if [[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] && [[ -z "$(git status --porcelain)" ]]; then
    version=$tag
  fi
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$version" -o homie ./cmd/homie
)
COPYFILE_DISABLE=1 tar -C "$HERE" -czf - install.sh guest-setup.sh homie bin config lab-template \
  | ssh "$NODE" 'rm -rf ~/homie-install && mkdir -p ~/homie-install && tar -xzf - -C ~/homie-install'
ssh -t "$NODE" "sudo bash ~/homie-install/install.sh $*"
