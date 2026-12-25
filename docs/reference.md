# Reference

## `homie`

Run in the Homie LXC. The service runs `homie serve`.

| Command | What it does |
| --- | --- |
| `homie serve` | Runs the web app and background jobs |
| `homie version` | Prints the version |
| `homie setup-link` | Prints the setup link, or the normal address once a password is set |
| `homie reset-password` | Clears the password and prints a new setup link. Restart the service afterward. |
| `homie monitor …` | Prints monitoring data as JSON. Use it through `lab monitor`. |

Run `setup-link` and `reset-password` as the `homie` user so that files keep the right owner. Add `-url` with Homie's address to get a correct link.

### Settings

The installer sets these in `homie.service`. To change one, use `systemctl edit homie`, since the installer rewrites the main file.

| Variable | Flag | Default | Purpose |
| --- | --- | --- | --- |
| `HOMIE_URL` | `-url` | LAN address | Address used in setup and notification links |
| `HOMIE_LISTEN` | `-listen` | `:8443` | Listening address and port |
| `HOMIE_HTTP=1` | `-http` | off | Serve plain HTTP. [This breaks updates.](setup.md#use-your-own-address-or-certificate) |
| `HOMIE_DATA` | `-data` | `/var/lib/homie` | Data folder |
| `HOMIE_LAB_DIR` | `-lab-dir` | `/srv/homie/lab` | Lab notes |
| `HOMIE_LAB_CONFIG` | `-lab-config` | `/etc/homie/lab.json` | Settings for the `lab` command |
| `HOMIE_LAB_BIN` | `-lab` | `lab` | The `lab` program |
| `HOMIE_CODEX`, `HOMIE_CLAUDE` | | `codex`, `claude` | The AI programs |

Everything else is in the web app under **Settings**.

## `lab`

Homie and the assistant use this command to reach your guests. You can use it too, as the `homie` user. A target is `node`, a guest ID such as `110`, or a guest name such as `media`.

| Command | What it does |
| --- | --- |
| `lab list` | Lists guests. Add `--json` for full details. |
| `lab ro media -- docker ps` | Runs a command only if it's on the read-only list. Hides passwords it recognizes in `docker inspect` and `docker compose config`. |
| `lab run media -- docker restart app` | Runs any command that isn't blocked |
| `lab sh media 'df -h \| sort'` | Runs a shell script, for pipes and redirects |
| `lab put media /opt/app/compose.yml < file` | Writes a file and keeps a copy in the notes repository |
| `lab monitor alerts` | Current and recent alerts |
| `lab monitor history guest/110 24h` | Peak CPU, memory and disk percentages. Ranges are `1h`, `4h`, `12h`, `24h` and `7d`. `-1` means no reading. |
| `lab monitor updates` | Results of the last image scan |
| `lab monitor capabilities` | Homie's features and current settings |

> [!CAUTION]
> In a terminal, `lab run`, `lab sh` and `lab put` don't ask for approval. Commands that Homie recognizes as touching a protected name fail unless you add `--protected`, as in `lab run --protected media -- …`.

History keys look like `guest/110`, `node/pve`, `storage/pve/local` and `container/110/<full-id>`.

### `/etc/homie/lab.json`

| Key | Default | Purpose |
| --- | --- | --- |
| `node_ssh` | `pve` | SSH host from `/home/homie/.ssh/config` |
| `node_name` | set by the installer | Name of the node |
| `protected` | `["live-trading"]` | Protected names. Edit these in **Settings → Access**. |
| `guest_timeout` | `300` | Seconds before a command in a VM times out |

## Files

**In the Homie LXC**

| Path | Contents |
| --- | --- |
| `/var/lib/homie/config.json` | Settings, password hash and Claude token |
| `/var/lib/homie/conversations/` | Chats and images |
| `/var/lib/homie/monitor/` | Seven days of history, and alerts |
| `/var/lib/homie/updates.json`, `automation.json` | Image scan results, update policy and maintenance history |
| `/var/lib/homie/audit.jsonl` | Log of changes |
| `/var/lib/homie/tls.crt`, `tls.key` | HTTPS certificate |
| `/srv/homie/lab/` | Lab notes and skills, in Git |
| `/var/backups/homie/release.*` | Previous Homie programs |

**On the node:** `/etc/sudoers.d/homie-agent` and the home folder of `homie-agent`.

**On Docker guests:** `/var/backups/homie/` and `<compose file>.bak.*`, created only by updates and edits you make.

## Limits and timings

| | |
| --- | --- |
| Lab snapshot | Every minute |
| Drive health, backups | Every 10 and 15 minutes |
| History | 7 days |
| Image scan | Every 6 hours. Results older than 12 hours can't be used to update. |
| Homie release check | Every 6 hours |
| Confirmation for a dashboard action | Expires after 5 minutes |
| Compose editor | 256 KiB per file |
| Chat images | 4 per message, 20 MiB each before resizing |
| Password | At least 8 characters |
| Session | 30 days |
