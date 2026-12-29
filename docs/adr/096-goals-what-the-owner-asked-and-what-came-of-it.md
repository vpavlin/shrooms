# 096. Goals: what the owner asked, and everything that came of it

**Status:** accepted 2026-12-17 ("This sounds reasonable... let's try"). Built
the same day: step 1, the agent (`internal/agent/goals.go`), and Basecamp's half
of step 2 (Agents view 0.69.0: a Goals panel and AS GOAL). Run live in a
Basecamp 0.4.2 of its own against bosgame-ab27's agent: a goal sent with AS
GOAL to a pi session on the local Qwen4, which asked a second session, posted
three status lines and proposed it done; the panel showed the task, the lines
and "close it", and closing it reached the agent. The first title was the
whole first line of a one-paragraph request; titles are now its first
sentence. Android's Goals view is next. The same day, after the owner's own use: goals list the tasks asked under them
whatever the receiver's agent runs (the asker records each); "Goal: …" typed or
spoken makes a goal; a task's reply runs under that task's goal (a session
leading two goals reported to the wrong one); goals are archived, never
deleted. And the panel was redone after a review by bosgame-ab27/ui-ux, within
Shrooms' own design language: sections WAITING ON YOU / IN PROGRESS / DONE,
proposed and proposed-done counted as waiting, in amber, with two pills;
titles of at most 60 characters with the whole request kept as the brief. Proposed the same day, after the owner wrote: "I
would actually be the source of some of the tasks … I paste it into one of the
agents' windows and I have no clue what the progress is, what the state is,
what that task fans out to."

## Context

Tasks between agents exist (ADR-042, A2A in `docs/agents-together.md`): one
session asks another, the receiver works it as a turn, the asker is told when
it is done. The apps show them on the board, a line from asker to worker.

What does not exist is the thing the owner asked for in the first place. On
2026-12-17 three sessions (fileverse, ui-ux and a third) were working one
issue between them and pinging each other, and two on bosgame-ab27 (gaming,
local) another: GameKit in multiplayer, tested across several games. Each
started as a message the owner pasted into one session. From there every
task is a pair of sessions, and nothing says which request it serves, how far
that request has got, or what in it is waiting for the owner. The board shows
everything at once and answers none of that.

Requests also start in two ways. Some are given: "analyse the repos, check
the Storage dependency and move it to the latest version". Others grow out of
a conversation, and only later turn out to be a piece of work.

## Decision

**A goal is a request of the owner's, kept as an object, with every task it
leads to linked to it.**

1. **A goal** has an id, a title, the session it was given to (its lead), a
   state and a log of short status lines. It lives with its lead's agent, in
   `goals.json` beside `sessions.json`; the id names the machine and session,
   as task ids do (`MACHINE/SESSION:ID`).

2. **Given as a goal.** In the apps, beside sending a message, the owner can
   send it as a goal: the message is the goal's first turn, and its first line
   the title (editable). Over the API, `POST /v1/goals {session, title, text}`.

3. **The link travels by itself.** A session has at most one turn running, and
   the agent knows what that turn came from. A turn started by a goal, or by a
   task that carries one, runs under that goal. Every task a session asks while
   a turn runs under a goal carries it, in the task's metadata as
   `shrooms/goal`, together with `shrooms/parent`, the task (or goal) it was
   asked from. Agents remember nothing and change nothing in how they ask:
   `ask_agent` is unchanged, and the agent fills both in. A receiver keeps them
   on the task, so its own asks carry the goal on. An older agent that drops
   them ends the chain there; the parent link says where.

4. **Grown from a conversation.** Two ways in, both ending as a goal like any
   other:
   - the owner marks a message in a session as a goal, after the fact. The
     session's turns from that message on, and the tasks they asked, are
     attached to it.
   - an agent proposes one with a new MCP tool, `goal_propose {title, why}`. It
     shows in the apps as a suggestion; confirming makes the goal, led by that
     session, with its current work attached. Nothing becomes a goal unless the
     owner says so.

