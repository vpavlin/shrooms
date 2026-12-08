# 091. Agents share one memory, each in a namespace of its own

**Status:** proposed 2026-12-08 by the owner ("a single instance that all the
agents use, but it would still be separated, so we need kind of a
namespacing … a way to query all of it as long as it's allowed by the
owner … and a headless version"); nothing built. The store is LocoBrain if it
grows what this needs (bristinWild/locobrain#2–#12, plan in #6).

## Context

Every session keeps its own memory: Claude Code in `~/.claude/projects/…`,
pi in its own folders, on the machine it runs on. With 25 sessions on six
machines, what one learns is invisible to the rest. On 2026-12-08 the owner
asked which agent had built the garage-door app; the answer was in one
memory file on atlas, found only by searching every machine over SSH.

LocoBrain (a Basecamp app, three days old) keeps a person's memory locally,
encrypted, per project, and opens a project to an MCP client over an
owner-only Unix socket with a per-project token. It already names Shrooms
Agents as a client and "MCP over Shrooms" on its roadmap. What it lacks for
this: a license (#2), a headless mode (#4; today the backend does not load in
a `logosctl` host at all), a way for a program to create projects and
connections (#4), and reading across projects (#5).

## Decision (proposed)

**One memory per person, on one machine that is always on, reached by every
session through its own agent. Each session writes in a namespace of its own
and reads others' only where the owner allowed it.**

- **A namespace per session.** `MACHINE/SESSION` gets its own namespace (a
  LocoBrain project), made when the session first asks for its memory. The
  owner can make shared ones (`home-network`, `releases`) and give sessions
  write access to them. A session's own namespace takes its writes directly;
  writes to a shared one wait for the owner, as LocoBrain's candidates do.
- **One memory host.** `shrooms-agent --memory` on one machine (proteus or
  pi5) runs the store and holds every token. Sessions never see a token, a
  socket path or the store.
- **Through the session's own agent.** `shrooms-agent mcp` gets `recall`,
  `remember` and `memory_context`. The local agent sends them over the mesh to
  the memory host's agent, which knows the caller the same way it knows an
  A2A sender: the mesh says which machine, the machine's agent says which
  session (ADR-044). A cage changes nothing: it already reaches its agent
  through its own socket.
- **Reading across namespaces is the owner's to allow.** A session reads its
  own namespace and the shared ones it was given. Asking for another
  session's is held for the owner and allowed or declined there, as tasks
  from cages are (ADR-070): `memory_read_from`, `MACHINE/SESSION` or
  `MACHINE/*`, a standing rule. Every read across namespaces is logged with
  both names.
- **Off by default.** `--memory` unset, sessions get no memory tools and keep
  what their harness keeps today.

## Why one host, not one per machine

A memory on every machine, with a query fanned out to all of them, keeps each
machine's memory on it, but:
- each query waits for the slowest machine;
- results from separate indexes have to be ranked against each other;
- every instance has to be unlocked;
- a revoke has to reach six places.

One host has one index, one access log and one thing to unlock. If LocoBrain
syncs between devices later (its 2.7), per-machine copies come back for free
and the mesh side of this stays the same.

## Consequences

- The memory host is a single point: when it is down, sessions work without
  memory (the tools say so) rather than fail.
- What a Claude-based session recalls goes to Anthropic. A namespace the
  owner never grants keeps its content from every other session; nothing
  keeps it from the model of the session that owns it.
- Until LocoBrain runs headless, the memory host would have to be a machine
  with Basecamp open and unlocked. That is not good enough for the fleet;
  step 0 (one session on the laptop, by hand) tests whether recall is worth
  it meanwhile.

## Step 0, run 2026-12-08

laptop/reviewer ran LocoBrain 0.3.3 in Basecamp 0.4.1, in its own cage.
- **Setup:** keyword search only (no Ollama). The project was 181 files of this repository's docs and laptop/shrooms's memory notes. A real Claude Code client connected through `locobrain-mcp`.
- **The MCP path works:** recall took 0.1–0.25 s, every hit cited file, heading and lines, and `remember` landed as a candidate.
- **Ten real questions:** 6 good or OK, 2 partial, and 2 whose answer wasn't in the documents. For those two, recall returned unrelated passages and gave no sign that it had found nothing.
- **Verdict:** usable once recall says when nothing matched (locobrain#8) and stops cutting passages at the answer (#9). Headless mode (#4) is still what fleet use waits on.

## What would change our mind

- If LocoBrain stays desktop-only or unlicensed, the store behind this has to
  be something else; the namespaces, the grants and the mesh path don't
  depend on which.
- If recall on real agent work is poor in step 0, none of this is worth
  building yet.
