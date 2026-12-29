# 097. A message to a working agent steers it, unless the owner queues

**Status:** accepted 2026-12-19 by the owner ("yes, and deploy to bosgame
local and jimmy"); built for pi.

## Context

pi takes a message that arrives while it works in one of two ways: *steer*,
delivered after its current tool call (it drops the rest of what it planned
and reads the message), or *follow-up*, delivered when the whole turn has
ended. The agent sent every message as a follow-up (`piCodec.Turn`): a
correction waited while pi carried on the wrong way, and the only way to
reach it sooner was stop. The owner: "that is wasting a lot of compute as the
agent will keep going and cannot be really interrupted other than with stop".

## Decision

- **A setting per session, `while_working`: `steer` or `queue`**, kept with
  the session's other settings (`queue_while_working` in sessions.json) and
  set with `POST /v1/sessions/{name}/settings`. Every app and every sender
  then behaves the same; SEND stays the only button.
- **Steer by default.** Queue is for lining up the next piece of work behind
  the current one.
- **Only where the harness can steer** (`Caps.Steer`, pi today). Elsewhere the
  session says nothing (`while_working` empty) and the setting is refused, so
  no app shows a switch that would not do what it says.
- Messages still always carry a `streamingBehavior`, so pi never refuses one as
  busy (it did when one arrived between a failed attempt and its retry,
  2026-10-07); an idle pi starts the message either way.
- The Agents view shows the choice beside SEND ("↪ steers" / "⏸ queues"),
  lit while the session works, and switches it with a click. *Amended by
  ADR-098:* the switch moved to the session's settings panel and a QUEUES
  badge; SEND only says what it will do ("SEND ↪" / "SEND ⏸").

## Consequences

- A correction reaches a working pi at its next step instead of after the turn.
- Steering cuts a turn's remaining plan short; to keep the plan and add to it,
  the owner switches the session to queue.
- Android shows the same switch above its send button (Agents 0.70.0, vc 70).
- Also in this change, because it showed up while using the steered sessions: a
  pi turn that runs out of output before it answers (Qwen4 thought through
  32768, then 65536 tokens) is continued by the agent by itself, with a turn
  telling the model to answer or take the next step now, at most twice in a
  row (`afterTurn`). On bosgame the model server caps thinking as well
  (`--reasoning-budget 24576`), so it is the exception.
