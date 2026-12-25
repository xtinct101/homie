# Homie

**Homie is a self-hosted dashboard and optional AI assistant for a Proxmox home lab.** Open it in a browser to see your VMs, Linux containers (LXCs) and Docker services together. When something breaks, inspect metrics and logs yourself or ask Homie to investigate.

[Install Homie](#install-homie) · [First sign-in](#first-sign-in) · [Setup help](docs/setup.md) · [Update an existing installation](docs/homie-updates.md)

## What can I do with it?

| I want to… | Where to start |
| --- | --- |
| Find out why a VM is slow | **Proxmox** shows guest history, node load, storage usage and backup ages. Open a guest for snapshot and power controls. |
| Check a service that keeps restarting | **Docker** groups Compose stacks by host. Inspect a container’s logs, ports and memory, or review its Compose file before editing. |
| See what changed overnight | **Alerts** shows incidents and recoveries. Connect an assistant for a daily lab check and configure optional phone notifications. |
| Review pending image updates | **Docker → Updates** compares running images with registries. Review the proposed image, backup requirements and rollback plan, or defer the update. |
| Ask for help in plain language | **Agent** can investigate across guests, explain its evidence and propose changes. You choose the permission mode for each conversation. |
| Troubleshoot a screenshot | Paste an image into the message box, drag it in or select the paperclip. Review the preview and remove sensitive details before sending. |

Monitoring and manual controls work without an AI account. For chat, lab discovery notes and daily AI checks, connect ChatGPT through Codex or Claude through Claude Code. You can use either or both.

## Before you install

- **Host** — An x86-64 Proxmox VE node with a root shell, `sudo`, `curl` and outbound internet access. Run the commands on the node itself, for example in **Proxmox → your node → Shell**.
- **Resources** — The default installation creates one unprivileged Debian LXC named `homie` with 2 CPU cores, 4 GiB of RAM and a 16 GiB disk. You need storage for a container root disk and a Debian template.
- **Network** — The guest needs IPv4 DHCP on `vmbr0`, DNS, internet access for packages and SSH access back to the node. Your browser must reach the guest over HTTPS on port `8443`. [Different bridge, storage or existing guest?](docs/setup.md#installation-options)
- **Guests** — Homie reaches LXCs through Proxmox. Commands inside VMs require the QEMU Guest Agent. Docker controls use the Docker installation in each managed guest. You do not need Docker on the Proxmox node.

> **Treat Homie like an admin console.** The installer creates a node account with powerful guest-management privileges. Keep the UI on a trusted LAN or VPN, and keep the setup link private. Review [what the installer changes](docs/setup.md#access-and-data) before running it.

## Install Homie

For a **new installation**, run the following in a root shell on your Proxmox node. The [latest stable installer](https://github.com/xtinct101/homie/releases/latest) includes the Homie binary and setup files. You don’t need Go, Git or a GitHub account.

```sh
mkdir -p /root/homie-setup && cd /root/homie-setup &&
curl -fL https://github.com/xtinct101/homie/releases/latest/download/homie-install-linux-amd64.tar.gz -o homie-install.tar.gz &&
tar -xzf homie-install.tar.gz &&
cd homie-install-linux-amd64 &&
sha256sum -c SHA256SUMS &&
bash install.sh
```

The checksums catch damaged downloads. For independent inspection, review [the installer](install.sh) and [guest setup](guest-setup.sh) before running the last command.

The installer prints the new guest ID, a private setup link and a certificate fingerprint. Look for **OK: Homie can see your guests.** If the name `homie` is taken, the installer stops so you can [choose a different name or explicitly select a guest](docs/setup.md#installation-options).

Already running Homie? Use **Settings → Updates → Homie** and the [update guide](docs/homie-updates.md). The versioned update archive serves a different purpose from the installer above.

## First sign-in

1. **Create your admin password.** Open the private link from the installer. Verify the address and compare the self-signed certificate’s SHA-256 fingerprint with the terminal output. Choose a unique password.
2. **Check Proxmox.** Match the node and guest count against your Proxmox inventory. Select **Explore dashboards** to start monitoring immediately. You can return through **Settings → Lab → Continue setup**.
3. **Protect important services.** Add names of guests, projects or containers that should always prompt for approval. Partial names match too. You can edit these in **Settings → Access**.
4. **Connect an assistant if you want one.** Choose **Sign in with ChatGPT** or **Sign in with Claude** and follow the prompts. The selected provider processes prompts and lab information the assistant reads. You can leave the model preferences at their defaults.
5. **Select Learn my lab.** Homie inspects your lab in Read only mode and writes local notes. Review its inventory, correct the conventions, and save or skip suggested skills. **Finish review** enables the daily AI check, scheduled for 08:00 in the Homie guest’s time zone by default. Change or disable it in **Settings → Lab**.

### Try a first investigation

Open **Proxmox** and choose a guest. In the message box select **Read only** and ask:

> Which guests need attention today? Check disk usage, recent backups and restarting containers. Tell me what you couldn’t verify.

Check the commands and results in the conversation. New installs start chats in **Ask before changes** mode. **Auto** and **Full access** allow more actions without confirmation. These modes govern the assistant. Dashboard actions and scheduled Docker maintenance have separate controls.

## Keeping Homie and your services up to date

| | What happens automatically | What you control |
| --- | --- | --- |
| **Homie** | Checks public GitHub releases every six hours. | Review the release and choose **Update to…** in Settings. Installation always requires confirmation. [One-time setup for older installs](docs/homie-updates.md). |
| **Docker services** | Scans running images every six hours by default. | Deployment starts in manual mode. You can [enroll individual services](docs/monitoring.md#automatic-maintenance) in scheduled maintenance. |

For a manual update without a Docker health check, Homie verifies the image, watches for crashes or restarts for 30 seconds and checks that the web page still responds, if there is one. Test the application afterward. A failing health check still blocks deployment.

## Next steps

- [Setup options, troubleshooting and password recovery](docs/setup.md)
- [Using the dashboard, permission modes and local data](docs/setup.md#using-the-console)
- [Monitoring, backups and container update safety](docs/monitoring.md)
- [Releases](https://github.com/xtinct101/homie/releases) · [MIT license](LICENSE)
