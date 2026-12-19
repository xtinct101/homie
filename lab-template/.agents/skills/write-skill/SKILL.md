---
name: write-skill
description: Write or update a skill for a recurring lab job, following the lab's standards. Use when the operator asks for a skill, after learn-lab proposes skills, or when the operator corrects how a job should be done.
---

# Write a lab skill

Skills live in `/srv/homie/lab/.agents/skills/<name>/SKILL.md` (Claude reads the same folder through
`.claude/skills`). One folder per skill, lowercase-with-dashes names.

1. Read `standards.md` and any notes on the subject. Look at one or two real examples in the lab
   (for an "add app" skill, read how existing apps are laid out).
2. Draft `SKILL.md`:
   - Front matter with `name` and a one-sentence `description` that says when to use it and when not.
   - Numbered steps with the exact `lab` commands, paths and file patterns this lab uses.
   - Where changes happen: which steps need approval, the snapshot or backup to take first, how to roll back.
   - How to check it worked (container healthy, port answers, logs clean).
   - Put long templates in files next to SKILL.md (for example `compose-template.yml`) and refer to them.
3. Show the operator the full skill (or the diff for an update) and what it would have done differently last time.
4. Only after the operator agrees: write the files and `git add -A && git commit -m "Skill: <name>"`.
