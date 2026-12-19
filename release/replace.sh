#!/usr/bin/env bash
# Runs inside the guest. Only the two installed executables are replaced.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
exec 9>/run/homie-release.lock
flock -n 9 || { echo 'Another update is in progress.' >&2; exit 1; }
# The worker already verified the complete archive against GitHub and
# extracted only the binaries and version. Manual transfers verify here.
if [[ ${1:-} != --worker ]]; then sha256sum -c SHA256SUMS; fi
version=$(cat VERSION)
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && $(uname -m) == x86_64 ]] || exit 1
chmod 755 homie lab
[[ $(./homie version) == "$version" ]] || exit 1
./lab help >/dev/null
bin=/usr/local/bin
systemctl is-active --quiet homie
old=$("$bin/homie" version)
if [[ ${1:-} == --worker && $old != "$2" ]]; then echo "Installed version changed." >&2; exit 1; fi
if [[ $old == "$version" ]]; then
  if [[ ${1:-} != --worker ]]; then "$bin/homie" install-updater; fi
  echo "Already running $old"
  exit 0
fi
if [[ $old == v* && $(printf '%s\n' "$old" "$version" | sort -V | tail -1) != "$version" ]]; then
  echo "Refusing downgrade from $old to $version." >&2
  exit 1
fi
port=$(systemctl show -p Environment --value homie | tr ' ' '\n' | sed -n 's/^HOMIE_LISTEN=:\([0-9]*\)$/\1/p')
[[ $port =~ ^[0-9]+$ ]] || { echo 'Cannot determine Homie HTTPS port.' >&2; exit 1; }
health() {
  curl -kfsS --max-time 3 "https://127.0.0.1:$port/api/me" | jq -e --arg v "$1" '.version == $v and .needs_setup == false' >/dev/null
}
health "$old" || { echo 'Existing service failed the version or setup check.' >&2; exit 1; }
mkdir -p /var/backups/homie
backup=$(mktemp -d /var/backups/homie/release.XXXXXXXX)
cp -p "$bin/homie" "$bin/lab" "$backup/"
echo "Saved $old executables in $backup"
replace() {
  local src=$1 f
  for f in lab homie; do
    install -m 0755 "$src/$f" "$bin/.$f.release"
    mv -f "$bin/.$f.release" "$bin/$f"
  done
}
wait_ready() {
  local attempt
  for attempt in {1..20}; do
    if health "$1" 2>/dev/null; then return 0; fi
    sleep 1
  done
  return 1
}
rollback() {
  trap - EXIT
  echo "Update failed. Restoring $old from $backup." >&2
  replace "$backup"
  systemctl restart homie
  if wait_ready "$old"; then
    echo "Verified $old after rollback." >&2
  else
    echo "Recovery needs attention. Check systemctl status homie." >&2
  fi
  exit 1
}
trap rollback EXIT
systemctl stop homie
replace .
systemctl start homie
wait_ready "$version"
if [[ ${1:-} != --worker ]]; then "$bin/homie" install-updater; fi
trap - EXIT
echo "Homie $version is running."
