#!/usr/bin/env bash
# Runs inside the Homie LXC as root (install.sh calls it). Safe to re-run:
# it updates Homie, the tools and config but never overwrites the lab memory
# folder, your settings or your conversations.
set -euo pipefail
: "${NODE_IP:?}" "${NODE_NAME:?}" "${AGENT_USER:?}" "${PROTECTED:=[]}" "${MANAGE_SSHD:=1}" "${HOMIE_PORT:=8443}" "${CT_IP:=}"
SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LAB=/srv/homie/lab
SERVICE_PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
# The template may request en_US.UTF-8 before locales has generated it.
export LANG=C.UTF-8 LC_ALL=C.UTF-8
export DEBIAN_FRONTEND=noninteractive

echo "-- packages"
apt-get update -qq
apt-get install -y -qq ca-certificates curl git jq python3 openssh-client openssl nodejs npm less vim-tiny locales bubblewrap bsdutils >/dev/null
sed -i 's/^# *en_US\.UTF-8 /en_US.UTF-8 /' /etc/locale.gen
locale-gen >/dev/null

echo "-- Codex and Claude Code"
npm install -g --prefix /usr/local --loglevel=error --no-fund --no-audit @openai/codex@latest @anthropic-ai/claude-code@latest >/dev/null

echo "-- user homie"
id homie >/dev/null 2>&1 || useradd --create-home --shell /bin/bash homie
install -d -m 0700 -o homie -g homie /home/homie/.ssh
if [ ! -f /home/homie/.ssh/id_ed25519 ]; then
  su - homie -c "ssh-keygen -q -t ed25519 -N '' -C homie@$(hostname) -f ~/.ssh/id_ed25519"
fi
cat > /home/homie/.ssh/config <<EOF
Host pve
  HostName $NODE_IP
  User $AGENT_USER
  IdentityFile ~/.ssh/id_ed25519
  IdentitiesOnly yes
  StrictHostKeyChecking yes
  ServerAliveInterval 30
  ControlMaster auto
  ControlPath ~/.ssh/cm-%r@%h
  ControlPersist 10m
EOF
chown homie:homie /home/homie/.ssh/config

echo "-- lab command"
install -m 0755 "$SRC/bin/lab" /usr/local/bin/lab
install -d -m 0755 /etc/homie
if [ ! -f /etc/homie/lab.json ]; then
  cat > /etc/homie/lab.json <<EOF
{"node_ssh": "pve", "node_name": "$NODE_NAME", "protected": $PROTECTED, "guest_timeout": 300}
EOF
fi
# Homie's Settings page edits the protected list, so the homie group may write it.
chown root:homie /etc/homie/lab.json && chmod 0664 /etc/homie/lab.json

echo "-- lab memory at $LAB"
if [ ! -d "$LAB/.git" ]; then
  install -d -o homie -g homie /srv/homie
  cp -a "$SRC/lab-template" "$LAB"
  chown -R homie:homie "$LAB"
  su - homie -c "cd $LAB && git init -q -b main && git config user.name Homie && git config user.email homie@localhost && git add -A && git commit -q -m 'Start lab memory'"
else
  # Keep Homie's built-in skills current (skills you or Homie wrote are left alone).
  for d in "$SRC"/lab-template/.agents/skills/*/; do
    n="$(basename "$d")"
    rm -rf "$LAB/.agents/skills/$n"
    cp -a "$d" "$LAB/.agents/skills/$n"
    chown -R homie:homie "$LAB/.agents/skills/$n"
  done
  # Refresh Homie's rules in AGENTS.md too, unless someone edited it by hand.
  if su - homie -c "cd $LAB && git diff --quiet HEAD -- AGENTS.md && ! git log --format=%s -- AGENTS.md | grep -qv -e '^Start lab memory\$' -e '^Update built-in'"; then
    install -o homie -g homie -m 0644 "$SRC/lab-template/AGENTS.md" "$LAB/AGENTS.md"
  fi
  su - homie -c "cd $LAB && git add .agents/skills AGENTS.md && git commit -q -m 'Update built-in skills and rules' >/dev/null 2>&1 || true"
fi

echo "-- runtime settings"
install -d -o homie -g homie /home/homie/.claude /home/homie/.codex /home/homie/.codex/rules
install -m 0644 -o homie -g homie "$SRC/config/claude-settings.json" /home/homie/.claude/settings.json
install -m 0644 -o homie -g homie "$SRC/config/codex-config.toml" /home/homie/.codex/config.toml
install -m 0644 -o homie -g homie "$SRC/config/codex-homie.rules" /home/homie/.codex/rules/homie.rules

cat > /usr/local/bin/homie-codex <<EOF
#!/bin/sh
cd $LAB && exec codex "\$@"
EOF
cat > /usr/local/bin/homie-claude <<EOF
#!/bin/sh
cd $LAB && exec claude "\$@"
EOF
chmod 0755 /usr/local/bin/homie-codex /usr/local/bin/homie-claude
grep -q 'cd /srv/homie/lab' /home/homie/.bashrc 2>/dev/null || echo 'cd /srv/homie/lab 2>/dev/null' >> /home/homie/.bashrc

echo "-- Checking AI tools as homie"
(
  cd "$LAB"
  for tool in codex claude; do
    if ! runuser -u homie -- env HOME=/home/homie PATH="$SERVICE_PATH" "$tool" --version; then
      echo "WARNING: Homie could not run $tool --version. Check /usr/local/bin/$tool in the guest. The dashboard can still run." >&2
    fi
  done
)

if [ "$MANAGE_SSHD" = 1 ]; then
  echo "-- ssh login: keys only"
  apt-get install -y -qq openssh-server >/dev/null
  cat > /etc/ssh/sshd_config.d/homie.conf <<EOF
PasswordAuthentication no
PermitRootLogin no
EOF
  systemctl enable --now ssh >/dev/null 2>&1 || true
  systemctl reload ssh >/dev/null 2>&1 || true
elif ! command -v sshd >/dev/null; then
  echo "note: no SSH server here; log in with: sudo pct enter <id>, then su - homie"
fi
echo "-- Homie web app"
install -m 0755 "$SRC/homie" /usr/local/bin/homie
install -d -m 0700 -o homie -g homie /var/lib/homie
URL="https://${CT_IP:-$(hostname -I | awk '{print $1}')}:$HOMIE_PORT"
cat > /etc/systemd/system/homie.service <<EOF
[Unit]
Description=Homie, the AI admin for this lab
After=network-online.target
Wants=network-online.target

[Service]
User=homie
Group=homie
WorkingDirectory=$LAB
Environment=HOME=/home/homie
Environment=PATH=$SERVICE_PATH
Environment=HOMIE_LISTEN=:$HOMIE_PORT
Environment=HOMIE_URL=$URL
ExecStart=/usr/local/bin/homie serve
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF
systemctl daemon-reload
systemctl enable homie >/dev/null 2>&1
/usr/local/bin/homie install-updater
systemctl restart homie
for _ in $(seq 1 20); do
  if curl -ksf --max-time 3 "https://127.0.0.1:$HOMIE_PORT/api/me" | jq -e 'has("needs_setup")' >/dev/null; then
    echo "-- Homie is answering on port $HOMIE_PORT"
    exit 0
  fi
  sleep 1
done
echo "Homie did not respond on port $HOMIE_PORT. In the guest, check systemctl status homie and journalctl -u homie." >&2
exit 1