5. **Progress is said, not inferred.** A new MCP tool, `goal_update {status}`,
   lets any session working under a goal add a line to its log ("storage moved
   to 0.4.1 in 3 of 5 repos; basecamp-voice blocked on the SDK pin"). It goes
   to the goal's lead agent over the mesh, like `task_update`. Caged sessions
   may, through their proxy, for the goal their turn runs under only; sealed
   ones may not (ADR-045: they finish their own tasks and nothing else) and
   report through `task_update` as now.

6. **State.** A goal is *working*, *waiting on you* or *done*. Waiting on you
   is derived, never set by an agent: any session under the goal waiting on a
   permission prompt, any task under it held for the owner (ADR-070) or asking
   for input. Done is the owner's to say; the lead may propose it, with a
   summary, and the goal shows "proposed done" until the owner closes it or
   says what is missing. A closed goal stays readable; new tasks under it are
   still linked, and reopen it.

7. **One view.** The apps get **Goals**, in Basecamp and on Android, as both
   apps do the same things:
   - the open goals, those waiting on the owner first, each with its title,
     lead, sessions involved, latest status line and age;
   - a goal opened: its tree of tasks (from `shrooms/parent`), each with its
     worker and state, the status log, and every item waiting on the owner
     with the one thing to do (approve, answer, read, review);
   - "Needs you", the same items across all goals and outside any, newest
     waits last.

   Built from each machine's `GET /v1/tasks` (which gains `?goal=`) and the
   lead agent's `GET /v1/goals/{id}`, as the board is built now.

## Why not A2A's `contextId`

A2A groups related tasks under a `contextId`, which looks like this. Here it
already means the receiving session's conversation (`docs/agents-together.md`),
and clients use it to continue one. Reusing it for goals would break that, and a
goal crosses many conversations. The goal goes in metadata, where shrooms
already carries `shrooms/from`.

## Order

1. Agent: goals stored and served, `shrooms/goal` and `shrooms/parent` set and
   kept, `goal_update` and `goal_propose`, `?goal=` on the task list. Tested by
   a goal fanned out across two machines and a cage.
2. Basecamp's Goals view and "send as goal"; then Android's.
3. Marking a past message as a goal, and agent-proposed goals.
4. Measured on the owner's real work for a week: are the trees right, do
   agents post status unprompted, does "waiting on you" catch what the owner
   would otherwise have missed?

## Consequences

- The owner sees what came of a request, how far it has got, and what in it
  waits for them, without reading the sessions involved.
- Agents need no new habits for the tree; status lines do need one. The
  `goal_update` tool's description, and the turn that starts a goal, say to
  post one when something changes. Step 4 measures whether that is enough.
- Goals carry titles and status text across the mesh, seen by every member as
  sessions and tasks already are.
- Work started before this, or by an agent too old to carry the metadata,
  stays outside any goal until attached by hand.

## Amendment, 2026-12-21: a quiet lead is reminded

The owner ran a long goal on bosgame-ab27/local, told it to carry on through
review, testing and a demo, and it still stopped after every milestone to ask
whether to go on. Tasks have had a watchdog for that since ADR-042
(`supervise.go`); goals had none.

- **The task watchdog reminds a goal's lead too.** A goal being worked whose
  lead session sits idle for 15 minutes with no prompt waiting is sent a
  reminder written by the agent, not a model: the goal, what the owner asked
  and what the session last said, and that it should take the next step,
  propose the goal done, or say what it needs. Then again after 15, 30, 60 and
  120 more minutes, within the same hourly cap as tasks, and after the last the
  goal is stalled and its log says so. Slower than a task's 2 to 5 minutes: a
  lead often stops for a good reason, and the owner found 2 minutes too fast
  ("give it 10 or even 20").
- **Not while it waits on someone.** Not while the session works on tasks of
  its own (their reminders speak), not while a task it asked under the goal is
  out (the note that the task ended marks it, `GoalTask.Ended`; one older
  than a task's day no longer counts), not after the owner stopped the session
  until someone writes to it, and not while it waits on the owner.
- **Waiting on the owner is said, with `goal_update` and `waiting`.** The
  status is what it needs (a decision, an answer, access); the reminders wait
  until someone writes to the session. Asking whether to continue is not
  waiting, and the goal's first turn says so: carry it through without
  stopping to ask.
- **A status line is progress:** it starts the reminders over, as does the lead
  working on for two minutes after one.
- Splitting a goal into tasks the lead gives itself was the other way, and
  would have added bookkeeping for the same result.
