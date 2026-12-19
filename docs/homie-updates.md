# Updating Homie

Homie checks for new versions every six hours. **Only you can start an installation from Settings → Updates → Homie.** Automatic Docker maintenance never installs a Homie release.

## Update from your browser

1. Choose **Check now** and open the release notes. Check for migration instructions and take a guest backup if needed.
2. Wait for chats, approvals, scans, deployments and external backups to finish. Select **Update to** followed by the version. Confirm **Install … and restart**.
3. Leave the page open. Homie checks the public release again, downloads the exact versioned archive, verifies its SHA-256 against the approved GitHub digest and backs up both installed executables. The dashboard briefly disconnects during the restart.
4. The page reconnects and reloads when Homie verifies the new version. Check **Installed**. If you closed the page, return to **Settings → Updates** to see the result. If startup fails the worker attempts to restore both executables and verify the previous version.

The updater supports the standard Linux amd64 LXC systemd installation. It needs outbound HTTPS to GitHub and its release asset hosts. It uses no AI account, SSH session or personal GitHub token. The worker independently checks the public stable release and rejects an altered digest, a different version or a downgrade. GitHub is the trusted release source. The digest is not an independent publisher signature.

### Upgrading an older installation

Versions through v0.1.3 only display manual instructions. Use the [manual update](#manual-update) once with an updater-enabled release to install the button and the local worker. You may go directly to that release. Development builds, private-only downloads and systems missing the worker still have the manual path.

### If an update fails

On the Homie guest, check `systemctl status homie homie-updater.socket` and `journalctl -u 'homie-updater@*' --no-pager -n 60`. The worker records the latest result in `/var/lib/homie-updater/status.json` and logs the executable backup under `/var/backups/homie/release.*`. If recovery failed, verify the running version and restore both files together before retrying. The updater leaves app data and lab notes in place. Executable rollback does not undo a database migration or restore user data.

The installer enables `homie-updater.socket`, accessible to the local Homie group. Each request starts a separate systemd worker so stopping the dashboard does not cancel the installation. It accepts only a release version and digest. To disable in-app installation, run `systemctl disable --now homie-updater.socket` in the guest as root while idle. A manual installation enables it again.

**Installing for the first time?** Use [the installer on the Proxmox node](../README.md#install-homie). The `homie-install-linux-amd64.tar.gz` archive provisions the guest. For an existing instance, use the versioned `homie-vX.Y.Z-linux-amd64.tar.gz` update archive below.

## Set up release checks

1. Open **Settings → Updates → Homie**. Select **Check now**. The public repository requires no GitHub token.
2. Only for a private repository, expand **Connect private repository** and create a fine-grained GitHub token for this repository only, with **Contents** set to **Read-only**. Paste it into the password field and select **Save and check**. Use a dedicated token, since this permission also grants source access. See [GitHub's release permissions](https://docs.github.com/en/rest/releases/releases#list-releases).
3. Configure a destination under **Settings → Lab** if you want phone notifications. In-app alerts work without a destination.

The server polls GitHub every six hours once the Homie password has been set. **Check now** refreshes immediately. A published stable version appears in **Alerts** and links to release details. Dismissing an alert applies to that version. Successful external delivery is recorded across restarts. Delivery failures retry on the next check.

The checker selects the highest published stable `vMAJOR.MINOR.PATCH` version, ignoring drafts, prereleases and other tag formats. A Git push alone does not trigger an alert. A development build reports the published version for comparison without claiming that it is newer. An empty release list, authorization failure and failed network check have separate states. Failed checks preserve the last successful result.

The private token lives in `$HOMIE_DATA/release-token` with mode 0600. Homie tests access before replacing a working token. The API returns only whether a credential is configured. The service account can read that file, so protect it and its backups. **Remove token** clears the local copy and cached private release details. Revoke the token on GitHub if it is no longer needed. The separate `homie-release.json` cache holds release metadata and notification state.

## Manual update

These steps support the existing Linux amd64 LXC installation with the standard Homie HTTPS systemd service. They require an administrator with SSH and sudo access on the Proxmox node. The Mac needs no Go toolchain or repository checkout.

1. In **Settings → Updates → Homie**, review the notes and open the exact GitHub release. Sign in to GitHub on the Mac if needed.
2. Download the named `homie-vX.Y.Z-linux-amd64.tar.gz` asset and extract it. Use only the official release. The included checksums detect transfer errors. They are not an independent publisher signature.
3. Wait for chats, approvals, backups and scheduled workload changes to finish. Take a current guest backup. The script cannot drain running jobs.
4. In Terminal, change into the extracted folder and run the following command.

   ```sh
   bash update.sh
   ```

   Enter the Proxmox SSH login and existing Homie guest name or ID. Alternatively, use `bash update.sh admin@pve.example.org ops` with your own node and guest. Type `update` to confirm and provide sudo credentials on the node when prompted.
5. After the script verifies the new version, reload Homie. Check **Settings → Updates** and confirm the displayed installed version.

The script checks the bundle, verifies the running service and current version, backs up the old executables under `/var/backups/homie/release.*`, replaces `/usr/local/bin/homie` and `/usr/local/bin/lab`, restarts the service and enables the in-app updater. If startup or the version check fails, it attempts to restore both executables and verify the old service. If interrupted, use the printed backup directory to recover both files together. This backup does not restore application data.

The manual update leaves Proxmox provisioning, SSH, the main service configuration, agent runtimes, local instructions, skills and user data in place. Follow explicit migration notes for releases needing new dependencies, incompatible data migrations, skill refreshes or host changes. Use the full installer for initial provisioning or intentional reprovisioning.

## Publishing a release

Commit all intended changes, including new files. Tag a reviewed commit with a stable version and push that tag. For example, after selecting an unused version, run the following commands.

```sh
git push origin main
# Wait for the main CI run to pass, then tag that exact commit.
git tag -a v0.1.5 -m "Homie v0.1.5"
git push origin v0.1.5
```

The CI release job runs only for version tags after tests pass. It builds the versioned Linux binary with embedded assets, packages separate install and update archives, checks both and creates a **draft** GitHub release. Review the generated notes, add any prerequisites, and publish when ready. For releases requiring provisioning or incompatible migrations, withhold the versioned update archive and provide explicit migration steps. Protect release tags and restrict write access.

To test a real update, leave an instance on `v0.1.4`, publish the reviewed `v0.1.5` draft as a stable release and click **Check now**. Confirm the installed and available versions, the alert and the download link. A stable release is visible to everyone. After an approved in-app upgrade, check again and confirm the alert clears.

For local build verification, `bash release/package.sh v0.1.5` creates both archives under `dist/` without publishing. A normal Mac development deployment is labeled `dev` unless the working tree is clean and exactly matches a stable version tag.
