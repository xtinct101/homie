#!/usr/bin/env bash
# On the Proxmox node. Only target an existing running Homie guest.
set -euo pipefail
sha256sum -c SHA256SUMS
target=${1:?missing LXC}
sudo -v
ids=$(sudo pct list | awk -v t="$target" 'NR>1 && ($1==t || $NF==t) {print $1}')
[[ $ids =~ ^[0-9]+$ ]] || { echo 'Expected one matching LXC.' >&2; exit 1; }
guest() { sudo pct exec "$ids" -- "$@"; }
guest systemctl is-active --quiet homie
guest test -x /usr/local/bin/homie
guest test -x /usr/local/bin/lab
echo "Found Homie in $(guest hostname) ($ids)."
stage=$(guest mktemp -d /root/homie-release.XXXXXXXX)
[[ $stage =~ ^/root/homie-release\.[a-zA-Z0-9]{8}$ ]] || exit 1
trap 'guest rm -rf -- "$stage"' EXIT
for f in VERSION homie lab update.sh transfer.sh replace.sh SHA256SUMS; do
  sudo pct push "$ids" "$PWD/$f" "$stage/$f"
done
guest bash "$stage/replace.sh"
