# Homie

[![CI](https://github.com/xtinct101/homie/actions/workflows/ci.yml/badge.svg)](https://github.com/xtinct101/homie/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/xtinct101/homie)](https://github.com/xtinct101/homie/releases/latest)
[![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**Homie is a self-hosted dashboard and optional AI admin for a Proxmox home lab.** It shows your VMs, Linux containers (LXCs) and Docker services in one place, warns you when something breaks, and can investigate and fix problems with you in plain language.

![The Proxmox page, with node load, storage, a disk warning and the guest list](docs/images/proxmox.png)

*Screenshots show the real app with sample data.*

[Install](#install) · [First steps](#first-steps) · [How it works](#how-it-works) · [Documentation](docs/README.md) · [Releases](https://github.com/xtinct101/homie/releases)

## What it does

- **Watches your lab.** CPU, memory, disk, SMART health, backup age and container health, sampled every minute with seven days of history. Alerts can go to ntfy, Discord or Telegram.
- **Manages guests and containers.** Start, stop, restart and snapshot guests. Read logs, edit Compose files and deploy stacks. Homie shows you what it will do before it does it.
- **Reviews Docker updates.** Homie compares running images with their registries, backs up what it can, updates one service at a time and checks the result. Updates stay manual unless you enroll a service.
- **Investigates with AI, if you want it.** Connect a ChatGPT or Claude account and ask questions about your lab. You choose how much the assistant may do on its own.

Everything except chat, lab notes and the daily AI check works without an AI account. You don't install anything on your other guests.

![A chat about a restarting container. Homie explains the cause and waits for approval to run the fix.](docs/images/agent-approval.png)

## Is it a fit?

Homie is young software (0.1.x) built for one person running one Proxmox node.

| You need | Not supported today |
| --- | --- |
| An x86-64 node running Proxmox VE 8 or 9 | ARM hosts, or Proxmox-free installs |
| Guests that run Linux | Windows guests, beyond basic status and power controls |
| Docker with the Compose plugin, for container features | Podman, Kubernetes |
| One admin password | Several users or roles |

In a cluster, Homie lists guests on every node but can only run commands on guests that live on the node you install it from.

## Install

> [!WARNING]
> **Treat Homie like root access to your lab.** The installer gives it an account on the node that can run commands inside every guest. Keep it on a trusted network or VPN, and never expose it to the internet. Read [what it can access](docs/security.md) first.

You need a root shell on the Proxmox node (**your node → Shell** in the Proxmox UI), with `sudo` and `curl` installed. The installer creates one unprivileged Debian LXC named `homie` with 2 cores, 4 GiB of RAM and a 16 GiB disk, on `vmbr0` with DHCP.

```sh
mkdir -p /root/homie-setup && cd /root/homie-setup &&
curl -fL https://github.com/xtinct101/homie/releases/latest/download/homie-install-linux-amd64.tar.gz -o homie-install.tar.gz &&
tar -xzf homie-install.tar.gz &&
cd homie-install-linux-amd64 &&
sha256sum -c SHA256SUMS &&
bash install.sh
```

To read the scripts before they run, leave off the last line, open `install.sh` and `guest-setup.sh`, then run `bash install.sh`.

When it finishes, look for `OK: Homie can see your guests.` Below that are a private setup link and a certificate fingerprint. You'll use both in the next step.

Different bridge, storage, port or an existing LXC? See [installation options](docs/setup.md#installation-options). Something failed? See [troubleshooting](docs/troubleshooting.md).

## First steps

1. **Open the setup link and choose a password.** Your browser will warn about the self-signed certificate. Compare its SHA-256 fingerprint with the one in the terminal before you continue.
2. **Check the guest count.** If it matches Proxmox, select **Explore dashboards**. You can stop here and use Homie without AI.
3. **Protect what matters.** Add the names of guests, stacks or containers that need extra care, such as your router or database.
4. **Connect an assistant (optional).** Sign in with ChatGPT or Claude. The provider you choose processes your prompts and the lab data the assistant reads.
5. **Select Learn my lab.** Homie studies your lab in read-only mode, then writes notes for you to review. Finishing the review turns on the daily AI check.

Then open **Agent**, choose **Read only** and try:

> Which guests need attention today? Check disk usage, recent backups and restarting containers. Tell me what you couldn't verify.

New chats start in **Ask before changes**, where Homie shows you a command and waits before it changes your lab. [More about the assistant](docs/assistant.md)

## How it works

```mermaid
flowchart LR
    B[Your browser] -->|HTTPS :8443| H
    subgraph L[Homie LXC]
        H[Homie server] --> A[Codex or Claude Code]
        H --> C[lab command]
        A --> C
    end
    C -->|SSH, pinned host key| N[Proxmox node]
    N -->|pct exec| X[LXCs]
    N -->|QEMU guest agent| V[VMs]
    A -.->|only if you connect one| P[AI provider]
    H -.-> R[Image registries and GitHub]
```

Homie is one Go program running in its own LXC. It reaches your guests through the Proxmox node, using a small command called `lab`. Dashboard buttons and the assistant use the same route. Homie also tries to recognize dangerous commands, such as deleting a guest or wiping a disk, and refuse them.

These checks reduce accidents. They aren't a security boundary. [Read the security model](docs/security.md).

## Documentation

| Guide | What's in it |
| --- | --- |
| [Installation](docs/setup.md) | Requirements, options, existing LXCs, backup and removal |
| [Using the dashboards](docs/dashboard.md) | Proxmox and Docker pages, Compose editing |
| [The assistant](docs/assistant.md) | AI accounts, permission modes, lab notes, daily check |
| [Monitoring and alerts](docs/monitoring.md) | What triggers an alert, phone notifications |
| [Docker updates](docs/docker-updates.md) | Reviewing, automating and recovering updates |
| [Updating Homie](docs/homie-updates.md) | In-app and manual updates |
| [Security](docs/security.md) | Access, stored data, network traffic |
| [Troubleshooting](docs/troubleshooting.md) | Install failures, missing guests, lost password |
| [Reference](docs/reference.md) | Commands, settings, files, limits |

## Contributing

Bug reports and ideas are welcome in [issues](https://github.com/xtinct101/homie/issues). [CONTRIBUTING.md](CONTRIBUTING.md) explains how to run Homie locally with a fake lab. Please report security problems as described in [SECURITY.md](SECURITY.md), not in a public issue.

Homie is released under the [MIT license](LICENSE). It isn't affiliated with Proxmox, Docker, OpenAI or Anthropic.
