# Homie setup guide

[Start with a fresh installation](../README.md#install-homie) · [Return to first sign-in](../README.md#first-sign-in) · [Update Homie](homie-updates.md)

## Installation options

Run these examples as root on the Proxmox node from the extracted `homie-install-linux-amd64` directory. Choose **one** installation command. Substitute your own values. Run `bash install.sh --help` for the complete list.

| Situation | Example |
| --- | --- |
| Create a dedicated guest using the defaults | `bash install.sh` |
| Another guest already uses the default name | `bash install.sh --hostname homie-admin` |
| Use a different bridge and disk store | `bash install.sh --bridge vmbr1 --storage local-lvm` |
| The bridge has no node address | `bash install.sh --node-ip 192.0.2.10` |
| Choose the new guest ID, RAM in MiB and HTTPS port | `bash install.sh --vmid 250 --memory 4096 --port 9443` |
| Protect critical workloads during initial setup | `bash install.sh --protect database --protect gateway` |
| Explicitly provision an existing Debian LXC | `bash install.sh --into 250` |

The installer prefers Debian 13 when the node's `pve-container` package supports its point releases. Otherwise it looks for Debian 12. If no compatible template is available, it stops before creating a guest. Older installers through v0.1.4 always prefer Debian 13 when available.

New guests use DHCP on `eth0`. The node address must be reachable from inside the guest. A DHCP reservation keeps the dashboard URL stable. The installer configures one SSH destination on one Proxmox node. In a cluster, verify guest access on the selected node before relying on a cluster-wide inventory.

### Using an existing LXC

A dedicated guest is the simplest way to isolate Homie. Back up an existing guest before choosing `--into`. Confirm its ID with `pct list` and its configuration with `pct config 250`. It needs an x86-64 Debian userspace, systemd, an IPv4 address on `eth0`, working DNS and an available HTTPS port.

The installer starts the guest if needed and may raise its RAM to the requested value. It installs packages, global AI command-line tools and the Homie service. It leaves existing Docker workloads and SSH daemon settings alone. Check for existing accounts, paths and local customizations before reusing a guest. If the guest already runs Homie, use [Settings → Updates → Homie](homie-updates.md) for routine releases.

## Access and data

- **Proxmox node.** The installer creates or reuses `homie-agent` and configures passwordless sudo for `pct`, `qm`, `pvesh`, `pvesm` and `journalctl`. These tools can execute commands inside guests and change infrastructure. Protect the guest and its SSH key accordingly.
- **Homie guest.** The `homie` systemd service runs as the `homie` user. It connects over SSH using a guest-generated key and a pinned node host key. A fresh guest gets key-only SSH with root login disabled. If run via sudo by an administrator with an authorized keys file under `/home`, the installer copies that file to the guest’s Homie account.
- **Updater.** The installer enables a local systemd socket for user-approved upgrades. A separate privileged worker verifies the selected public release and restarts Homie. The dashboard does not need a sudo password or a connection to the Proxmox node for this operation.
- **Other guests.** Homie does not install a daemon in each workload. LXC commands use `pct exec`. For VM commands enable the QEMU Guest Agent in Proxmox and run it in the VM. Dashboard inventory alone does not prove commands inside a VM work.
- **Data.** Settings, chats, audit records, monitoring and TLS material live under `/var/lib/homie`. The local Git repository in `/srv/homie/lab` contains notes, skills and deployment records. Protection settings live in `/etc/homie/lab.json`. Account sessions and SSH keys can live under `/home/homie`. Keep guest backups private. Git history cannot restore application volumes.
- **External services.** GitHub release checks and registry lookups use outbound network access. Connected AI providers process prompts and tool results. Alert destinations receive configured notifications. Avoid sharing setup links, credentials, raw logs or unredacted Compose files.

## Verify the installation

Open the setup link from a trusted device. Compare the certificate fingerprint in the browser with the one printed in the terminal. If it differs, stop and verify the guest address and certificate from Proxmox.

After signing in, check the Proxmox inventory and one Docker host you recognize. A host with no Docker installations can still use the Proxmox dashboard. History starts when monitoring begins. The first registry scan starts about two minutes after the service starts.

To check from the **Proxmox node** as root, replace `250` with the guest ID printed by the installer.

```sh
VMID=250
pct status "$VMID"
pct exec "$VMID" -- systemctl is-active homie
pct exec "$VMID" -- homie version
pct exec "$VMID" -- su - homie -c 'lab list'
```

Expect a running guest, an active service, the installed version and a list of guests. The following commands also run on the node and use the same `VMID`.

## Troubleshooting

| Symptom | What to check |
| --- | --- |
| Installer cannot find `pct` or `visudo` | Use the Proxmox node’s root shell. Install the `sudo` package there if missing. |
| No template or disk storage | Check `pvesm status --content vztmpl`, `pvesm status --content rootdir` and `pveam available --section system`. |
| `unsupported debian version '13.x'` during guest creation | Check the node's [Debian template compatibility](#debian-template-compatibility) before retrying. |
| No guest address or package downloads fail | Check the bridge, DHCP, DNS and internet access from the guest. If creation already succeeded, inspect the ID before retrying with `--into`. |
| Dashboard does not open | Check the IP with `pct exec "$VMID" -- ip -4 addr show eth0`, browser access to the chosen HTTPS port, and `pct exec "$VMID" -- journalctl -u homie -n 40 --no-pager`. Logs may include the private setup link. |
| Proxmox connection fails | Run the `lab list` check above. Verify the node address and SSH reachability. Check whether SSH access rules allow `homie-agent`, then select **Retry connection**. |
| Docker services are missing | Confirm the guest is running, Docker is installed and the guest command path works. Compose controls need the Docker Compose plugin and accessible project files. |
| Installer cannot run Codex or Claude Code | Check the affected tool from the node with `pct exec "$VMID" -- su - homie -c 'codex --version; claude --version'`. The dashboards work independently of AI sign-in. |
| The subscription or available models look outdated | In **Settings → AI**, select **Refresh plan and models** next to the connected account. Check the account email. Homie lists models the provider currently reports. |
| Learn my lab is unavailable | Check the live Proxmox connection and sign in to one AI account. If learning already ran, select **Resume review**. |

### Debian template compatibility

On the Proxmox node, run `pveversion -v | grep pve-container` and `pct list`. Proxmox added support for Debian 13 point releases in [pve-container 5.3.1 for VE 8](https://forum.proxmox.com/threads/proxmox-8-4-12-and-debian-13-1-lxc-containers.171432/) and [6.0.10 for VE 9](https://github.com/proxmox/pve-container/blob/master/debian/changelog). If the package is older, use the node's normal update process or use a Debian 12 template.

If the failed guest ID or name still appears, inspect it with `pct config <ID>` before taking further action. Do not delete it or point `--into` at it based on the error alone. Once you confirm no guest remains from the failed attempt and the template is supported, rerun `bash install.sh` from the extracted directory.

### Lost setup link or password

Before setting a password, retrieve the setup code privately. Open the guest HTTPS address and enter it in **Setup code**.

```sh
pct exec "$VMID" -- jq -r .setup_code /var/lib/homie/config.json
pct exec "$VMID" -- openssl x509 -in /var/lib/homie/tls.crt -noout -fingerprint -sha256
```

If you forgot an existing password, the next commands invalidate it and restart Homie. Wait for active work to finish. Replace the example URL with the real guest address and port. Use the new private link immediately.

```sh
pct exec "$VMID" -- su - homie -c 'homie reset-password -url https://192.0.2.20:8443' &&
pct exec "$VMID" -- systemctl restart homie
```

## Using the console

Select **Agent** for chat history and new conversations. The message box follows you between dashboards. **Ask Homie** opens a draft that you can edit before sending. Use **+** for suggestions. Voice input depends on browser support and may use online speech processing.

Paste a screenshot into the message box, drop images onto it or choose the paperclip. You can attach up to four images per message, with or without text. Select a preview to enlarge it or **×** to remove it. Use a model that accepts images.

Each original can be up to 20 MiB. The browser prepares a still PNG or JPEG up to 2048 pixels per side and 2 MiB before upload. Redact credentials and private details first. Sending shares the images with the selected AI provider. Homie stores its copies with the conversation under `/var/lib/homie/conversations`. Deleting the conversation removes those local copies. Backups and provider records have their own retention policies.

| Chat mode | What it allows |
| --- | --- |
| Read only | Inspect the lab and update Homie’s own notes. |
| Ask before changes | Ask for approval before changing the lab. This is the default. |
| Auto | Read secrets and perform routine changes. Risky or protected actions still prompt. |
| Full access | Perform broader operations including reboots and credential changes. Protected targets and hard restrictions still apply. |

Use **Settings → Access** to check protected names and the starting mode for new chats. Use **Settings → Lab** to configure the daily check and an optional ntfy topic, Discord webhook or Telegram destination. Save it, then choose **Send a test**. The daily AI check runs only after you finish the lab review. If the scheduled time has already passed, the first check may start shortly after review.

## Building from source

For development, use Git and Go 1.26 or later. These commands build a local `dev` binary and print its version. They leave your lab unchanged. To provision a guest, follow the [installation guide](../README.md#install-homie) on your Proxmox node.

```sh
git clone https://github.com/xtinct101/homie.git
cd homie
go build -trimpath -o homie ./cmd/homie
./homie version
```

Run `go vet ./...`, `go test -race ./...` and `python3 -m unittest discover -s tests` to check the source locally.
