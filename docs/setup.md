# Installation

The [README](../README.md#install) has the quick version. This page covers requirements, options, backup and removal.

## Requirements

| | |
| --- | --- |
| **Node** | x86-64, Proxmox VE 8 or 9, a root shell, `sudo` and `curl` |
| **Storage** | One store for container disks and one for templates |
| **Network** | DHCP on the bridge, DNS, internet access, and SSH from the new LXC back to the node |
| **Browser** | Must reach the LXC over HTTPS on port 8443 |
| **VMs** | The QEMU guest agent, enabled in Proxmox and running in the VM, for anything beyond status and power |
| **Docker guests** | Docker with the Compose plugin. [Updating images](docker-updates.md#requirements) needs a little more. |

You don't need Docker on the Proxmox node, or Go, Git or a GitHub account.

## Installation options

Run these as root on the node, from the extracted `homie-install-linux-amd64` folder. Combine options as needed.

| You want to | Command |
| --- | --- |
| Use the defaults | `bash install.sh` |
| Use another name, because `homie` is taken | `bash install.sh --hostname homie-admin` |
| Use another bridge and disk store | `bash install.sh --bridge vmbr1 --storage local-zfs` |
| Choose the guest ID, RAM (MiB) and port | `bash install.sh --vmid 250 --memory 4096 --port 9443` |
| Set the node address, if the bridge has none | `bash install.sh --node-ip 192.0.2.10` |
| Protect workloads from the start | `bash install.sh --protect database --protect gateway` |
| Install into an existing Debian LXC | `bash install.sh --into 250` |

`bash install.sh --help` lists every option. Use a port of 1024 or higher, because Homie doesn't run as root. The first `--protect` replaces the default protected name, `live-trading`.

The installer uses Debian 13 when your node supports it, and Debian 12 otherwise. New LXCs use DHCP, so add a DHCP reservation to keep Homie's address stable.

### Using an existing LXC

A dedicated LXC is simpler and safer. If you do use `--into`, back up the guest first and check its ID with `pct list`. It needs x86-64 Debian with systemd, an IPv4 address on `eth0`, working DNS and a free HTTPS port.

The installer may start the guest and raise its RAM to 4096 MiB (or your `--memory` value). It installs packages and the AI command-line tools globally. It leaves Docker and the SSH server settings alone.

Don't use `--into` for routine upgrades. See [Updating Homie](homie-updates.md).

## What the installer changes

**On the node:**
- Creates the user `homie-agent`.
- Adds `/etc/sudoers.d/homie-agent`, which allows `pct`, `qm`, `pvesh`, `pvesm` and `journalctl` as root without a password.
- Authorizes the Homie LXC's SSH key for that user.

**In the Homie LXC:**
- Installs the Homie service, the `lab` command, Codex and Claude Code.
- Creates the `homie` user that runs them.
- In a new LXC, allows SSH with keys only and blocks root login. If you ran the installer through `sudo`, your own authorized keys are copied to the `homie` user.

**In your other guests:** nothing. [Security](security.md) explains what this access means in practice.

## Verify the installation

On the node, as root. Replace `250` with the ID the installer printed.

```sh
VMID=250
pct exec "$VMID" -- systemctl is-active homie
pct exec "$VMID" -- homie version
pct exec "$VMID" -- su - homie -c 'lab list'
```

You should see `active`, a version number and your guests. The first image scan starts about two minutes after Homie does. Charts fill in as samples arrive.

## Set the time zone

The daily check and maintenance window use the Homie LXC's time zone, which is normally UTC on a new guest. To match the node:

```sh
pct set "$VMID" --timezone host
pct reboot "$VMID"
```

## Use your own address or certificate

**Reverse proxy.** Keep Homie on HTTPS and proxy to `https://<guest-ip>:8443`. Trust `/var/lib/homie/tls.crt` in the proxy. Turn off response buffering, because chats use a live stream, and allow 12 MiB request bodies for image attachments. Sign-in throttling is per address, so behind a proxy all clients share one limit.

Then set the address used for links in alerts. In the LXC, run `systemctl edit homie` and add:

```ini
[Service]
Environment=HOMIE_URL=https://homie.example.org
```

Run `systemctl restart homie` to apply it.

> [!NOTE]
> Homie can also serve plain HTTP or listen on a single address, but the updater expects HTTPS on `127.0.0.1` at the port set by the installer. Changing either breaks updates.

**Your own certificate.** Replace `tls.crt` and `tls.key` in `/var/lib/homie`, keep them owned by `homie` with the key at mode `0600`, and restart Homie.

**Changed IP address.** The built-in certificate lists the addresses the guest had when it was created. To make a new one, delete `/var/lib/homie/tls.crt` and restart. You'll need to verify the new fingerprint. Update `HOMIE_URL` as above so alert links work.

## Back up Homie

Include the LXC in your normal Proxmox backup job. That covers settings, chats, monitoring history, lab notes and keys. These backups contain credentials, so store them as carefully as you would a password.

## Remove Homie

There's no uninstaller. Remove the guest and the node access yourself.

**A dedicated LXC.** On the node, check that the ID is Homie's before you destroy it. This deletes its chats, notes and settings.

```sh
pct config "$VMID" | grep hostname
pct stop "$VMID"
pct destroy "$VMID"
```

**An LXC you chose with `--into`.** As root in that guest:

```sh
systemctl disable --now homie homie-updater.socket
rm /etc/systemd/system/homie.service /etc/systemd/system/homie-updater.socket /etc/systemd/system/homie-updater@.service
systemctl daemon-reload
rm /usr/local/bin/homie /usr/local/bin/lab /usr/local/bin/homie-codex /usr/local/bin/homie-claude
```

Homie's data stays in `/var/lib/homie`, `/var/lib/homie-updater`, `/etc/homie`, `/srv/homie`, `/var/backups/homie` and `/home/homie`. Look through it and delete what you don't need. Codex and Claude Code are global npm packages, so remove them only if nothing else uses them.

**On the node, in both cases,** remove Homie's access:

```sh
rm /etc/sudoers.d/homie-agent
userdel -r homie-agent
```

If you signed in to an AI account or added a GitHub token, revoke those with the provider as well.

Homie doesn't remove what past actions left in your guests: update backups in `/var/backups/homie`, `homie-rollback` images, `.bak` copies beside Compose files, and Proxmox snapshots named `homie-…`.
