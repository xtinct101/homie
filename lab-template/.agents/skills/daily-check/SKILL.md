---
name: daily-check
description: The daily lab health check. Use when Homie's daily check runs or the operator asks "is everything OK?" / "check the lab". Read-only; for fixing something, answer first and let the operator ask.
---

# Daily lab check

Read-only: use `lab list`, `lab ro` and `lab monitor` only. Don't change anything, and don't ask to.
Keep it quick: a look at each area, deeper only where something is off.

1. **Monitoring.** Read `lab monitor alerts`. Include active or recently resolved incidents. Call out missing or stale data.
2. **Node.** `lab ro node -- pvesm status` (storage over 85% full is a finding, over 95% critical),
   `lab ro node -- pvesh get /cluster/resources --type node --output-format json` for memory and load,
   and `lab ro node -- journalctl -p err --since -24h --no-pager | tail -50` for errors worth a mention.
3. **Backups.** `lab ro node -- pvesh get /cluster/backup --output-format json` for the jobs, and
   `lab ro node -- journalctl -u pvescheduler --since -26h --no-pager | tail -80` for how last night's
   run went. A guest with no backup in the last 26 hours (when a job covers it) is a finding.
4. **Guests.** `lab list --json`: a guest with `onboot` that isn't running is critical. In each running
   guest: `df -h` (any mount over 85%), `free -m`, and `systemctl --failed --no-pager`.
5. **Containers.** In each guest with Docker: `docker ps -a --format '{{.Names}}\t{{.Status}}'`.
   Restarting, unhealthy, or exited with a non-zero code (when its restart policy says it should run)
   is a finding; read `docker logs --tail 50` for the likely cause.
   Read `lab monitor updates` for registry coverage. Distinguish missing or stale checks, exclusions and failures from current images. Routine updates already have a native summary. Do not duplicate them as incidents. Follow the check prompt for release research and requested maintenance recommendations. Report only the requested candidate keys. A recommendation never authorizes you to run commands that change a workload.
6. **Inventory.** If guests or stacks changed since `inventory.md` was written, update it and
   `git add inventory.md && git commit -m "Inventory: <date>"`.
7. **Answer.** Start with one line: "All good" or how many things need a look. Then a short list,
   most serious first, each with where it is, what you saw, and the likely cause. No list when all is good.

End the answer with a findings block, exactly like this, `[]` when there are none. Homie reads it to
show the Alerts page and to send a notification summary:

```findings
[
  {"kind": "Disk", "level": "warning", "title": "media root disk 91% full", "detail": "/ on 110 media: 91% (7.2 of 8 GB); /var/lib/docker is 5.1 GB", "where": "110 media"}
]
```

- `kind`: one short word: Disk, Memory, Backups, Restarts, Guest, Service, Storage, Updates, Errors.
- `level`: `warning`, or `critical` for something down or about to fail.
- `title`: under 60 characters, readable on a phone.
- `where`: the guest (`110 media`), `node`, or `media/sonarr` for a container. Keep it the same from
  day to day for the same problem, so a dismissed finding stays dismissed.
