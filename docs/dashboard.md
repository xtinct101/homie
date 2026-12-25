# Using the dashboards

Homie has four pages: **Docker**, **Proxmox**, **Alerts** and **Settings**. The message box at the bottom follows you between them. **Ask Homie** buttons write a read-only question for you to edit and send.

Pages refresh about every 30 seconds from a snapshot Homie takes each minute. **Refresh** reads the lab right away. If a reading fails, Homie keeps the last one and marks it **Stale**.

## Proxmox

The overview shows node load, storage, drive health and every guest. Sort guests by ID, CPU, RAM or disk. Select one for its history, network and disk rates, latest backup and controls.

| Control | What it does |
| --- | --- |
| **Start**, **Shutdown**, **Restart** | Runs the matching `pct` or `qm` command. Shutdown and restart are clean. |
| **Snapshot** | Takes a snapshot named `homie-<date>-<time>`. Roll back in Proxmox. |

Every control shows the exact command first and waits for you to confirm.

Some things to know when reading this page:
- **Disk usage for VMs is often "Unknown"**, because Proxmox doesn't report it.
- **Backup age** is the newest archive Homie can find. It doesn't prove that a restore works.
- **Charts show peaks** for each interval, so short spikes stay visible.

## Docker

| Tab | What it shows |
| --- | --- |
| **Stacks** | Compose projects on every host, with status and available updates |
| **Containers** | Every container, including ones outside Compose, with CPU, memory and logs |
| **Hosts** | Guests that run Docker, and any Homie couldn't read |
| **Updates** | Images that differ from their registry. See [Docker updates](docker-updates.md). |

Select a container for logs (the last 300 lines), ports, restart count, resource history and its Compose file. Docker counts CPU per core, so more than 100% is normal.

**Stop** keeps containers and volumes. **Deploy** runs `docker compose up -d` for the whole project, which can recreate services whose saved configuration has changed.

### Edit a Compose file

1. Open a stack and select **View / edit** beside the file. The YAML is shown as written, including any passwords in it.
2. Make your change and select **Review save**, then confirm. Homie checks the project with `docker compose config` before replacing the file.
3. Select **Deploy** when you want the change to take effect. Saving alone doesn't touch running containers.

If the file changed on disk while you were editing, Homie refuses to overwrite it. Reopen the file and try again.

The previous version stays beside the original as `<file>.bak.<random>`. To undo a change, restore that content, save and deploy. Keep these copies out of Git and delete old ones when you no longer need them.

Homie only opens files that Compose lists for the project, up to 256 KiB. It doesn't list files pulled in through `include:`.

## Protected names

Add names under **Settings → Access → Protected**. A name matches any guest, stack, service or container that contains it, ignoring case. `db` matches `media-db` and `dbeaver`, so choose names with care.

- Controls that affect a protected item show a red warning and need an extra confirmation. Snapshots don't.
- When Homie recognizes that a command from the assistant affects a protected item, it asks you first, even in Full access.
- Homie won't update a protected container, or anything else in its Compose project.

One protected container also protects its stack and its guest.

Protection is a reminder that works by recognizing names and commands. It lowers the chance of a mistake, but it can't guarantee that a workload is never touched. Keep backups of anything critical.

## Activity

**Settings → Activity** lists recent changes made with buttons, by the assistant and by scheduled maintenance. The full log is `/var/lib/homie/audit.jsonl` in the Homie LXC.
