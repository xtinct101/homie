# Monitoring and alerts

Homie checks your lab every minute, whether or not a browser is open or an AI account is connected. There's nothing to install on your guests.

![The Alerts page with a restarting container and a full disk](images/alerts.png)

## What triggers an alert

A problem has to appear in two checks in a row to open an alert. The first good reading closes it.

| Problem | Level |
| --- | --- |
| CPU or memory at 90% or more on the node or a guest | Warning, critical at 95% |
| Disk or storage at 85% or more | Warning, critical at 95% |
| Node offline, storage unavailable, or the inventory can't be read | Critical |
| A guest set to start at boot isn't running | Critical |
| A drive's SMART health is failing | Critical |
| A container is unhealthy, restarting, dead or exited with an error | Warning |
| No backup in 26 hours for a guest in a daily backup job | Warning |
| Docker, drives or backups can't be read | Warning |

These limits are fixed in this version.

Homie never treats missing data as good news. If a check fails, open alerts stay open.

**What it can't see:**
- Disk usage inside most VMs, because Proxmox doesn't report it.
- Late backups for jobs that use a pool or a schedule other than once a day.
- Its own outage. If the node or the Homie LXC goes down, no alert is sent, so use an outside uptime monitor if that matters to you.

## The Alerts page

**Active** also includes findings from the [daily AI check](assistant.md#daily-check) and new Homie releases. **Acknowledge** moves an incident out of the way until it's resolved. If the problem returns later, it opens as a new alert. **Dismiss** hides a daily check finding or a release notice. Homie also tells you here if the daily check can't start or phone alerts aren't arriving. **Resolved** keeps the last 100 incidents.

## Get alerts on your phone

Open **Settings → Lab → Notifications**, paste one destination, select **Save**, then **Send a test**.

| Service | What to paste |
| --- | --- |
| [ntfy](https://ntfy.sh) | A topic name such as `my-lab-x7k2p9`, or the full URL of a topic on your own server |
| Discord | A channel webhook URL |
| Telegram | `https://api.telegram.org/bot<token>/sendMessage?chat_id=<id>` |

Anyone who knows a topic name on ntfy.sh can read its messages, so choose one that's hard to guess. Messages include guest, container and command names.

Homie sends a notification when:
- an alert opens, changes level or closes
- an approval has waited 90 seconds
- the daily check finishes or can't start
- Docker updates are available (once a day at most) or scheduled maintenance ran
- a new Homie release is out

If a message can't be delivered, Homie tries again for about 20 minutes. If it still fails, **Alerts** shows the reason.

Links in notifications open Homie, so your phone must be on your network or VPN.

## History

Homie keeps seven days of CPU, memory and disk readings, viewable over 1 hour, 24 hours or 7 days. Gaps in a chart mean there was no reading. Older data is deleted automatically.
