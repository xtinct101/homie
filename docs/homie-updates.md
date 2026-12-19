# Updating Homie

Homie **checks for releases and notifies you**. You download the bundle and run the update yourself. Homie never downloads a release asset, installs software or restarts itself. Docker maintenance settings and AI permissions have no effect on this process.

**Installing for the first time?** Use [the installer on the Proxmox node](../README.md#install-homie). The `homie-install-linux-amd64.tar.gz` archive provisions the guest. For an existing instance, use the versioned `homie-vX.Y.Z-linux-amd64.tar.gz` update archive below.

## Set up release checks

1. Open **Settings → Updates → Homie**. Select **Check now**. The public repository requires no GitHub token.
2. Only for a private repository, expand **Connect private repository** and create a fine-grained GitHub token for this repository only, with **Contents** set to **Read-only**. Paste it into the password field and select **Save and check**. Use a dedicated token, since this permission also grants source access. See [GitHub's release permissions](https://docs.github.com/en/rest/releases/releases#list-releases).
3. Configure a destination under **Settings → Lab** if you want phone notifications. In-app alerts work without a destination.

The server polls GitHub every six hours once the Homie password has been set. **Check now** refreshes immediately. A published stable version appears in **Alerts** and links to release details. Dismissing an alert applies to that version. Successful external delivery is recorded across restarts. Delivery failures retry on the next check.

The checker selects the highest published stable `vMAJOR.MINOR.PATCH` version, ignoring drafts, prereleases and other tag formats. A Git push alone does not trigger an alert. A development build reports the published version for comparison without claiming that it is newer. An empty release list, authorization failure and failed network check have separate states. Failed checks preserve the last successful result.

The private token lives in `$HOMIE_DATA/release-token` with mode 0600. Homie tests access before replacing a working token. The API returns only whether a credential is configured. The service account can read that file, so protect it and its backups. **Remove token** clears the local copy and cached private release details. Revoke the token on GitHub if it is no longer needed. The separate `homie-release.json` cache holds release metadata and notification state.

## Install an available release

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

The script checks the bundle, verifies the running service and current version, backs up the old executables under `/var/backups/homie/release.*`, replaces only `/usr/local/bin/homie` and `/usr/local/bin/lab`, and restarts the service. If startup or the version check fails, it attempts to restore both executables and verify the old service. If interrupted, use the printed backup directory to recover both files together. This backup does not restore application data.

The manual update leaves Proxmox provisioning, SSH, systemd configuration, agent runtimes, local instructions, skills and user data in place. For releases needing new dependencies, incompatible data migrations, skill refreshes or host changes, follow the explicit migration notes instead. Use the full installer for initial provisioning or intentional reprovisioning.

## Publishing a release

Commit all intended changes, including new files. Tag a reviewed commit with a stable version and push that tag. For example, after selecting an unused version, run the following commands.

```sh
git push origin main
# Wait for the main CI run to pass, then tag that exact commit.
git tag -a v0.1.4 -m "Homie v0.1.4"
git push origin v0.1.4
```

The CI release job runs only for version tags after tests pass. It builds the versioned Linux binary with embedded assets, packages separate install and update archives, checks both and creates a **draft** GitHub release. Review the generated notes, add any prerequisites, and publish when ready. Leave incompatible releases in draft until their migration path is documented. Protect release tags and restrict write access.

To test a real update, leave an instance on `v0.1.3`, publish the reviewed `v0.1.4` draft as a stable release and click **Check now**. Confirm the installed and available versions, the alert and the download link. A stable release is visible to everyone. After a manual upgrade, check again and confirm the alert clears.

For local build verification, `bash release/package.sh v0.1.4` creates both archives under `dist/` without publishing. A normal Mac development deployment is labeled `dev` unless the working tree is clean and exactly matches a stable version tag.
