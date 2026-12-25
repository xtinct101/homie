# Security policy

## Report a vulnerability

Please don't describe a vulnerability in a public issue.

Use **Report a vulnerability** on the repository's [Security tab](https://github.com/xtinct101/homie/security). If you don't see that button, open an issue that only asks for a private way to get in touch, with no details about the problem.

Include the Homie version, what an attacker could do, and the steps to reproduce it. Remove your own credentials and addresses.

## Supported versions

Fixes go into the [latest release](https://github.com/xtinct101/homie/releases/latest). Older versions don't receive separate patches.

## Known by design

Homie has powerful access to your Proxmox node, and its permission modes reduce mistakes rather than acting as a sandbox. [docs/security.md](docs/security.md) describes this. Ways to get in without the password or to get around those checks are still worth reporting privately.
