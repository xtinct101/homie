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

Images pinned by digest are included. Homie looks for the version tag that matches the pin and compares newer versions with it. An update keeps the pin and adds the version, as in `app:1.2@sha256:…`.

Images that Homie couldn't compare are listed under **Couldn't check**, with the reason. Usually the image is built locally or in a private registry, because Homie reads registries anonymously. Protected and stopped containers aren't checked.

## Apply an update

1. Select **Review update**. Homie shows the current and new image, which of the service's folders it will back up, and anything that blocks the update.
2. Tick the box to confirm you've covered data Homie doesn't back up, such as an external database.
3. Select **Update**. Homie then:
   - checks that nothing changed since your review
   - stops the service and backs up its data, if it has any
   - deploys only that service
   - verifies the image and the container's health

Without a Docker health check, Homie watches the container for 30 seconds. If the app served a web page before the update, that page must respond again. An app can pass these checks and still have problems, so try it yourself afterward.

### What gets backed up

| Data | What Homie does |
| --- | --- |
| Local Docker volumes, `/config` folders, and folders inside the project's own folder | Backs them up before the update |
| Media folders | Leaves them alone. They're neither backed up nor restored. |
| Other writable folders, or a folder shared with another running container | Blocks the update |
| External databases and network storage | Can't protect them. Back them up yourself. |

Homie recognizes media folders by name, such as `/movies`, `/tv`, `/music`, `/books`, `/downloads` or `/media`. A `/data` folder outside the project also counts as media if the app has a `/config` folder. If an app keeps important data in a folder with one of these names, back it up yourself. The review marks these folders **Not backed up**.

### What Homie won't update

- Major versions. Read the migration notes and do these by hand.
- Containers in a project with a [protected](dashboard.md#protected-names) member, or with `-live` or `live-trading` in a name.
- Services with a failing health check, more than one replica, or a locally built image.
- Tags set through variables or shared between services. Homie needs one plain `image:` line, either in a file Compose lists or in `compose/<service>.yml` included from a single main file.

### Requirements

The guest needs Python 3.9 or later, GNU coreutils and tar, and a recent Docker Compose plugin. The backup needs free disk space of about twice the size of the data, plus 1 GB.

## If an update fails

Homie tries to put the old version back and checks that it works. If the service has its own data, Homie restores the backup together with the old image, because an old version may not be able to read data the new one changed.

> [!WARNING]
> Anything the app saved after the backup is lost when the data is restored. Media folders and external databases stay as the new version left them.

If Homie reports that recovery failed, restore the service by hand:

1. Find the recovery folder in the update's output or in **Settings → Activity**. It's under `/var/backups/homie/` on the Docker guest.
2. Stop the service.
3. Check the folder. `plan.json` describes the update, numbered copies hold the Compose files, and `mounts.json` lists which `.tar` archive belongs to which path.
4. Follow the app's own restore guide. Restore the data, the Compose file and the old image together. The old image is kept as `homie-rollback:<container-id>`.
5. Start the service and test it.

### Clean up old backups

For automatic updates, Homie keeps the three newest verified backups of each service and removes older ones with their old image. Backups from manual and failed updates stay until you delete them.

## Automatic updates

By default every service is manual. You choose which services Homie may update on its own, and how:

| | Rules based | AI managed |
| --- | --- | --- |
| Patch versions | Yes | Yes |
| Minor versions | No | Yes |
| Apps with their own data | No | Yes, backed up first |
| Services without a Docker health check | No | Yes |
| Images pinned by digest | No | Yes, and they stay pinned |
| Decided by | Fixed rules | The [daily check](assistant.md#daily-check), which must find no problems in your lab and recommend the update with a link to its source |

Neither mode installs major versions or updates tags such as `latest`. They also leave out protected projects, containers whose network others use (such as a VPN container), and services with folders Homie [can't back up](#what-gets-backed-up). Services with more than 10 GB of data are held for you to update, because the app is stopped during the backup. **Settings → Updates** shows what applies to each service.

Scheduled updates start only after you finish the [lab review](assistant.md#lab-notes), which needs an AI account, even for **Rules based**.

To set it up, open **Settings → Updates**:

1. Choose **Rules based** or **AI managed**.
2. Set each service you want to **Use global mode**, or give it its own mode.
3. Set the window and the waiting time. The defaults are 03:00–05:00 and 48 hours after Homie first saw the version. The window uses [the Homie LXC's time zone](setup.md#set-the-time-zone), which is usually UTC until you change it.
4. Confirm that the services can restart in the window and be put back if an update fails, then save.

Homie runs one batch per window and updates services one after another. It doesn't start while there's a critical alert or monitoring is out of date. If Homie refuses an update before changing anything, for example because the backup doesn't fit, it tries again in the next window. If an update fails, the batch ends and that service is paused. Fix the cause, then select **Clear pause** in the same settings.

Set the mode back to **Manual** to stop all scheduled updates. Changing the assistant's permission mode never turns them on.

> [!NOTE]
> An AI recommendation is an opinion with a link. Homie checks that a link is there, but not what it says.
