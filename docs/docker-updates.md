# Docker updates

Homie looks for newer images and helps you apply them one service at a time. Nothing is updated unless you confirm it or [enroll the service](#automatic-updates).

![The Docker Updates tab with available image versions](images/docker-updates.png)

## Find updates

Homie scans running containers every six hours. Change this to one or three hours in **Settings → Updates**, or select **Scan now** in **Docker → Updates**.

| Label | Meaning |
| --- | --- |
| **Patch**, **Minor**, **Major** | A newer version tag of the same kind exists |
| **Digest changed** | The same tag, such as `latest`, now points to a different image |

The labels compare version numbers. They don't tell you whether the update is safe for your setup, so read the release notes or select **Ask Homie**.

**Later** hides an update for seven days. **Skip** hides that exact image until something newer appears. **Resume** undoes either.

Images may be missing from the list for these reasons:
- Pinned digests and protected containers aren't checked.
- Locally built images and private registries show as incomplete, because Homie reads registries anonymously.
- Stopped containers aren't scanned.

## Apply an update

1. Select **Review update**. Homie shows the current and new image, the service's writable data and anything that blocks the update.
2. Tick the box to confirm you've covered data Homie can't see, such as an external database.
3. Select **Update**. Homie then:
   - checks that nothing changed since your review
   - stops the service and archives its writable data, if it has any
   - deploys only that service
   - verifies the image and the container's health

Without a Docker health check, Homie can only watch for crashes and restarts for 30 seconds. Test the app yourself afterward.

### What Homie won't update

- Major versions. Read the migration notes and do these by hand.
- Containers in a project with a [protected](dashboard.md#protected-names) member, or with `-live` or `live-trading` in a name.
- Services with a failing health check, more than one replica, or a locally built image.
- Services with data Homie can't archive safely. It supports local Docker volumes, `/config` bind mounts, and `appdata/<service>` or `config/<service>` folders inside the project.
- Tags set through variables or shared between services. Homie needs one plain `image:` line, either in a file Compose lists or in `compose/<service>.yml` included from a single main file.

### Requirements

The guest needs Python 3.9 or later, GNU coreutils and tar, and a recent Docker Compose plugin. There must be free disk space for the backup.

## If an update fails

**The service has no writable data.** Homie tries to put the old image back and checks that it's healthy.

**The service has writable data.** Homie doesn't roll back by itself, because the new version may already have changed the data. To recover:

1. Find the recovery folder in the update's output or in **Settings → Activity**. It's under `/var/backups/homie/` on the Docker guest.
2. Stop the service.
3. Check the folder. `plan.json` describes the update, numbered copies hold the Compose files, and `mounts.json` lists which `.tar` archive belongs to which path.
4. Follow the app's own restore guide. Restore the data, the Compose file and the old image together. The old image is kept as `homie-rollback:<container-id>`.
5. Start the service and test it.

Backups and old images aren't cleaned up automatically. Delete them once you're sure you don't need them.

## Automatic updates

By default every service is manual. Automatic updates are meant for stateless services you can afford to have restart unattended.

A service qualifies only if it:
- is part of a Compose project and uses a version tag, not `latest`
- has a passing Docker health check
- has no writable mounts and isn't protected

Scheduled updates start only after you finish the [lab review](assistant.md#lab-notes), which needs an AI account, even for **Rules based**.

To set it up, open **Settings → Updates**:

1. Choose a mode.
   - **Rules based** installs patch versions without asking the AI.
   - **AI managed** installs patch and minor versions, but only after the [daily check](assistant.md#daily-check) finds no problems in your lab and recommends the update with a link to its source.
2. Set each service you want to **Use global mode**, or give it its own mode.
3. Set the window and the waiting time. The defaults are 03:00–05:00 and 48 hours after Homie first saw the version. The window uses [the Homie LXC's time zone](setup.md#set-the-time-zone), which is usually UTC until you change it.
4. Confirm that the services are safe to restart and roll back, then save.

Homie runs one batch per window and updates services one after another. It doesn't start while there's a critical alert or monitoring is out of date. If an update fails, the batch ends and that service is paused. Fix the cause, then select **Clear pause** in the same settings.

Set the mode back to **Manual** to stop all scheduled updates. Changing the assistant's permission mode never turns them on.

> [!NOTE]
> An AI recommendation is an opinion with a link. Homie checks that a link is there, but not what it says.
