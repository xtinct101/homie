#!/usr/bin/env bash
# Run from the extracted release on a computer with SSH access to Proxmox.
set -euo pipefail
cd "$(dirname "$0")"
if command -v sha256sum >/dev/null; then
  sha256sum -c SHA256SUMS
else
  shasum -a 256 -c SHA256SUMS
fi
node=${1:-}
guest=${2:-}
if [[ -z "$node" ]]; then read -r -p 'SSH login on Proxmox (user@node): ' node; fi
if [[ -z "$guest" ]]; then read -r -p 'Existing Homie LXC name or ID: ' guest; fi
[[ $node =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.@-]*$ && $guest =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || { echo 'Invalid node or guest' >&2; exit 2; }
echo "Update Homie to $(cat VERSION) in $guest on $node."
echo 'Wait for chats, approvals and workload changes to finish. Homie will restart.'
read -r -p 'Type update to proceed: ' answer
[[ $answer == update ]] || exit 1
stage=$(ssh "$node" 'mktemp -d /tmp/homie-release.XXXXXXXX')
[[ $stage =~ ^/tmp/homie-release\.[a-zA-Z0-9]{8}$ ]] || exit 1
trap 'ssh "$node" "rm -rf -- $stage"' EXIT
COPYFILE_DISABLE=1 tar -czf - VERSION homie lab update.sh transfer.sh replace.sh SHA256SUMS |
  ssh "$node" "tar -xzf - -C $stage"
ssh -t "$node" "cd $stage && bash transfer.sh $guest"
