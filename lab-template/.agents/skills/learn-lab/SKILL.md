---
name: learn-lab
description: Study how the home lab is built and write down its standards. Use when standards.md is empty or out of date, when the operator asks you to learn or re-learn the lab, or before a big change in an unfamiliar area.
---

# Learn the lab

Everything here is read-only. Use `lab list` and `lab ro`. Don't change anything.

1. **Node.** `lab ro node -- pveversion`, `lab ro node -- pvesh get /nodes --output-format json`,
   `lab ro node -- pvesm status`, `lab ro node -- pvesh get /cluster/backup --output-format json`,
   `lab ro node -- cat /etc/network/interfaces`. Note storage, bridges/VLANs and backup jobs.
2. **Guests.** `lab list`, then for each guest `lab ro node -- pct config <id>` or `qm config <id>`.
   Note OS, cores, memory, disks, network, tags, onboot, and whether VMs have the guest agent.
3. **Inside each running guest.** `cat /etc/os-release`, `df -h`, `ip -br addr`,
   `systemctl list-units --type=service --state=running --no-pager`, `docker ps -a` and `docker compose ls` if Docker exists.
4. **Stacks.** For each compose project, read the top compose file and every `include:` file. Don't
   read `.env` or other secret files: the compose files name the variables, which is enough here. Learn the patterns: where files live, how apps are split,
   naming, networks, volumes and bind-mount paths, image tags, restart policies, labels, reverse proxy,
   ports, healthchecks, how updates are done.
5. **Write `standards.md`.** Describe how this lab does things as rules someone else could follow to add
   a new guest or app that fits in. Use headings: Proxmox, Guests, Networking, Docker stacks, Storage and
   backups, Security, Naming. Mark anything you're unsure about with "(check with the operator)".
6. **Write `inventory.md`.** One table of guests (ID, name, type, OS, IP, role) and one of stacks
   (guest, project, path, apps). Date it.
7. **Write `questions.md`.** Things you couldn't tell from the lab itself and need the operator to answer
   (for example "Is 111 home meant to be reachable from outside?"). One `- ` line each, short, most
   important first. No more than 8.
8. **Draft skills.** Pick 3 to 6 recurring jobs this lab would benefit from (for example adding an app
   to a stack the lab's way, creating a guest the usual way, updating a stack, diagnosing a container,
   checking backups). For each, write `.agents/skill-drafts/<name>/SKILL.md` in the format the
   `write-skill` skill describes, built on what you found in step 5 (real paths, names and commands).
   The operator reviews them in Homie and saves the ones worth keeping; don't write into `.agents/skills/` yourself.
9. Commit: `git add -A && git commit -m "Learn the lab"`.
10. Answer with a short summary: what's in the lab, the standards you're least sure of, and which skills you drafted.
