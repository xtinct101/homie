# Security

Homie is an admin tool. Anyone who can sign in, or who gets into the Homie LXC, should be treated as having root on your Proxmox node and in every guest. This page explains why, and what limits exist.

To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## Recommendations

- Keep Homie on a trusted network or VPN. Don't forward its port or publish it on the internet.
- Use a unique password, and check the certificate fingerprint the first time you connect.
- Give Homie its own LXC, and don't let others have shell access to it.
- Add critical workloads to the [protected names](dashboard.md#protected-names).
- Keep chats in **Read only** or **Ask before changes** unless you have a reason not to, and read each command before you approve it.
- Back up your guests somewhere Homie can't reach.

## How access works

The Homie LXC holds an SSH key for the `homie-agent` user on your node. That user can run `pct`, `qm`, `pvesh`, `pvesm` and `journalctl` as root without a password. It isn't root by name, but `pct exec` alone allows any command inside any LXC. Homie checks the node's SSH host key on every connection.

The web app uses one password. Ten wrong attempts from an address lock it out for 15 minutes. Sessions last 30 days. Signing out ends that session, and changing the password signs everyone out.

## What the permission modes protect

Homie checks the assistant's commands before they run, and the `lab` command repeats the most important checks. Both are meant to refuse deleting guests, wiping disks and removing Docker volumes. [See what each mode allows](assistant.md#permission-modes).

These checks work by recognizing commands. They catch many mistakes, but permission modes, protected names and refused commands are all guardrails, not a security boundary:

- The assistant runs as the same user that holds Homie's keys and settings.
- Pattern checks can't recognize every way to write a command.
- Logs, web pages and files the assistant reads could contain text meant to mislead it. Read approval cards before you accept them.
- In **Auto** and **Full access**, the assistant can read secrets such as `.env` files. It's told never to repeat them, but their content still goes to your AI provider.

## What leaves your network

| Destination | What is sent | When |
| --- | --- | --- |
| Your AI provider | Prompts, images and whatever the assistant reads | Only if you connect an account |
| Websites | Searches and page requests made by the assistant | Only if you connect an account |
| Image registries | Image names and tags | Every scan (six hours by default) |
| GitHub | A request for the release list, and downloads you approve | Every six hours |
| ntfy, Discord or Telegram | Alert text with guest, container and command names | Only if you set a destination |

Homie has no telemetry. Browser dictation may send audio to your browser's vendor, and Homie asks before using it. The Debian packages, Codex and Claude Code come from their own sources during installation.

## What is stored

Everything stays in the Homie LXC unless noted. These files aren't encrypted, so protect the LXC and its backups.

| Location | Contents |
| --- | --- |
| `/var/lib/homie` | Password hash, Claude token, notification address, chats, images, history, action log, TLS key |
| `/home/homie` | SSH key for the node, Codex sign-in |
| `/srv/homie/lab` | Lab notes, skills, copies of files the assistant wrote to guests, update records |
| `/etc/homie/lab.json` | Protected names |
| `/var/backups/homie` on Docker guests | Data and Compose files saved before updates |

Files the assistant writes to guests are copied into the notes repository, except those with names that suggest credentials. A password inside an ordinary file, such as a Compose file, would be copied.

## Installer and updates

`SHA256SUMS` in the installer catches a damaged download. It comes from the same place as the files, so it can't prove who made them. In-app updates are checked against the digest GitHub reports. Releases aren't signed separately, so you're trusting this GitHub repository. You can also [build from source](../CONTRIBUTING.md#build-an-installer).
