# Troubleshooting

Commands here run as root on the Proxmox node. Set `VMID` to the ID of your Homie LXC first, for example `VMID=250`. Run `pct list` if you don't know it.

## Installation

| Message or symptom | What to do |
| --- | --- |
| `this isn't a Proxmox node (pct not found)` | Run the installer on the node itself, not in a guest or on your computer. |
| `Install sudo on the Proxmox node first` | Run `apt install sudo`, then retry. |
| `LXC … already uses 'homie'` | Choose another name with `--hostname`. If that guest is Homie, [update it](homie-updates.md) instead. |
| `no storage holds containers` or `templates` | In Proxmox, allow **Container** and **Container template** content on a store, or pass `--storage`. |
| `bridge vmbr0 not found` | Pass your bridge with `--bridge`. |
| `the LXC got no IPv4 address` | Check DHCP on that bridge. The LXC already exists, so retry with `bash install.sh --into <ID>`. |
| `cannot resolve deb.debian.org` | Fix DNS in the guest, then retry with `--into <ID>`. |
| `No Debian 12 template available` or `unsupported debian version` | Your `pve-container` package is too old for current Debian 13 templates. See below. |
| `port 8443 is already in use` | Pass another one with `--port`. |

If a guest was left behind by a failed attempt, look at it with `pct config <ID>` before you delete or reuse it.

**Debian 13 templates** need `pve-container` 5.3.1 or later on Proxmox VE 8, and 6.0.10 or later on VE 9. Check yours with `pveversion -v | grep pve-container`, update the node as you normally would, and run the installer again.

## The page doesn't open

```sh
pct exec "$VMID" -- systemctl status homie --no-pager
pct exec "$VMID" -- ip -4 addr show eth0
pct exec "$VMID" -- journalctl -u homie -n 40 --no-pager
```

- Use `https://`, the current IP address and the right port.
- If the address changed, add a DHCP reservation and see [changed IP address](setup.md#use-your-own-address-or-certificate).
- Before you set a password, the log contains your private setup link. Remove it before sharing the log.

## Homie can't see Proxmox

```sh
pct exec "$VMID" -- su - homie -c 'lab list'
```

If this fails, the LXC can't reach the node over SSH. Check that:
- the node's address hasn't changed. It's set in `/home/homie/.ssh/config` and `/home/homie/.ssh/known_hosts` in the LXC.
- a firewall isn't blocking SSH from the LXC to the node.
- the node's SSH settings allow `homie-agent`, if you use `AllowUsers` or `AllowGroups`.

`Host key verification failed` means the node's SSH key isn't the one Homie recorded. If you reinstalled the node or replaced its keys, run the installer again with `--into "$VMID"`. If you didn't, find out why it changed first.

## A guest or its containers are missing

- **VMs:** enable the QEMU guest agent in the VM's Proxmox options, install `qemu-guest-agent` in the VM, then stop and start the VM.
- **Clusters:** Homie can only run commands on guests that live on the node it was installed from.
- **Docker shows as Incomplete:** open the guest on the **Docker → Hosts** tab, and try `docker ps` in that guest.
- **A stack is missing but its containers show:** Homie needs the Docker Compose plugin (`docker compose`), not the old `docker-compose` program.

## The assistant doesn't work

- **Not installed, or it won't start:** run `pct exec "$VMID" -- su - homie -c 'codex --version; claude --version'`. To reinstall, see [updating Codex and Claude Code](homie-updates.md#update-codex-and-claude-code).
- **Signing in to ChatGPT fails:** check that your account or workspace allows signing in with a device code.
- **Signing in to Claude fails:** select **Sign in with Claude** again for a new link, or paste a token from `claude setup-token`.
- **A model is missing:** select **Refresh plan and models** in **Settings → AI**.
- **"This conversation is read-only":** switch the mode under the message box.
- **Learn my lab is grayed out:** Homie needs a working Proxmox connection and one connected AI account.
- **The daily check doesn't run:** look for the reason in **Alerts**. Finish the lab review first, and check the time and [time zone](setup.md#set-the-time-zone).

## Lost password or setup link

**You haven't set a password yet.** Get the setup code, then enter it at Homie's address:

```sh
pct exec "$VMID" -- jq -r .setup_code /var/lib/homie/config.json
```

**You forgot your password.** This clears it and prints a new setup link. Replace the address with yours.

```sh
pct exec "$VMID" -- su - homie -c 'homie reset-password -url https://192.0.2.20:8443' &&
pct exec "$VMID" -- systemctl restart homie
```

**You need the certificate fingerprint again:**

```sh
pct exec "$VMID" -- openssl x509 -in /var/lib/homie/tls.crt -noout -fingerprint -sha256
```

## Still stuck?

[Open an issue](https://github.com/xtinct101/homie/issues) with your Homie version, your Proxmox version and the exact error. Remove passwords, tokens, setup links and private addresses first.
