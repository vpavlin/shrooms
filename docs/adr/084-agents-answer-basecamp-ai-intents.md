# 084. Shrooms Agents answers Basecamp's AI intents, from a core of its own

**Status:** accepted 2026-11-26 by the owner ("split it and keep working on this
so that we have ability to chat about a document from Fileverse to the Shrooms
agent"); built. Ran live on 2026-11-27 in Basecamp 0.3.2 with Fileverse 0.24.0
and AI Gateway beside it: the chooser offered both; Fileverse's AI chat got a
searched answer and an edit card from a new sealed agent, which was deleted
when the chat closed; "Write with AI" (`ai.ask`) did the same in one turn.

## Context

Basecamp apps ask for AI through intents: `ai.ask` (one answer), `ai.chat`
(stateless messages) and `ai.session` (a conversation). AI Gateway
(atlas/whisperbox, github.com/vpavlin/ai-gateway-basecamp) provides them over
plain model APIs. Fileverse uses `ai.ask` for its "Write with AI" actions and
`ai.session` for its document chat.

An intent gets exactly one answer, and Basecamp confirms every request with the
user (a chooser when two apps provide it), so a chat cannot send an intent per
message. `ai.session` therefore opens a conversation with one confirmation and
names a **core module**; the caller's core then calls that module directly
under the `ai-session/1` contract (AI Gateway's `docs/ai-session-contract.md`):
`sessionChat(sessionId, turnJson)`, `job(jobId)`, `jobDelta(jobId, since)`,
`cancel(jobId)`, `closeSession(sessionId)`. Edits are not the provider's: the
caller asks for JSON `{reply, edits}` and applies the edits itself.

Václav's point: a document chat with an *agent* beats one with a bare model.
The agent can search and read the web instead of inventing an answer ("give me
a summary of Logos"), it runs on whichever machine and with whatever setup the
owner gave it, and Shrooms Agents already sends turns to agents and streams
their replies.

Two facts of the existing code shaped the decision:

- The agents' code lived in `shrooms_core`, the mesh's core, which the Agents
  view depended on. An `ai.session` answer would have named the mesh's core,
  and Agents and Shrooms are separate products (the owner's rule).
- `ai-session/1` is core to core: a ui_qml view can answer the intent but
  cannot be called for the turns.

## Decision

- **A core of its own:** `shrooms_agents_core` (in `basecamp-agents/core/`)
  takes the agents' code out of `shrooms_core`, which keeps only the mesh. The
  Agents view depends on it alone: the peers to look for agents among come from
  the local agent's `GET /v1/peers`, not from the daemon, so Agents in Basecamp
  works without the Shrooms module installed, as it already does without a mesh
  (ADR-056). Its settings move to its own file, read once from the old one.
- **The view provides** `ai.ask`, `ai.chat` and `ai.session`, with a consent
  page that says where the text goes: which agent, on which machine, what model
  provider is behind it, and that it may search the web with parts of the
  document.
- **The core serves `ai-session/1`:** a session is an agent session; a turn is
  one message to it carrying the question, the document when it changed, the
  selection, and, when the caller asks for JSON, the schema and the instruction
  to end with that JSON alone. A job follows the session's live events from the
  turn's own message to its `result`:
  - `jobDelta` streams the agent's text as it writes it, and short notes for its
    tools ("searching the web…"), for display only;
  - `job` answers the turn's final text, the `result` of the harness's turn, which
    the caller shows and parses in place of the stream (verified in Fileverse's
    view, 2026-11-27);
  - `cancel` interrupts the turn; `closeSession` forgets the session, and deletes
    it when this core created it.
  - `ai.ask` and `ai.chat` are one turn each, answered whole.
- **The default agent is a sealed cage** (ADR-045) created for the document
  chat: internet, no files or keys of the machine, asks nothing, and
  approving its own tools: nobody watches it, and the first live run waited on
  its first web search for good. The cage is what contains it. The document
  is untrusted text sent to something that can act; a sealed cage can search
  and fetch but has nothing on the machine to reach or leak. Choosing one of the
  owner's existing sessions instead is offered, with that warning on the consent
  page. A machine without the sealed token offers only existing sessions.
- **Privacy is reported honestly:** an agent backed by a cloud model is
  `standard`, never `local`; a turn whose `minPrivacy` cannot be met is refused.
- **No dependency is asked of callers.** Fileverse finds the core by the name in
  the `ai.session` answer and calls it by name, verified on Basecamp 0.3.2. If
  Basecamp later stops undeclared calls, AI Gateway is hit the same way; that is
  a question for Basecamp, asked upstream (long-lived intent sessions), not a
  reason to make every app depend on every provider.

## Consequences

- Fileverse's AI chat and "Write with AI" offer Shrooms Agents beside AI Gateway
  with no change to Fileverse or the contract.
- Answers are slower than a model API's (an agent takes several steps); the
  stream shows what it is doing meanwhile.
- `shrooms_core` loses the agents' methods: an Agents view older than this one
  stops finding agents once `shrooms_core` is updated, until it is updated too.
  Both are published together.
- Agents expect a JSON schema less reliably than an API's `response_format`;
  when the final text is not the JSON, Fileverse falls back to prose for that
  session and nothing breaks, but edits come as prose.
- Turns carry the whole document when it changed: a large document makes every
  such turn large. The agent API takes it; nothing here caps it yet.
