# 099. Routines kept by the agent: a schedule, a check and a prompt

**Status:** accepted 2026-12-21 by the owner ("otherwise I think it makes
sense"); being built. Amends ADR-064: Scala becomes optional.

## Context

ADR-064 gave sessions routines and built the runner for them: checks run
first without the model, the session is woken only when their output changes,
wakes and cost are capped per day, and a session's own checks run outside a
cage only once the owner has written them. It kept the routines in Scala, one
calendar per session, synced over the mesh. That needs Scala on every
machine with an agent, and no machine has it: the `schedule` tool answers
"this machine runs no schedules".

Meanwhile atlas/lbn has run a daily Logos stake report since 2026-12-03 with
a plain systemd timer: a script gathers the numbers and sends them to the
session with `shrooms-agent a2a send`. It works, and nobody could see it: the
owner found it on 2026-12-21 by asking where a task came from. Seeing that,
he wanted the same for GitHub ("get gh issues/prs checked daily by the
corresponding agents and work on them automatically"), with the schedules
visible in the apps: per agent, and an overview of all of them.

He also ruled out building GitHub into the agent: "we could use GitLab, we
could use any other means … there is no reason why an agent would have to be
a coding agent." What a routine watches is the routine's business.

## Decision

**The agent keeps every session's routines itself, in a file beside its other
state, whenever the machine has no Scala; the apps show and edit them.**

1. **A routine** is a title, when it runs (a start, and daily, weekly,
   monthly or yearly with an interval, or once), an optional **check** and a
   **prompt**. When it is due the agent runs the check without the model; if
   what it printed differs from the last run, the session is sent the prompt
   with that output. Without a check, the prompt is sent every time. Both
   kinds the owner described fit: "here is what changed, act on it" (a
   check), and "go and do X" (no check).
2. **Nothing about what is watched is in the agent.** A check is any shell
   command. Watching GitHub is an example in `examples/routines/github/`: a
   check script that lists the PRs and issues a session looks after, a watch
   list and a prompt. GitLab, a stake report or the weather are other
   scripts.
3. **Kept in `schedules/SESSION.routines.json`** under the agent's state, with
   each routine's last runs (`LocalCalendar`). The runner, its caps, quiet
   hours and its rule for checks are ADR-064's, unchanged: the calendar is
   the only part replaced. A machine with a schedules file still uses Scala.
4. **Who wrote it.** The owner writes routines from the apps; the session
   through its `schedule` tool, which says which session it is, and a cage's
   proxy says so for a caged one. A session's own checks outside a cage do
   not run until the owner saves the routine; the apps say so on the
   routine (`checks_off`). This is attribution, not proof: an uncaged session
   runs as the owner and could call the API as him. It guards against a
   session talked into adding unattended commands, which is what the rule was
   for.
5. **In the apps, per session:** a *routines* row in the session's settings
   (ADR-098): each routine with when it runs next, its last runs and their
   results, and add, change, pause and remove. **Across all of them:** a
   *routines* view beside *board* and *goals*, every machine's routines by
   when they run next (`GET /v1/schedule`, one call per machine).
6. **A run arrives as a turn from `schedule`**, headed `[scheduled: TITLE]`,
   not as the owner.
7. **"Run now"** (the owner's, from the apps; not from a cage) runs a routine
   at once and wakes the session whatever its check prints, outside quiet
   hours and past the day's caps: he asked for it. Who wrote the checks still
   decides whether they run.

## Consequences

- Routines work on every machine with this agent, with nothing else to run.
- The owner sees what runs where, and when, without asking; a routine like
  atlas's stake report can move into it and stop being a hidden timer.
- A quiet day costs nothing: checks that print the same wake no model. A
  check must print only what matters (no times, no counters), or it wakes the
  session every run; the GitHub example drops GitHub's lazily computed
  `mergeable` for that reason.
- Scala, when it comes, is a second place to keep and see them, not a
  requirement.
- Not here: routines that run on another machine, and timers outside the
  agent (atlas's stays a systemd timer until it is moved by hand).
