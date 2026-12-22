# Updating Homie

Homie checks GitHub for new releases every six hours and shows them in **Alerts** and **Settings → Updates**. It never installs one without your confirmation.

## Update from the browser

1. Open **Settings → Updates → Homie** and read the release notes. Back up the LXC if they mention a migration.
2. Wait for chats, scans and deployments to finish.
3. Select **Update to vX.Y.Z**, then confirm. Homie is unavailable for a moment while it restarts.
4. The page reloads by itself. Check the installed version.

Homie downloads the release, checks it against the digest GitHub published, backs up the current programs and restarts. If the new version doesn't start, it tries to restore the old one. Your settings, chats and notes aren't touched.

## Update by hand

Use this for v0.1.3 or older, or when the button isn't available. You need a computer with Bash and SSH access to an account with `sudo` on the Proxmox node.

1. Download `homie-vX.Y.Z-linux-amd64.tar.gz` from the [release page](https://github.com/xtinct101/homie/releases) and extract it. The file named `homie-install-…` is only for new installations.
2. Back up the Homie LXC and wait for running jobs to finish.
3. In the extracted folder, run `bash update.sh`. Enter the node login (`user@node`) and the Homie guest's name or ID, then type `update` to confirm.
4. Reload Homie and check the version under **Settings → Updates**.

You can jump straight to the newest version. This also turns on in-app updates for next time.

## What updates leave alone

Both methods replace only the `homie` and `lab` programs. They don't update Codex, Claude Code, the built-in skills or the assistant's `AGENTS.md`. If a release changes the skills or instructions, its notes should say what to do.

## Update Codex and Claude Code

Update them as root in the Homie LXC while no chats are running:

```sh
npm install -g --prefix /usr/local @openai/codex@latest @anthropic-ai/claude-code@latest
systemctl restart homie
```

## If an update fails

In the Homie LXC, as root:

```sh
systemctl status homie homie-updater.socket
journalctl -u 'homie-updater@*' --no-pager -n 60
```

Each update saves the previous `homie` and `lab` programs in a folder named `/var/backups/homie/release.*`. To go back by hand, copy both from the newest folder. Replace the folder name with yours.

```sh
systemctl stop homie
install -m 0755 /var/backups/homie/release.XXXXXXXX/homie /var/backups/homie/release.XXXXXXXX/lab /usr/local/bin/
systemctl start homie
```

This restores the programs only. If a release changed stored data, restore your LXC backup instead.

## Turn off in-app updates

In the Homie LXC, as root, run `systemctl disable --now homie-updater.socket`. Homie still tells you about new releases. A manual update turns the button back on.

## Private forks

The **Connect private repository** option stores a GitHub token for reading release details from a private copy of `xtinct101/homie`. Most people can ignore it, since public releases need no token.
