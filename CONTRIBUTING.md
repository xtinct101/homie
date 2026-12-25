# Contributing

For anything larger than a small fix, please open an [issue](https://github.com/xtinct101/homie/issues) first so we can agree on the approach.

## Run Homie locally

You need Go 1.26 or later. You don't need a Proxmox node: the test fixture stands in for one and never contacts a guest.

```sh
git clone https://github.com/xtinct101/homie.git
cd homie
mkdir -p /tmp/homie-dev/lab
go run ./cmd/homie serve -http -listen 127.0.0.1:8080 -url http://127.0.0.1:8080 \
  -data /tmp/homie-dev/data -lab-dir /tmp/homie-dev/lab \
  -lab-config /tmp/homie-dev/lab.json -lab "$PWD/internal/web/testdata/lab"
```

Open the setup link it prints. The web app is plain JavaScript embedded in the program, so restart the command after changing files in `internal/web/static`.

## Check your changes

These are the checks CI runs. You also need Node.js and Python 3.

```sh
gofmt -l .
go vet ./...
go test -race ./...
for f in internal/web/static/*.js; do node --check "$f"; done
python3 -m unittest discover -s tests
for f in install.sh guest-setup.sh release/*.sh; do bash -n "$f"; done
```

`gofmt -l .` should print nothing. The Go code uses only the standard library. Please keep it that way unless there's a strong reason.

Update the docs when behavior changes. Never include real hostnames, addresses or credentials in issues, tests or screenshots.

## Find your way around

| Path | What's there |
| --- | --- |
| `cmd/homie` | Command line and startup |
| `internal/web` | API, sign-in, background jobs, update policy. The web app is in `static/`. |
| `internal/agent` | Codex and Claude Code, chats, and permission checks in `policy.go` and `guard.go` |
| `config` | Settings Homie installs for Codex and Claude Code |
| `internal/labview` | Guest and container inventory, dashboard actions, Docker updates |
| `internal/monitor` | History and alert rules |
| `internal/registry` | Image registry client and version comparison |
| `internal/notify` | ntfy, Discord and Telegram |
| `internal/release` | Homie's release check and updater |
| `internal/store` | Settings, chats and the action log |
| `bin/lab` | The `lab` command, in Python |
| `lab-template` | The assistant's instructions and built-in skills |
| `install.sh`, `guest-setup.sh` | Installer: the node half and the LXC half |
| `release` | Packaging and update scripts |

Blocked commands are listed in both `bin/lab` and `internal/agent/policy.go`. Change them together, and add a case to `tests/policy_cases.json`, which tests both.

If you change a settings file in `config`, add the checksum of the version you replace to `config/config.go`. Otherwise existing installations won't get the new one.

## Build an installer

```sh
bash release/package.sh v0.1.99
```

This writes two archives to `dist/`: `homie-install-linux-amd64.tar.gz` for new installations and `homie-v0.1.99-linux-amd64.tar.gz` for updates. The version must look like `vMAJOR.MINOR.PATCH`. Commit new files first, since only tracked files are packaged.

## Publish a release

For maintainers:

1. Merge to `main` and wait for CI to pass.
2. Tag that commit with a new version and push the tag.

   ```sh
   git tag -a vX.Y.Z -m "Homie vX.Y.Z"
   git push origin vX.Y.Z
   ```

3. CI tests the tag, builds both archives and creates a **draft** release. Edit the notes and say so if users need to do anything by hand.
4. Publish the draft. Every Homie installation will offer it, so for a release that needs reprovisioning or a manual migration, remove the `homie-vX.Y.Z` update archive first.
5. Update a test installation from **Settings → Updates** and check that it works.
