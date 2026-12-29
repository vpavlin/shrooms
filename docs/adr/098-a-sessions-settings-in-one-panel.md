# 098. A session's settings in one panel; the header shows what differs

**Status:** accepted 2026-12-20 by the owner ("sounds good"), from the ui-ux
session's review
(`http://files.pi5.office.mesh/projects/shrooms-settings-review/shrooms-session-settings-proposal-2026-12-20.md`);
steps 1 and 2 built in both apps; editors in place from Agents 0.70.3.

## Context

Each setting a session gained (approvals, model, skills, meshes, cage, tasks
from caged agents, files, read aloud, new conversation, restart, delete, and
with ADR-097 steer or queue) became another link under the session's name. By
December the header ran to two or three lines on the desktop and more on the
phone. Everything was always shown, the defaults as much as what had been
changed, and the destructive links sat beside the harmless ones. ADR-097 also
put the steer switch beside SEND, and the owner did not want it there: "my
goal was to only have the send button down there".

## Decision

1. **The header keeps four things:** stop (while the session works), search,
   files and settings.
2. **Settings opens one panel** (a dialog in Basecamp, a full-screen page on
   Android) with each setting as a row that shows its current value. A switch
   (approvals, steer or queue, read aloud) flips where it is; any other row
   opens its editor under it, in the panel, one at a time. No second dialog
   opens over the panel: the first build did that, and the owner: "settings
   items open a modal - I would move it all (models, meshes...) into the
   setting window". Only delete still asks in a dialog of its own. Files and
   tasks from caged agents keep their own dialogs too, for the header's
   "files" and the request line; the same editor is in both. The rows are grouped as *how it works* (approvals,
   a message while it works, read aloud), *what it is* (name, model, skills)
   and *who reaches it* (meshes, cage, tasks from caged agents, files). Below a
   rule, *careful*: new conversation, restart, delete. A row shows only where
   it applies, as the old links did (approvals not for pi, steer only with
   `caps.steer`).
3. **A line of badges under the header shows only what differs from the
   default:** CAGED (violet), AUTO-APPROVE (amber), the chosen model,
   QUEUES (amber) and ♪ for read aloud. Tapping one opens that setting. A
   session at its defaults shows none.
4. **A waiting request** (an agent asking for files or a task held for the
   owner) is one amber line, "▲ … review ›".
5. **SEND stays alone beside the message field.** While the session works it
   still reads what it will do ("SEND ↪" or "SEND ⏸"), but the switch is in
   the panel and on the QUEUES badge. This amends ADR-097.

Later steps of the proposal, not built yet: a review list for every waiting
request, a ⋯ sheet on the phone, and typing the name to delete.

## Consequences

- The header is one line however many settings exist; new settings go into
  the panel, not the header.
- What is unusual about a session is visible at a glance; what is ordinary is
  not shown.
- Destructive actions are a tap further away and set apart.
- "tasks" stays in the board header as before.
