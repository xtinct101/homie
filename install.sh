#!/usr/bin/env bash
# Homie: install on this Proxmox node.
#
# Run as root on the Proxmox node. Use bash install.sh for a new LXC.
# Use bash install.sh --into ID only to provision a specific existing guest.
#   1. creates an unprivileged Debian LXC or uses the guest you specified,
#   2. creates the node user homie-agent, with sudo only for pct, qm, pvesh, pvesm, journalctl,
#   3. installs Homie's web app, Codex, Claude Code, the lab command and the lab notes in the LXC,
#   4. gives the LXC an SSH key for homie-agent@node with the node's host key pinned,
#   5. prints the setup link.
# For a routine upgrade, use the update bundle and bash update.sh instead.
#
# Options (all optional):
#   --into N         install into this existing LXC (ID or name) instead of creating one;
#                    leaves its sshd settings and Docker alone
#   --port N         Homie's HTTPS port in the LXC (default 8443)
#   --memory MB      RAM for the LXC (default 4096; with --into, raised to this if lower)
#   --vmid N         guest ID for a new LXC (default: next free)
#   --storage NAME   rootfs storage (default: local-lvm, else the first that holds rootdir)
#   --bridge NAME    network bridge (default: vmbr0)
#   --hostname NAME  (default: homie)
#   --node-ip IP     address the LXC uses to reach this node (default: this node's IP on the bridge)
#   --protect NAME   a name lab treats as protected (repeatable; default: live-trading)
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VMID="" INTO="" STORAGE="" BRIDGE="vmbr0" NAME="homie" NODE_IP="" PROTECT=()
CORES=2 MEMORY=4096 SWAP=512 DISK=16 PORT=8443
AGENT_USER="homie-agent"

while [ $# -gt 0 ]; do
  case "$1" in
    --vmid) VMID="$2"; shift 2 ;;
    --into) INTO="$2"; shift 2 ;;
    --memory) MEMORY="$2"; shift 2 ;;
    --port) PORT="$2"; shift 2 ;;
    --no-pulse) shift ;; # accepted for old deployment scripts
    --storage) STORAGE="$2"; shift 2 ;;
    --bridge) BRIDGE="$2"; shift 2 ;;
    --hostname) NAME="$2"; shift 2 ;;
    --node-ip) NODE_IP="$2"; shift 2 ;;
    --protect) PROTECT+=("$2"); shift 2 ;;
    -h|--help) sed -n '2,/^set -/ { /^#/p; }' "$0"; exit 0 ;;
    *) echo "unknown option $1" >&2; exit 2 ;;
  esac
