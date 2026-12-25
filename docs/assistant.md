# The assistant

The assistant is optional. It runs Codex or Claude Code inside the Homie LXC and works on your lab through the same `lab` command the dashboards use.

![A chat about a restarting container, with the proposed fix waiting for approval](images/agent-approval.png)

## Connect an account

Open **Settings → AI**. You can connect one provider or both.

| | Sign in with | How |
| --- | --- | --- |
| **Codex** | ChatGPT | Open the link on any device, sign in and enter the code Homie shows. |
| **Claude Code** | Claude (Pro, Max, Ultra, Team or Enterprise) | Open the link, approve, and paste the code back into Homie. You can also paste a token from `claude setup-token`. |

A Claude token [lasts one year](https://code.claude.com/docs/en/authentication). Usage counts toward your plan with that provider.

Your prompts, attached images and whatever the assistant reads from your lab go to the provider you use. Homie doesn't send anything to an AI provider unless you connect one.

### Models

You can choose two models per provider: one for chats, and one for studying your lab and the daily check. The second defaults to a stronger model with high effort. You can switch model and effort in any chat, but a chat stays with the provider it started on.

If you changed plans and the list looks old, select **Refresh plan and models**.

## Permission modes

Choose a mode under the message box. You can switch at any time, even while the assistant is working. Set the default in **Settings → Access**. This is how each mode is meant to behave:

| | Read only | Ask before changes (default) | Auto | Full access |
| --- | --- | --- | --- | --- |
| Look around the lab | Yes | Yes | Yes | Yes |
| Read `.env`, key and password files | Refused | Asks | Yes | Yes |
| Routine changes, such as restarting a container | Refused | Asks | Yes | Yes |
| Risky changes, such as rebooting a guest or editing a firewall | Refused | Asks | Asks | Yes |
| Destructive changes, such as deleting folders or rolling back a guest | Refused | Asks | Asks | Asks |
| Changes to [protected names](dashboard.md#protected-names) | Refused | Asks | Asks | Asks |
| Delete guests or Docker volumes, wipe disks | Refused | Refused | Refused | Refused |

The assistant can always write its own [lab notes](#lab-notes).

> [!IMPORTANT]
> These modes are guardrails, not guarantees. Homie sorts commands by recognizing patterns, and it can get one wrong in any mode. In **Auto** and **Full access**, a command it misjudges runs without asking. Keep backups, and read [what the modes do and don't protect](security.md#what-the-permission-modes-protect).

### Approvals

An approval card shows the exact command. **Always allow in this conversation** applies to that same command in that chat, until Homie restarts. If a card waits longer than 90 seconds and you've set up [notifications](monitoring.md#get-alerts-on-your-phone), Homie sends one.

You can send messages while the assistant works. It treats them as corrections to the task in progress.

## Images

Paste a screenshot, drop it on the message box or select the paperclip. You can attach up to four images per message, each up to 20 MiB. Your browser shrinks them before uploading. Hide passwords and private details first. Images are stored with the chat and deleted with it.

## Lab notes

**Learn my lab** has the assistant study your lab in read-only mode. It writes plain files that you review on one page:

- **`standards.md`** describes how your lab is built: naming, networks, storage and Compose layout.
- **`inventory.md`** lists guests and stacks.
- **`questions.md`** holds questions only you can answer.
- **Skills** are step-by-step instructions for jobs you repeat, such as adding an app your way. Save the useful ones and skip the rest.

The assistant reads these at the start of a task. They live in `/srv/homie/lab`, a local Git repository, so you can see how they changed. Tell the assistant when it gets something wrong and ask it to update its notes. Reopen the review from **Settings → Lab**.

You can add your own rules to `AGENTS.md` in that folder. Commit the change, and Homie will leave the file alone if you ever rerun the installer.

## Daily check

Once you finish the lab review, the assistant checks the lab every day at 08:00 in [the LXC's time zone](setup.md#set-the-time-zone), usually UTC until you change it. It runs in read-only mode. Findings appear in **Alerts** and go to your phone if you've set up notifications.

Change the time in **Settings → Lab**, or type `off` to stop it. **Run it now** works whether or not the schedule is on.

If the check can't start, for example because the AI account is signed out, **Alerts** shows why and Homie tries again every 30 minutes.

This is separate from [monitoring](monitoring.md), which runs every minute without AI.

## Use a terminal

To work in Codex or Claude Code directly, open a shell in the Homie LXC as the `homie` user and run `homie-codex` or `homie-claude`. In a terminal, the tool's own permission settings apply instead of Homie's modes. Signing in to Claude in Homie doesn't sign you in there.
