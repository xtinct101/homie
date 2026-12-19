# Native monitoring in Homie

Homie samples the lab from its own Go service, including when the browser is closed and no AI account is connected. It uses the existing node SSH connection and `lab` helper. No separate collector, database server, Docker socket mount or per-guest Homie installation is required. The current target is one Proxmox node with Linux guests. VM inspection needs the QEMU guest agent.

## Using the dashboards

**Proxmox** shows the node, its root filesystem, storage and guest list. Expand Physical drives for the Proxmox SMART health report. Unknown means no result was provided. Successful drive inventories are reused for ten minutes. The guest page shows average network and disk transfer rates since the previous snapshot. Rates need two consecutive usable samples and are hidden after a reset, stale data or a long gap. Select a guest to see its history, power and snapshot controls and a link to its Docker host. The backup column shows the latest archive timestamp across available backup storage. It cannot verify that a restore will succeed. A VM whose reported disk usage is zero shows unknown filesystem usage.

**Docker** follows [Komodo's project and host organization](https://komo.do/docs/deploy/compose). Search by host, stack, container or image. Select a project to manage the whole Compose project or a container for logs, ports, health, restart count and [resource use](https://docs.docker.com/reference/cli/docker/container/stats/). Docker CPU can exceed 100%. Containers outside Compose remain accessible in Containers. Registry checks run every six hours by default. Unchecked images have no confirmed update status.

- Start, Stop and Restart control existing containers. Stop keeps the containers and volumes.
- View / edit opens the unexpanded YAML of a file listed by Compose. This can include inline credentials. Homie accepts UTF-8 files up to 256 KiB. It does not crawl nested includes or offer an arbitrary file browser.
- Review save checks the selected project and binds the confirmation to the submitted bytes and original file digest. Homie transfers the edit through stdin, locks the directory, checks the original digest, validates the candidate with the project's other files, then checks the digest again before renaming. Validation uses [Compose config --quiet](https://docs.docker.com/reference/cli/docker/compose/config/). Running services keep their current configuration.
- The guest needs Docker Compose, a POSIX shell, flock and GNU core utilities. The previous file stays on the guest with mode 0600 beside the source as `<file>.bak.<random>`. The save result shows its path. Keep these backups out of Git and remove old copies when appropriate. To revert, restore the previous contents, validate, and deploy if the change had been applied. Homie records the action and exit code without storing the YAML in its audit or monitoring history.
- Deploy applies saved configuration with `up -d` and can recreate services. Use Docker → Updates to review a single service instead. Review all affected services in shared projects. Homie does not remove orphans.
- Confirmation tokens are single use and expire after five minutes. A changed target, command, protected scope or membership invalidates a write preview. An external change to a project's files between saving and deploying is still possible. Deployment uses the files present at execution.

The native sampler runs independently of first-run lab review. Scheduled AI checks begin only after lab review is complete. External notifications require a destination in Settings.

**Alerts** shows active and acknowledged incidents, the latest daily check and the last 100 recoveries. Ask Homie opens an unsent read-only draft. Logs load on demand. Unknown data never counts as a recovery. If Homie's own host goes down it cannot send notifications during that outage.

## Docker updates

The Go server scans two minutes after startup and every six hours thereafter by default. Choose one, three or six hours in **Settings → Updates**. **Scan now** starts the same read-only check in the background. A second request joins the current scan. Closing the browser or switching apps leaves the scan running. Reopen Updates to see progress. A completed scan can still have incomplete checks for individual images. It looks up each running container's configured reference and immutable image ID, then reads repository digests by ID. Public registry requests use anonymous access. For a tracking tag such as `latest`, a changed digest means the published content differs. It may be a rebuild, rollback or a change for another platform. Comparable numeric tags also show the latest matching patch, minor and major candidates. Different suffixes, version shapes and common prereleases are filtered out. Version labels describe tag differences and cannot establish application compatibility.

The report in `$HOMIE_DATA/updates.json` survives restarts. A failed inventory or a sample over 12 hours old disables updates. Individual registry failures and missing digests appear as incomplete checks. Stopped containers are outside the scan. Pinned images and protected workloads are excluded. **Later** defers a candidate for seven days. **Skip** lasts for that deployed image and target digest. **Resume** reverses either choice. Decisions and reviews survive up to 30 days of missing coverage.

Alerts shows a maintenance summary separate from incidents. With a destination configured, scheduled scans send at most one routine summary per day when changes or incomplete checks exist. The optional daily AI check can research up to five unreviewed candidates per run. It saves reviews with HTTPS sources and flags urgent findings for immediate notification when processed. These are AI assessments. Review the linked advisory before acting. Coverage depends on the runtime's research tools. **Ask Homie** opens a read-only draft.

### Automatic maintenance

**Manual** is the default and stops all scheduled deployments, including overrides. In **Settings → Updates**, choose an automatic mode and explicitly select the services that can safely restart and roll back. Each can inherit the global mode, specify its own mode or stay manual. Enrollment follows the guest, Compose project, service and registry repository across container recreation. A new service is manual. Saving the policy clears previous AI decisions. Changing chat permissions never enables automatic deployment.

- **Rules based** allows numeric patch releases without an AI account.
- **AI managed** also allows minor releases. The read-only daily check returns one recommendation per candidate. Only UPDATE with an HTTPS source, a matching candidate and container, and a completed check with no findings can qualify. The other possible decisions are DEFER, REQUIRE_APPROVAL and EXCLUDE. Recommendations expire after 24 hours. A failed, interrupted or steered check cannot authorize updates. The schedule and the reviewing runtime must still be available. A link is evidence supplied by the model. Homie does not independently validate the contents of that advisory.
- Neither mode accepts tracking tags such as `latest`, digest-only changes, major releases, protected projects, scaled services, missing health checks or writable mounts. The operator's stateless confirmation must also cover external data and dependencies. There is no generic live playback detector. Choose a window where interruption is acceptable.
- The default wait is 48 hours of observation of the exact candidate by Homie. The clock starts at detection, independent of the upstream publication date. A missing candidate or a stale scan resets the wait. The default window is 03:00–05:00 in the server time zone shown in Settings. Windows can cross midnight. An 08:00 daily recommendation can apply the following morning. Run the daily check from Settings → Lab to obtain fresh decisions after a policy change.
- Homie checks for a window every minute and runs at most one batch per window. It requires fresh monitoring without critical incidents. Before starting each deployment it checks the current registry digest, inventory, protection, policy, decision and mount state. It prefers a qualifying patch when both a patch and minor release qualify. Services run sequentially. A failed deployment ends the batch. A started deployment may finish after the window closes.
- The private `automation.json` journal stores the policy, recommendations, window, pauses and 100 recent maintenance results. Homie records a pause before execution and clears it on verified success. A failure, rollback or interrupted write requires review and explicit clearance in Settings → Updates. See Docker → Updates for recent outcomes and Settings → Activity for the audit trail. Configured notifications can send a batch summary.

### Reviewing and recovering an update

- The update button requires a healthy, single-replica Compose service and a fresh scan. Protected projects (including names containing `-live` or `live-trading`), major releases, local builds and unknown backups need separate handling. Review shows the writable destinations and any blockers. A blocked review has no execution token. Ask Homie opens a read-only draft. A new tag requires one unambiguous literal image line. A single root Compose file can directly include `compose/<service>.yml` or `.yaml` as a plain list item. Homie hashes and backs up both files and edits only the service file. Variable, nested and shared references need separate review.
- The preview binds the container, image ID, project file hashes, writable mount destinations and target digest. Confirmation rechecks those values and the registry. The guest checks its running configuration against the [Compose service hash](https://github.com/docker/compose/blob/main/cmd/compose/config.go), pulls the approved digest and checks the resolved model before applying only the selected service. The target tag on the Docker host is updated. Other containers are left running. External writers should avoid changing files or tags during deployment.
- The guest needs Python 3.9+, GNU coreutils, GNU tar for data backups and Compose with JSON config, service hashes and health waits. No Homie daemon is installed on the guest. A clean service stop is required to archive writable local volumes, dedicated `/config` bind directories and directories under the project’s `appdata/<service>` or `config/<service>` paths, regardless of the container destination. The guest compares the archives against the stopped data. Other writable bind paths and detected shared data block the update. External databases, writable container layers, network filesystems and application-specific migrations need independent protection.
- The new container must report the expected image ID, a healthy Docker health check and zero restarts. This verifies only what the service's health check covers. Confirm statelessness before allowing automatic image rollback. After a service with writable mounts starts deploying, failure requires manual recovery because a downgrade could damage migrated data.
- Recent actions and the lab Git repository's `deployments/` records track the outcome and recovery location when available. Guest backups remain private under `/var/backups/homie/`. Check `plan.json`, the numbered Compose copies and, where present, `mounts.json` and the corresponding tar archives. The old image is retained as `homie-rollback:<container-id>`. Before manual recovery, verify the backups and stop writers. Follow the application's restore procedure, restore matching configuration and image, and verify health and data before resuming traffic. Keep enough disk space and remove obsolete recovery artifacts only after verification.

## Agent awareness

Both agent runtimes receive the same built-in capability guide on each turn, including resumed chats and labs with customized instructions. `lab monitor capabilities` returns that guide, the installed binary version, sample times and selected non-secret settings. `lab monitor updates` returns the last scan with a freshness flag. A configured notification destination does not establish delivery. Use the Settings test to verify it.

## Measurements and thresholds

- One poll per minute, up to four concurrent Docker probes. The UI reuses the snapshot. A failed cluster refresh retains the previous reading and marks it stale. A failed guest probe shows an error. IP and autostart configuration refresh every ten minutes. Backup archives and schedules refresh every fifteen minutes.
- Two consecutive bad polls open an incident. The first good reading resolves it. Homie sends notifications on opening, severity changes and recovery when a destination is configured. Alerts cover unavailable sources, offline nodes and storage, stopped autostart guests, unhealthy or restarting containers, failed exits and capacity. CPU and memory warn at 90%, disk at 85%, all three are critical at 95%.
- Guests in enabled daily backup jobs with explicit guest lists or all guests and exclusions warn after 26 hours without an archive. Homie recognizes `daily` and a single daily clock time. Pool membership and complex schedules are outside this check.
- Numeric history lives in daily JSONL files. The API limits queries to seven days. Charts shorten the displayed window and relabel the time axis when only recent readings exist. Whole expired files rotate daily. The current incident snapshot survives restarts. Daily AI checks run separately. A missing or malformed findings block or failed turn produces an incomplete check.
- `lab monitor alerts` reads incident state. `lab monitor history guest/110 24h` returns timestamped peak percentages in CPU, memory and disk order. Negative values indicate missing measurements. Other keys include `node/pve`, `storage/pve/local` and `container/110/<full-id>`.

## Extending the app

| Area | Code |
| --- | --- |
| Guest and workload collection | `internal/labview/proxmox.go`, `docker.go` and the shared snapshot in `labview.go` |
| Actions and files | `internal/labview/actions.go`, `compose.go` and `internal/web/actions.go` |
| Scheduled updates | `internal/store/automation.go`, `internal/web/update_policy.go` and `internal/web/maintenance.go` |
| Registry and update checks | `internal/registry`, `internal/labview/updates.go` and `internal/web/updates.go` |
| Reviewed service deployments | `internal/labview/deploy.go` and embedded `deploy.py` |
| Agent capability guide | `internal/agent/capabilities.go` and `cmd/homie/main.go` |
| History and incident evaluation | `internal/monitor/history.go` and `alerts.go` |
| Scheduling and authenticated reads | `internal/web/jobs.go` and `monitor.go` |
| Embedded browser pages | `internal/web/static/proxmox.js`, `docker.js` and shared `monitor.js` |

Add a reader and a page for a new domain. Use the existing snapshot, range query, incident and confirmation paths where they fit. The current numeric format covers CPU, memory and disk. Extend it only for a concrete new metric.

## Upgrading from Pulse

Rebuild with the existing deployment script. The old `--no-pulse` argument remains a no-op for compatibility. The installer leaves old Pulse resources and hand-edited lab instructions intact. Review custom notes that reference `lab pulse`. Historical Pulse samples are not imported.

Before retiring Pulse, compare representative readings, verify backup coverage and test notifications, recovery and a Homie restart. Check for duplicate alerts from a still-running Pulse instance. Keep the previous binary, data and credentials until the new deployment is verified. Decommission the old service and revoke its dedicated token separately.
