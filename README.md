# Homie

An AI admin for a Proxmox home lab. You chat with it in a browser like you would with Claude or
ChatGPT on the desktop, and it works on the lab for real: it reads the node and guests, runs Docker
stacks, and checks the permission mode you choose before changes. Each conversation runs on Codex (ChatGPT plan) or
Claude Code (Claude plan), your pick.

[Releases](https://github.com/xtinct101/homie/releases) · [Update guide](docs/homie-updates.md)

## Install

Replace the example SSH destination and guest below with your own. The installer needs Go on your Mac and sudo on the Proxmox node.

```sh
./deploy-from-mac.sh admin@pve.example.org --into ops
```

Or on the node itself, in a copy of this repo: `sudo bash install.sh --into ops` (it builds Homie
if Go is installed there).

It installs Homie into the `ops` LXC (or a new `homie` LXC without `--into`), sets up a node user
`homie-agent` whose sudo covers only `pct`, `qm`, `pvesh`, `pvesm` and `journalctl`, starts native monitoring,
and prints a setup link. Nothing is installed on other guests.
For routine upgrades, open **Settings → Updates → Homie**. The release checker notifies you and offers a manual update bundle. See [private repository access, updating and publishing releases](docs/homie-updates.md). Use the full installer for initial setup or provisioning changes.

Use `--protect NAME` for each critical workload during installation. Verify protected names in Settings before enabling maintenance.

Options: `--into ID|name`, `--port 8443`, `--memory MB`, `--protect NAME`, and for a new
LXC `--vmid`, `--storage`, `--bridge`, `--node-ip`.

## First run

Open the link, set a password, sign in to ChatGPT and/or Claude, then let Homie study the lab
(read-only). You review the standards and skills it wrote before it saves them.

## How it's put together

| Piece | Where | What |
| --- | --- | --- |
| Web app | `homie serve` (systemd `homie`), data in `/var/lib/homie` | Chat, Proxmox, Docker, Alerts, Settings |
| `lab` | `/usr/local/bin/lab` | How the agent reaches the lab. `lab ro` runs checked read-only commands, `lab run`/`sh`/`put` make changes under the selected mode, `lab monitor` reads capabilities, image updates, incidents and metric history |
| Lab notes | `/srv/homie/lab` (git) | `AGENTS.md`, `standards.md`, `inventory.md`, `questions.md`, `notes/`, skills in `.agents/skills` |
| Monitoring | `/var/lib/homie/monitor` | Seven days of local metrics, active incidents and the last 100 recoveries |

## Console

Docker opens first. Use the resource tree to switch hosts, guests and containers. On smaller screens, use the dashboard lists. The message box stays at the bottom of each signed-in page. Send a message or select **Agent** to open chat on the right. On phones, the conversation fills the workspace.

Use **+** in the message box for suggested questions. Pick permissions, model and effort beside it. The microphone dictates one phrase and the waveform starts continuous dictation on supported browsers. Your browser may process audio online. You can review or edit the text before sending.

Open **Agent** for **Chat history** and **New conversation**. Drafts stay in the tab while navigating. The **•••** menu includes **Collapse all**, which hides prompts, commands and other activity while keeping Homie’s replies visible. Expand individual steps to inspect commands and output. **Ask Homie** prepares a read-only draft with a removable history reference when a metric is available.

## Native dashboards

- **Proxmox** shows nodes, storage, backup ages, LXCs and VMs. Select a guest for trends, power controls, snapshots and its Docker workloads.
- **Docker** groups existing Compose projects by host. Open a stack to view or edit a source file, start, stop, restart, or deploy saved changes. Open a container for metrics, ports, logs and individual controls.
- **Docker → Updates** checks running images every six hours by default and lists digest changes, comparable versions and missing checks. Review, defer or skip each candidate. See [deployment and recovery requirements](docs/monitoring.md#docker-updates) before applying an update.
- **Settings → Updates** separates Homie releases from container maintenance. Containers default to manual deployment. Enroll stateless services for [scheduled maintenance](docs/monitoring.md#automatic-maintenance). Rules allow patches. AI managed also allows minor releases after a clean daily review.
- **Alerts** combines monitoring, the image update summary and daily checks. Acknowledge a problem without removing its history. Ask Homie opens a read-only draft for review.

Homie no longer installs or contacts Pulse. Existing Pulse deployments, credentials and volumes remain in place on upgrades. Native history begins at first startup. See [collection, edit safety and upgrade notes](docs/monitoring.md).

Forgot the password: the installer prints the command that resets it and gives you a new setup link.

Tests: `go test ./... && python3 -m unittest tests/test_lab.py`