done
[ ${#PROTECT[@]} -gt 0 ] || PROTECT=(live-trading)

say() { printf '\n== %s\n' "$*"; }
die() { printf 'homie: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root: sudo bash $0"
command -v pct >/dev/null || die "this isn't a Proxmox node (pct not found)"
command -v visudo >/dev/null && command -v sudo >/dev/null || die "Install sudo on the Proxmox node first (apt install sudo)."
[[ "$PORT" =~ ^[1-9][0-9]{0,4}$ ]] && (( PORT <= 65535 )) || die "Use a TCP port from 1 to 65535."
[[ -z "$INTO" || -z "$VMID" ]] || die "Choose --into for an existing LXC or --vmid for a new one."
for f in guest-setup.sh bin/lab config/claude-settings.json config/codex-config.toml config/codex-homie.rules lab-template/AGENTS.md; do
  [ -e "$HERE/$f" ] || die "missing $HERE/$f; copy the whole Homie folder"
done
if [ ! -x "$HERE/homie" ]; then
  if command -v go >/dev/null && [ -f "$HERE/go.mod" ]; then
    say "Building Homie"
    (cd "$HERE" && CGO_ENABLED=0 go build -trimpath -o homie ./cmd/homie)
  else
    die "Missing Homie binary. Extract homie-install-linux-amd64.tar.gz from the latest GitHub release and run bash install.sh from the extracted directory."
  fi
fi

# ---------------------------------------------------------------- find or create the LXC
existing="$(pct list | awk -v n="$NAME" 'NR>1 && $NF==n {print $1; exit}')"
MANAGE_SSHD=1
if [ -n "$INTO" ]; then
  VMID="$INTO"
  if ! [[ "$INTO" =~ ^[0-9]+$ ]]; then
    VMID="$(pct list | awk -v n="$INTO" 'NR>1 && $NF==n {print $1}')"
    [[ $VMID =~ ^[0-9]+$ ]] || die "Expected one LXC named $INTO. Specify its numeric ID with --into."
  fi
  pct config "$VMID" >/dev/null 2>&1 || die "no LXC $VMID on this node"
  NAME="$(pct config "$VMID" | awk '/^hostname:/{print $2}')"
  MANAGE_SSHD=0
  say "Installing into existing LXC $VMID ($NAME)"
  have="$(pct config "$VMID" | awk '/^memory:/{print $2}')"
  if [ -n "$have" ] && [ "$have" -lt "$MEMORY" ]; then
    echo "Raising its memory from ${have} MB to ${MEMORY} MB"
    pct set "$VMID" --memory "$MEMORY"
  fi
else
  [ -z "$existing" ] || die "LXC $existing already uses '$NAME'. Choose a new --hostname or explicitly select --into $existing to provision it."
  [ -n "$VMID" ] || VMID="$(pvesh get /cluster/nextid)"
  if [ -z "$STORAGE" ]; then
    if pvesm status --content rootdir 2>/dev/null | awk 'NR>1{print $1}' | grep -qx local-lvm; then
      STORAGE=local-lvm
    else
      STORAGE="$(pvesm status --content rootdir | awk 'NR>1 && $3=="active"{print $1; exit}')"
    fi
  fi
  [ -n "$STORAGE" ] || die "no storage holds containers; pass --storage"
  ip link show "$BRIDGE" >/dev/null 2>&1 || die "bridge $BRIDGE not found; pass --bridge"

  say "Finding a Debian template"
  TSTORE="$(pvesm status --content vztmpl | awk 'NR>1 && $3=="active"{print $1; exit}')"
  [ -n "$TSTORE" ] || die "no storage holds templates (vztmpl)"
  # Older pve-container builds reject Debian 13 point releases after
  # extracting the rootfs. Select a compatible template before pct create.
  pve_container="$(dpkg-query -W -f='${Version}' pve-container 2>/dev/null || true)"
  case "$pve_container" in
    5.*) minimum=5.3.1 ;;   # Proxmox VE 8
    *)   minimum=6.0.10 ;;  # Proxmox VE 9 and later
  esac
  debian13=0
  if [ -n "$pve_container" ] && dpkg --compare-versions "$pve_container" ge "$minimum"; then
    debian13=1
  else
    echo "Cannot confirm Debian 13 support with pve-container ${pve_container:-unknown}. Looking for Debian 12."
  fi
  pveam update >/dev/null || true
  TMPL="$(pveam available --section system | awk -v allow13="$debian13" '
    $2 ~ /^debian-12-standard_/ || (allow13 && $2 ~ /^debian-13-standard_/) {print $2}
  ' | sort -V | tail -1)"
  if [ -z "$TMPL" ]; then
    [ "$debian13" = 1 ] || die "No Debian 12 template available. Update pve-container on this node for Debian 13 support, then retry. No guest was created."
    die "No Debian 12 or 13 standard template available from pveam."
  fi
  if ! pveam list "$TSTORE" | grep -q "$TMPL"; then
    pveam download "$TSTORE" "$TMPL"
  fi

  say "Creating LXC $VMID ($NAME) from $TMPL on $STORAGE, bridge $BRIDGE"
  pct create "$VMID" "$TSTORE:vztmpl/$TMPL" \
    --hostname "$NAME" --unprivileged 1 --features nesting=1 \
    --cores "$CORES" --memory "$MEMORY" --swap "$SWAP" \
    --rootfs "$STORAGE:$DISK" \
    --net0 "name=eth0,bridge=$BRIDGE,ip=dhcp" \
    --onboot 1 --tags homie \
    --description "Homie: AI admin for this lab (Codex + Claude Code). https://github.com/xtinct101/homie"
fi

pct status "$VMID" | grep -q running || pct start "$VMID"

say "Waiting for the LXC's network"
CT_IP=""
for _ in $(seq 1 60); do
  CT_IP="$(pct exec "$VMID" -- sh -c "ip -4 -o addr show eth0 2>/dev/null | awk '{print \$4}' | cut -d/ -f1" || true)"
  [ -n "$CT_IP" ] && pct exec "$VMID" -- sh -c 'getent hosts deb.debian.org >/dev/null' && break
  sleep 2
done
[ -n "$CT_IP" ] || die "the LXC got no IPv4 address on $BRIDGE (is DHCP available?)"
pct exec "$VMID" -- getent hosts deb.debian.org >/dev/null || die "LXC $VMID has an address but cannot resolve deb.debian.org. Check guest DNS, then retry with --into $VMID."
echo "LXC address: $CT_IP"

if [ -z "$NODE_IP" ]; then
  NODE_IP="$(ip -4 -o addr show "$BRIDGE" | awk '{print $4}' | cut -d/ -f1 | head -1)"
fi
[ -n "$NODE_IP" ] || die "can't tell this node's IP on $BRIDGE; pass --node-ip"

# ---------------------------------------------------------------- node user for the agent
say "Setting up node user $AGENT_USER (sudo only for Proxmox tools)"
id "$AGENT_USER" >/dev/null 2>&1 || useradd --create-home --shell /bin/bash "$AGENT_USER"
tools=""
for t in pct qm pvesh pvesm journalctl; do
  p="$(command -v "$t")" || die "$t not found"
  tools="${tools:+$tools, }$p"
done
echo "$AGENT_USER ALL=(root) NOPASSWD: $tools" > /etc/sudoers.d/homie-agent
chmod 0440 /etc/sudoers.d/homie-agent
visudo -cf /etc/sudoers.d/homie-agent >/dev/null || { rm -f /etc/sudoers.d/homie-agent; die "sudoers check failed"; }

# ---------------------------------------------------------------- set up inside the LXC
say "Installing Homie inside the LXC (web app, Codex, Claude Code, lab tools)"
if pct exec "$VMID" -- sh -c "command -v ss >/dev/null && ss -ltnp 2>/dev/null | grep -q ':$PORT ' && ! ss -ltnp 2>/dev/null | grep ':$PORT ' | grep -q homie"; then
  die "port $PORT is already in use in LXC $VMID; pass --port with a free one"
fi
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
tar -C "$HERE" -czf "$STAGE/homie-install.tgz" guest-setup.sh homie bin config lab-template
pct push "$VMID" "$STAGE/homie-install.tgz" /root/homie-install.tgz
pct exec "$VMID" -- sh -c 'rm -rf /root/homie-install && mkdir -p /root/homie-install && tar -xzf /root/homie-install.tgz -C /root/homie-install'

protected_json="$(printf '"%s",' "${PROTECT[@]}")"
protected_json="[${protected_json%,}]"
NODE_NAME="$(hostname)"
pct exec "$VMID" -- env MANAGE_SSHD="$MANAGE_SSHD" NODE_IP="$NODE_IP" NODE_NAME="$NODE_NAME" AGENT_USER="$AGENT_USER" PROTECTED="$protected_json" \
  HOMIE_PORT="$PORT" CT_IP="$CT_IP" LANG=C.UTF-8 LC_ALL=C.UTF-8 bash /root/homie-install/guest-setup.sh

# ---------------------------------------------------------------- SSH: LXC -> node, host key pinned
say "Connecting the LXC to the node over SSH"
PUB="$(pct exec "$VMID" -- cat /home/homie/.ssh/id_ed25519.pub)"
install -d -m 0700 -o "$AGENT_USER" -g "$AGENT_USER" "/home/$AGENT_USER/.ssh"
AK="/home/$AGENT_USER/.ssh/authorized_keys"
touch "$AK"
grep -vF "homie@$NAME" "$AK" > "$AK.new" || true
echo "no-port-forwarding,no-agent-forwarding,no-X11-forwarding $PUB" >> "$AK.new"
mv "$AK.new" "$AK"
chown "$AGENT_USER:$AGENT_USER" "$AK"
chmod 0600 "$AK"

HOSTKEY="$(awk '{print $1" "$2}' /etc/ssh/ssh_host_ed25519_key.pub)"
pct exec "$VMID" -- sh -c "echo 'pve,$NODE_IP $HOSTKEY' > /home/homie/.ssh/known_hosts && chown homie:homie /home/homie/.ssh/known_hosts"

# sshd may only admit listed users.
if sshd -T 2>/dev/null | grep -qiE '^(allowusers|allowgroups) '; then
  if ! sshd -T -C "user=$AGENT_USER,host=$NAME,addr=$CT_IP" 2>/dev/null | grep -qiE "^allowusers .*\b$AGENT_USER\b"; then
    echo "WARNING: sshd has AllowUsers/AllowGroups. Add $AGENT_USER to it, then: systemctl reload ssh" >&2
  fi
fi

# Let the admin who ran this log in as homie with their existing keys.
ADMIN="${SUDO_USER:-}"
if [ -n "$ADMIN" ] && [ -s "/home/$ADMIN/.ssh/authorized_keys" ]; then
  pct push "$VMID" "/home/$ADMIN/.ssh/authorized_keys" /home/homie/.ssh/authorized_keys
  pct exec "$VMID" -- sh -c 'chown homie:homie /home/homie/.ssh/authorized_keys && chmod 0600 /home/homie/.ssh/authorized_keys'
  LOGIN="ssh homie@$CT_IP"
else
  LOGIN="sudo pct enter $VMID   (on the node), then: su - homie"
fi

say "Checking the connection"
if pct exec "$VMID" -- su - homie -c 'lab list'; then
  echo "OK: Homie can see your guests."
else
  echo "WARNING: 'lab list' failed inside the LXC. Check sshd settings for $AGENT_USER." >&2
fi

URL="https://$CT_IP:$PORT"
# The first-run code lives in Homie's config; read it as root (the service made it on start).
CODE=""
for _ in $(seq 1 15); do
  CODE="$(pct exec "$VMID" -- jq -r '.setup_code // empty' /var/lib/homie/config.json 2>/dev/null || true)"
  HASPW="$(pct exec "$VMID" -- jq -r '.password_hash // empty' /var/lib/homie/config.json 2>/dev/null || true)"
  [ -n "$CODE$HASPW" ] && break
  sleep 1
done
if [ -n "$CODE" ]; then
  LINK="$URL/setup?code=$CODE"
  OPEN="Open this private link on your trusted network to set the admin password. Keep the link and setup code $CODE private."
elif [ -n "$HASPW" ]; then
  LINK="$URL"
  OPEN="Homie already has a password. Open:"
else
  LINK="$URL"
  OPEN="Open this, then get the setup code with: sudo pct exec $VMID -- jq -r .setup_code /var/lib/homie/config.json"
  echo "WARNING: couldn't read Homie's setup code; is the homie service running? (sudo pct exec $VMID -- systemctl status homie)" >&2
fi
cat <<EOF

Homie dashboard is ready on $NAME ($VMID). $OPEN
  $LINK

Homie uses a self-signed certificate. Check the address and compare its SHA-256 fingerprint before trusting it.
Verify the Proxmox inventory in Homie. You can browse dashboards before connecting an AI account.
Forgot the password later? On the node: sudo pct exec $VMID -- sh -c "su -s /bin/sh homie -c 'homie reset-password -url https://$CT_IP:$PORT' && systemctl restart homie"
In a terminal instead: $LOGIN, then homie-codex or homie-claude.
EOF
pct exec "$VMID" -- openssl x509 -in /var/lib/homie/tls.crt -noout -fingerprint -sha256
