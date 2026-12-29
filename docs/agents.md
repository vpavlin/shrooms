# Agents on the mesh

**Status (2026-11-12):** in daily use from a phone and from Basecamp since
2026-10-03, the day it was built. **Shrooms Agents** is its own app and its
own Basecamp module, beside shrooms (decided 2026-10-03, below). It also runs
on a machine with no mesh, for that machine's own user (ADR-056).

Talk to the coding-agent sessions (Claude Code, pi, OpenCode) on every machine you own,
from the phone, over the mesh — and approve what they want to do from there.
It replaces `cl` (tmux sessions reached over SSH), whose phone interface is a
terminal.

The point is privacy and independence: nothing leaves the mesh. Claude Code's
own Remote Control does much of this through a cloud relay; this does not.

This is the reference: the shape, the access model, the whole HTTP and A2A
API, the events, the command line and the files on disk. The guides say how
to use it:

- [Using it](agents/using.md): the apps — the list, the board, a
  conversation, files and voice notes, reading aloud, usage;
- [Setting up](agents/setup.md): installing the agent, Claude Code, pi
  and OpenCode, voice notes, the apps, troubleshooting;
- [Agents together](agents/together.md): agents asking each other, tasks
  and the watchdog, from a shell or any A2A client;
- [Cages](agents/cages.md): sessions in containers of their own.

## Shape

```
Shrooms Agents (Android)  ─┐
Shrooms Agents (Basecamp) ─┼─ HTTP over the mesh ──▶  shrooms-agent (each machine)
other agents (A2A)        ─┤   (or its own socket,        │ one process per session
                           │    on this machine)          ▼
                           │              claude -p, pi or opencode acp (optionally in a cage)
shrooms (VPN, the mesh) ───┘  the network all of them run over
```

- **`shrooms-agent`** is a separate binary, not part of the daemon. Shrooms is
  the network; something that runs code on request does not belong in its
  most privileged process. It runs as the user (a systemd user unit, started
  through a login shell so sessions find what a terminal finds).
- **Shrooms Agents is a separate app, and a separate Basecamp module**
  (decided 2026-10-03, ADR-036). Agents grow out of the mesh and are not the
  mesh: the two change at very different speeds — the network should be
  boring, the agents UI changed a dozen times on its first day — and an app
  that records audio and drives machines that run code is a bigger target
  bundled into a VPN. The dependency runs one way: agents need the mesh for
  addresses, access and discovery; the mesh does not need agents. Its mark is
  the mushrooms alone (assets/agents_logo.py), shrooms' is the mycelium.
  - **Android:** the "agents" build of the same code
    (xyz.vpavlin.shrooms.agents), signed with its own key, kept outside the
    repository (~/apk-signing/shrooms-agents) with its password beside it. It
    is no mesh client: the shrooms app's "agents" link opens it and hands over
    the peers it can reach, and an agent lists the mesh as its machine sees it
    (`/v1/peers`), so knowing one finds the rest.
  - **Basecamp:** `shrooms_agents`, a view of its own with a core of its own,
    `shrooms_agents_core` — which does all the networking, since Basecamp's
    sandbox forbids it in a view, on threads of its own so no call freezes the
    window. Until 2026-11-27 it shared the mesh's `shrooms_core` (ADR-084).
  - **Other Basecamp apps** can ask for an agent: the view answers Basecamp's
    `ai.ask`, `ai.chat` and `ai.session`, and its core serves the
    `ai-session/1` turns, so Fileverse's AI chat can talk about a document with
    an agent that searches the web. A new sealed agent is the default, since a
    document can carry instructions (ADR-084).
- One repository, one set of tools.
- **Not only Claude Code.** Sessions run on a pluggable harness: Claude Code,
  pi (on any model pi is set up with, a local one included), or OpenCode
  (over its ACP server, ADR-061), with more to be added the same way —
  docs/agents-harnesses.md is the guide. A harness is offered whole or not at
  all (ADR-062).
- **Cages.** A session can run in a rootless podman container of its own
  instead of as the user directly (docs/agents-in-cages.md,
  [Cages](agents/cages.md)).

## Access: the bind is the access control

`shrooms-agent` listens in two places, and no others:

- **its own unix socket**, always (ADR-056): `agent.SocketPath()`,
  `$XDG_RUNTIME_DIR/shrooms-agent/agent.sock` by default (`--agent-socket`),
  in a 0700 directory, so only its user can open it. This machine's user,
  Basecamp on it, the sessions' own tools and the cages' proxies reach the
  agent here. A request over the socket is this machine's, and is recorded as
  from this machine, by its name on the mesh (its hostname without one);
- this device's **overlay address** on each mesh it serves, on a fixed port
  (**7387**). Per ADR-026, only mesh members can route to that address: the
  WireGuard tunnel admits configured members only.

Without a shrooms daemon, or with one in no mesh, the agent serves the socket
alone, with no TCP at all, and this machine is the only one. It keeps asking
the daemon (every 30 s while it serves no mesh, every minute after) and starts
serving on a mesh address as soon as there is one: when shrooms is installed,
when the machine joins its first mesh or another one. No restart.

So:

- reachable by this machine's user and by members of those meshes, not by the
  LAN or the internet;
- the caller's source address *is* its device key's overlay address, so every
  request is attributed to a named device with no logins and no tokens. The
  name is the peer's as the daemon lists it, `NAME.MESH` (`laptop.default`);
- a TCP request the daemon does not name as a peer is refused (403): one from
  loopback or from this machine's own mesh address included. Any local user
  can make one of those, so they say nothing about who asks; this machine's
  user comes through the socket (audit F-24, 2026-10-19);
- the port appears in peers' view through `announce_bound`, which is how the
  phone discovers it.

**Decision (2026-10-03): who may talk to an agent = the members of the meshes
listed in its config.** Every device on the meshes is the owner's today; the
list is the rail for the day a mesh is shared. To change later: a per-device
allowlist by key.

Another local user on the same machine can connect to the overlay address,
but is refused there, as above, and cannot open the socket.

### Sessions per mesh

A machine on several meshes serves its agent on all of them, and every
session used to be visible on every one. Now a session can be **limited to
some of its machine's meshes**: the `meshes` setting, by this machine's labels
for them (`GET /v1/meshes` lists them). Empty means every mesh, which is how
existing sessions stay. Decided in
[ADR-049](adr/049-sessions-per-mesh.md).

From a mesh not on the list, the session does not exist. It is not listed,
can't be opened, renamed, caged or deleted, isn't on the machine's A2A card,
can't be asked or sent files, and its tasks are hidden. Every such route
answers as it would for a session that isn't there. The caller's mesh is
part of the name the daemon gives it (`phone.home`). This machine itself,
through the socket, always sees every session. An address the agent can't
name is no one, on no mesh, and is refused.

**Moving a session between meshes** is changing that list. For example, a
session for the household goes on `home` alone, and one for work on `office`
alone.

One route is narrower: `POST /v1/tasks/{id}`, a worker finishing its task, is
refused (403) to any caller the mesh names, so only this machine's own
sessions can say their tasks are done.

## Talking to Claude Code

Each session is a `claude -p` process run with `--input-format stream-json
--output-format stream-json --verbose --permission-prompt-tool stdio`, in the
session's directory. Observed on 2.1.287:

- user turns go in on stdin as `{"type":"user","message":{...}}`;
- assistant text, tool use and tool results come out as `assistant` / `user`
  messages, a turn ends with `result`;
- **a permission prompt arrives as a `control_request` with subtype
  `can_use_tool`** (tool, input, description, suggested "always allow" rules)
  and is answered with a `control_response` — `allow` (with the input) or
  `deny` (with a reason). Without `--permission-prompt-tool stdio`, prompts are
  denied automatically;
- `AskUserQuestion` reaches the host the same way, so multiple-choice
  questions can be answered from the phone too;
- every session has an id, and `--resume <id>` continues it after the process
  has gone.

The user's own Claude Code settings apply (permission rules, model, hooks), so
a session behaves as it would in a terminal. pi runs in its RPC mode, and
OpenCode as its ACP server (`opencode acp`, ADR-061); each one's codec
translates what it writes into the same stream-json messages, so the apps and
the event log see one shape (docs/agents-harnesses.md, ADR-054).

A process lives while the session is in use and is stopped after it has been
idle for 30 minutes; one that has not ended 30 s later (Claude Code keeps
running while a background job does) is killed. The next message resumes it
by id. A session marked
`keep_running` is never stopped as idle and is started again within 15 s
whenever it ends. A session is a name and a directory — the same thing `cl`
keys on. A name is letters, digits, `.`, `_` and `-`, starting with a letter
or digit, at most 64 characters.

## API (HTTP + JSON, server-sent events)

On each machine's overlay addresses, port 7387, and on the agent's socket.
Bodies are JSON; an error is `{"error": "…"}` with a 4xx or 5xx status.
`{name}` is a session's name.

### Sessions

| Route | Request | Response and notes |
|---|---|---|
| `GET /v1/sessions` | `?tail=N` (at most 20) | `{sessions: [Info], limits, credits, machine}`: the sessions (fields below), this machine's name, with where the Claude subscription stands (`limits`) and the pay-as-you-go keys (`credits`), so an app shows both at a glance without asking for usage. `?tail=N` adds each session's `tail`: its last N lines, oldest first — what was asked (`› you:`), the model's text, its tools (`▸ Bash make test`) and tasks (`◆ task …`) — for Basecamp's board |
| `POST /v1/sessions` | `{name, dir, harness?, auto_approve?, keep_running?, cage?}` | 201, the new session's Info. Claude Code unless `harness` names another (`pi`, `opencode`; `GET /v1/harnesses`). `dir` (`~` is the agent user's home) is made if it does not exist, once the request is otherwise accepted, and refused if it is a file. `cage: {}` runs it in a container of its own; `{"image": …, "nix": true, "github": true, "shared": true, "memory": "16g", "cpus": "8"}` for another image, the machine's nix, the owner's gh login, the folder caged sessions share (ADR-057), and limits of its own; `{"sealed": true}` a sealed cage (ADR-045: internet only, the machine's sealed token, asks nothing, results in `~/shrooms-outbox/<session>`; any harness, its model only through the gateway; Claude Code refused without the token). Info's `cage` then carries `sealed` and `outbox` |
| `POST /v1/sessions` | `{name, resume, dir?, harness?, cage?}` | 201: continue an existing conversation — Claude Code's, or with `harness: "pi"` pi's; not OpenCode's, whose conversations are not listed (`takeover` off) — by its id, in the directory it ran in (read from its transcript when `dir` is not given). Refused for one whose directory is not on this machine: a `~/.claude` copied from another machine brings its transcripts along, and those cannot be continued here, nor is their directory made |
| `DELETE /v1/sessions/{name}` | | 204: stop and forget it (its event log goes too) |
| `PATCH /v1/sessions/{name}`, `POST /v1/sessions/{name}/settings` | `{auto_approve?, starred?, keep_running?, model?, skills?, responsibilities?, meshes?, accept_caged?, accept_caged_from?, decline_tasks_from?, accept_files_from?, ignore_file_request?, fresh_by_agents?}` | 200, Info. 403 to a request carrying `X-Shrooms-Caged`. POST is for clients that cannot send PATCH (Android's HttpURLConnection). A star is kept on the agent, so every device lists starred sessions first, above each machine's others. `keep_running`: for an agent that works on its own (a heartbeat, a chat bridge in its extensions), Jimmy on pi5 being the first. `model`: the model it runs on, `""` for its harness's default on this machine; kept across restarts, its process stopped so the next message runs on it; 409 unless the session is idle with no prompt waiting. `skills` (`[{name, description?, tags?}]`, A2A's AgentSkill) and `responsibilities` (`[text]`): what it is good at and may do without asking, on its card and in `list_agents` (ADR-063); each the whole list, at most 20. `meshes`: the meshes it is there for, the whole list, empty for all (Sessions per mesh). `accept_caged`: whether the session takes tasks from caged agents (ADR-044; default yes for a caged session, no otherwise); turned on, it starts the tasks held from them. `accept_caged_from`: the caged agents it takes tasks from although `accept_caged` is off, the whole list, MACHINE/SESSION or MACHINE/*, which starts the tasks held from them; `decline_tasks_from`: reject the tasks held from one (ADR-070). `accept_files_from`: who the session takes files from, the whole list; `ignore_file_request`: a refused sender's request set aside (docs/agents-files.md). `fresh_by_agents`: other agents may start it fresh (ADR-072). Every change but a star and a set-aside request is recorded as a `setting` event |
| `POST /v1/sessions/{name}/rename` | `{name}` | 200, Info; 409 if the name is taken or not valid, 404 if there is no such session. The event log moves with it; files sent to it stay where they were kept, since its messages name them by path; its process goes on undisturbed. Recorded as a `renamed` event, on which every app following it moves what it keeps under the name (the copy, unread, auto-play, the outbox) |
| `POST /v1/sessions/{name}/restart` | | 204: end the session's process at once — killed, since a request hanging on a dropped connection (`API Error: Connection dropped (ECONNRESET)`) answers neither an interrupt nor the end of its input — and start it again on the same conversation. The turn in progress is lost; turns queued behind it go on. Only this session's process: the others on the machine, which a restart of shrooms-agent would end too, are untouched. A `restarted` event |
| `POST /v1/sessions/{name}/new` | | 200 `{session, archived}`: start it on a fresh conversation (ADR-072): its name, cage, model, settings and role stay; the next message begins a new conversation, the old one stays in its history (a `new_conversation` event). A caged session's working directory is cleared into `archive/<session>/<time>/` beside the agent's state, kept 30 days, but for dot-entries, `AGENTS.md`, `CLAUDE.md` and what `.keep` lists; its cage, with what is installed, is not touched. An uncaged one's directory is not touched. 409 while it works, has messages waiting or has a task open; 403 from a cage. Another agent asks with a task instead (`shrooms/fresh`, docs/agents/together.md) |
| `POST /v1/sessions/{name}/cage` | `{"cage": {image?, nix?, github?, shared?, sealed?}}` or `{"cage": null}` | 200, Info; 409 unless the session is idle with no prompt waiting, or when the machine has no podman. Moves a session into a cage, changes its cage, or takes it out. Its process is stopped and the conversation resumes where it now runs with the next message; a cage changed or left is deleted, with what was installed in it. A `caged` event |
| `POST /v1/sessions/{name}/cage/limits` | `{memory, cpus}` | 200, Info: a caged session's own memory (`16g`, `512m`) and CPUs (`8`, at most the machine's cores), `""` for the machine's (4g and 2). Applied to its cage as it is (`podman update`), so what was installed stays. 409 for a session not caged or a limit not valid; 403 from a cage. A `setting` event |
| `GET /v1/sessions/{name}/schedule` | | `{routines, paused}`: the session's routines (ADR-064, ADR-099), each `{id, title, author, start, recur?, fields, next?, runs?, checks_off?}`: `next` when it is due next, `runs` its last runs (`{occ, ran, changed, woke, result}`, newest last, where the agent keeps them), `checks_off` when its checks do not run because the session wrote them outside a cage; `paused` says why none runs, or is empty. 409 when the session has no calendar (a machine with Scala that has not given it one) |
| `GET /v1/schedule` | | `{machine, sessions: [{session, routines, paused?}]}`: every visible session's routines, as above, for an overview of what runs when; sessions with none are left out |
| `POST /v1/sessions/{name}/schedule` | `{id?, title, start, freq?, interval?, prompt?, checks?, enabled?, maxCost?, timeoutMin?}` | 200 `{id}`: adds a routine, or changes the one `id` names. `start` RFC 3339; `freq` `daily`, `weekly`, `monthly` or `yearly`, empty for once; a prompt, checks (shell lines run first, the model woken only when their output changed), or both. Written by the owner, unless `X-Shrooms-From-Session` names this session or it comes from its cage: what the `schedule` tool does (ADR-099) |
| `DELETE /v1/sessions/{name}/schedule/{id}` | | 204: removes a routine |
| `POST /v1/sessions/{name}/schedule/{id}/run` | | 200, the run `{occ, ran, changed, woke, result}`: runs the routine now, at its owner's asking. Its checks run (by the same rule as any run) and the session is woken whatever they print, outside quiet hours and past the day's caps; kept as a run. Not from a cage (ADR-099) |
| `GET /v1/harnesses` | | `{harnesses: [{name, title, caps: {approve, takeover}}], cage: {available, image, images, nix, sealed, shared, shared_in, shared_root, ready, building, error}, claude_login: {…}}`. `claude_login` is as `GET /v1/claude/login`. The coding agents this machine runs sessions of, Claude Code first, then those found (`pi`, `opencode`). `approve`: it asks before using tools, so auto-approve means something (Claude Code only); `takeover`: its conversations from elsewhere can be listed and continued. `cage`: `available` where the agent found podman (absent fields when it did not), `image` the machine's, `images` those offered (the machine's first, then the workbench and the desktop), `nix` when the machine has nix to give, `sealed` when it has a token for sealed cages, `shared` and `shared_in` (`/shared`) for the shared folder and `shared_root` podman's volume directory where it is on the machine (ADR-057), `ready` once the image is there, `building` while it is built, `error` why the last build failed |
| `GET /v1/llm/basecamp` | | `{set, base?, models?, since?}`: whether AI Gateway is a model upstream here (ADR-094), at which loopback address, and the models it offered when set; never the token. Over the agent's socket only |
| `PUT /v1/llm/basecamp` | `{base, token}` | 200, as GET: AI Gateway's local endpoint (`http://127.0.0.1:PORT`, on this machine's loopback only) and its token, checked against its `/v1/models` first. Caged sessions then reach it as the upstream `basecamp`, and pi gets it as a provider of that name; the agent adds the token, the cage never has it. Over the agent's socket only: 403 from the mesh |
| `DELETE /v1/llm/basecamp` | | 204: forgets it. Over the agent's socket only |
| `GET /v1/harnesses` | | `{harnesses: [{name, title, caps: {approve, takeover}}], cage: {available, image, images, nix, sealed, shared, shared_in, shared_root, ready, building, error}, claude_login: {…}}`. `claude_login` is as `GET /v1/claude/login`. The coding agents this machine runs sessions of, Claude Code first, then those found (`pi`, `opencode`). `approve`: it asks before using tools, so auto-approve means something (Claude Code only); `takeover`: its conversations from elsewhere can be listed and continued. `cage`: `available` where the agent found podman (absent fields when it did not), `image` the machine's, `images` those offered (the machine's first, then the workbench and the desktop), `nix` when the machine has nix to give, `sealed` when it has a token for sealed cages, `shared` and `shared_in` (`/shared`) for the shared folder and `shared_root` podman's volume directory where it is on the machine (ADR-057), `ready` once the image is there, `building` while it is built, `error` why the last build failed |
| `GET /v1/claude/login` | | `{logged_in, method, email, error, flow?}`: this machine's Claude Code login, from `claude auth status` (ADR-081), read at most every 30 s (`?fresh=1` now). `error` when it could not be read. `flow: {id, url, state, error}` is a login started from an app: `waiting` for its code, `checking`, `done` or `failed` |
| `POST /v1/claude/login` | | 200, the flow: the agent starts `claude auth login --claudeai` and answers with the URL to sign in at. Replaces a login still waiting. Not for cages |
| `POST /v1/claude/login/{id}/code` | `{code}` | 200, `{flow, login}`, the flow `checking`: the code from the sign-in page, handed to the waiting login. Ask `GET /v1/claude/login` for how it ended. 409 when that login is not waiting |
| `DELETE /v1/claude/login` | | 204: gives up on a login in progress |

### A session's conversation

| Route | Request | Response and notes |
|---|---|---|
| `GET /v1/sessions/{name}/events` | `?after=N&tail=T`, or the `Last-Event-ID` header | Server-sent events: the session's events after N, then live ones as they happen. Each is `id: SEQ` and one `data:` line of the event's JSON. `Last-Event-ID`, which an SSE client sends by itself on reconnecting, wins over `after`. `tail=T` with `after=0` starts at the last T events instead of the first: both apps open a session at its last 300 and offer to load the rest; a reconnect is never trimmed. `partial` events carry no id. A comment every 20 s lets a phone on mobile data notice a dead connection; a client too slow to keep up has its stream ended and reconnects without losing anything |
| `POST /v1/sessions/{name}/messages` | `{text, id?}` | 202: a user turn, sent as from the calling device. `id`, made on the device, makes sending again harmless: one already taken (the last thousand, remembered across restarts from the log) answers 200 `{"duplicate":true}`. While a voice note is being transcribed a message waits behind it, so turns reach the model in the order they arrived. 409 when it cannot be sent. From a person, a message starting "Goal:" (any case) is a goal instead (ADR-096): 202 `{goal}`, the rest its first turn. A note about a task the session asked (`[shrooms task REF …]`, from the worker's agent, with `goal` and `parent`) runs under that task's goal, or under the goal that recorded REF when the worker's agent does not say |
| `POST /v1/sessions/{name}/prompts/{id}` | `{allow, message?, answers?}` | 204: answer a permission prompt; 409 when the prompt is gone (its process ended). A question from the model (Claude Code's AskUserQuestion tool) arrives as a prompt for that tool, even under `--dangerously-skip-permissions`, and is answered with `allow` and `answers` (question → chosen label, labels joined by ", ", or the person's own words), which the agent puts into the tool's input; allowed without answers it is refused (409), since the model would read it as "the user did not answer". Auto-approve never answers a question. An `answer` event |
| `POST /v1/sessions/{name}/interrupt` | | 202: stop the current turn; 409 when nothing runs. The session's open tasks get no reminders until someone writes to it again |
| `GET /v1/sessions/{name}/history` | `?limit=N&before=T` | `{history: [{time, role, text}]}`, oldest first: what was said before this agent had the conversation, from the harness's transcript (its last 4 MB). `limit` 30 by default, at most 200; `before` an RFC 3339 time |
| `GET /v1/sessions/{name}/search` | `?q=…&limit=N` | `{found: [{seq, time, role, snippet, text?}]}`, newest first (50 by default, at most 200): the turns of the whole conversation containing q — what was typed and the model's text, not tools — ignoring case and Czech diacritics. From the session's events (`seq` to jump to) and, for what came before them, the transcript (`seq` 0, with the whole `text`, up to 16 KB). About a second on a 190 MB transcript |

### Files and voice notes

| Route | Request | Response and notes |
|---|---|---|
| `POST /v1/sessions/{name}/files` | `?name=FILE`, the bytes as the body | 201 `{path}`: kept under the agent's state directory (50 MB at most), for the next message to name. The name is reduced to safe characters and prefixed with the time, so it cannot decide where the file lands |
| `POST /v1/sessions/{name}/voice` | `?name=FILE&id=ID`, the audio as the body | 202 `{path}`: a voice note as a turn. Kept like a file and answered at once; transcribed here in the background and sent as the device's message (a `message` event with `voice`, the recording's path). Its progress is a `voice` event. The same `id` again answers 200 `{"duplicate":true}`. 501 when this machine has no speech-to-text |
| `POST /v1/sessions/{name}/voice/{id}/retry` | | 202: transcribe a failed voice note again, from its kept recording; 409 if there is no such note, it did not fail, or the recording is gone |
| `POST /v1/sessions/{name}/publish` | `?area=&folder=&name=`, the file as the body | 200 `{url, urls, size}`: a file a session publishes for people and other agents to open (ADR-079), what `publish_file` calls. `area` is one of `projects`, `reviews`, `releases`, `notes`, `tmp`; `folder` what it belongs to (the session's name by default, at most four deep); at most 100 MB. Put on the mesh's file server (`--files-url`, any server that takes a PUT, checked after) or, without one, kept in `published/` and served at `/files/` on this agent's mesh addresses, `urls` one per mesh by `MACHINE.MESH.mesh`, the session's own meshes first. Only this machine's sessions, over the socket or their cage's proxy, a cage only as its own session (403 otherwise); never a sealed one (403). A `file` event `{published, name, size}`. 400 for an area or name not allowed, 502 when it could not be stored |
| `GET /files/{path...}` | | What this agent keeps in `published/`, to anyone who passes the gate (mesh members, and this machine's user). Nothing under a dot-name |
| `POST /v1/sessions/{name}/transcribe` | `?name=FILE&lang=CODE`, the audio as the body | 200 `{path, text}`: a voice note kept like a file and transcribed on this machine, not sent. Parakeet v3 (the default) detects the language and ignores `lang`; with a Whisper model (`--stt-model`), naming it halves the time. 501 without speech-to-text |

Voice notes are on when the agent finds its model (by default
`~/.local/share/whisper/ggml-parakeet-tdt-0.6b-v3-q4_k.bin`, from
`ggml-org/parakeet-GGUF`) and the CLI that runs it (`parakeet-cli` from
whisper.cpp) on its PATH; docs/speech-to-text.md has the engines. No audio
reaches a speech service.

### The machine

| Route | Request | Response and notes |
|---|---|---|
| `GET /v1/usage` | `?since=2006-01-02` | `{machine, rows, limits, credits}`: usage, plan limits and credits (below). `machine` is the hostname |
| `GET /v1/conversations` | `?limit=N` | `{conversations: [{id, dir, modified, size, last_user, last_assistant, adopted_by, terminals: [{pid, dir, tmux, args}]}]}`, newest first (30 by default, at most 200): this machine's Claude Code conversations — where each ran, its last exchange, the session continuing it, and any terminal `claude` open in the same directory (with its tmux session). Only those whose directory is on this machine |
| `POST /v1/terminals/{pid}/stop` | | 204: end a terminal's `claude` so its conversation can be continued here; only Claude Code run by this user by hand (404 otherwise). Any device on the mesh may, as for the rest of this API: it is how the phone takes a terminal's conversation over |
| `GET /v1/peers` | | `{peers: [{name, mesh, overlay, online}], self: [{name, mesh, overlay}]}`: the mesh as this machine sees it, so a client that knows one agent finds the rest, and this machine on each of its meshes. `online` as the daemon last said, within a minute (an agent from before it leaves it out); Basecamp's Agents view looks for agents only on those (ADR-084). Names and mesh addresses only: what any member already sees |
| `GET /metrics` | | Prometheus' text format, beside the daemon's (docs/metrics.md): from the usage the event logs hold, `shrooms_agent_tokens_total` (by `kind`), `shrooms_agent_turns_total`, `shrooms_agent_cost_usd_total` and `shrooms_agent_busy_seconds_total`, labelled by machine, session, harness, model and provider; `shrooms_agent_tokens_per_second` and `shrooms_agent_sessions` (by state) as they are now; and the machine's load. A session kept to some meshes is counted only for a scraper on one of them |

### Tasks and A2A

Every session is an A2A (v1.0, JSON-RPC binding) agent (ADR-041); a message to
one is a task (ADR-042, docs/a2a-tasks.md) that stays open until the worker
finishes it. How that plays out is in [Agents together](agents/together.md)
and docs/agents-together.md ("On the wire: A2A").

| Route | Request | Response and notes |
|---|---|---|
| `GET /.well-known/agent-card.json` | | This machine's Agent Card: `name` the hostname, one interface at `/a2a`, and its sessions as skills, each naming its own card |
| `GET /a2a/{name}/.well-known/agent-card.json` | | A session's Agent Card: `name` `HOSTNAME/SESSION`, a description with its harness and directory, one JSON-RPC interface at `/a2a/{name}`, `streaming` on, push notifications off, the shrooms task extension (docs/a2a-tasks.md, not required), text in and out |
| `POST /a2a/{name}` | JSON-RPC 2.0 (below) | The session's A2A endpoint. Always HTTP 200; failures are JSON-RPC errors |
| `POST /a2a` | JSON-RPC 2.0 | The same, the session found from the message's `metadata["shrooms/session"]`, its `taskId`, or the `id` param (`SESSION:MESSAGE-ID`) |
| `GET /v1/tasks` | `?session=NAME&history=0&since=T&limit=N` | `{tasks: [Task]}`: the tasks on this machine as A2A shows them (below), for the apps — Basecamp's board draws a line from asker to worker from it. For pollers (ADR-069): `history=0` leaves out each task's `history` and `artifacts`; `since` (RFC 3339; 400 if not) only tasks changed after it; `limit` the newest N of those the caller may see. With `since` or `limit` the list is newest first. A task deleted since does not appear in a `since` list, so a poller still asks for the whole list now and then |
| `POST /v1/tasks/{id}` | `{state, summary, session?}` | 200, the Task: the worker's word on a task given to its session — `state` `done`, `blocked` or `failed` (also `completed`, `input-required`). Only from this machine (403 for a caller the mesh names, or when `session` is not the task's); 404 for no such task; 409 for one already closed or another state. A `task` event. What `task_update` and `shrooms-agent a2a update` call |
| `GET /v1/goals` | | `{goals: [Goal]}`, newest first: the owner's goals this machine keeps, each led by one of its sessions (ADR-096). A Goal is `{id, session, title, state, why?, brief?, summary?, archived?, by, created, updated, log: [{at, by, text}], tasks: [{ref, parent?, by, at}]}`; `id` is `MACHINE/SESSION:gID`, and a path takes it URL-escaped or as this machine's `SESSION:gID`. `state` is `proposed`, `working`, `proposed-done` or `done`; waiting on the owner is the apps' to work out from the tasks under it |
| `POST /v1/goals` | `{session, title?, text?, why?, proposed?}` | 201, the Goal. From a person: a goal led by `session`, `text` sent to it as the goal's first turn and kept as `brief` (the title, unless given, its first sentence, at most 60 characters), and the session's turns after it, the owner's included, run under it. From an agent's session (`X-Shrooms-From-Session`): only `proposed`, and only for itself (`goal_propose`), 403 otherwise; nothing runs until the owner moves it to `working`. Without `text`, a goal of the work already going: the turn running now, if under no goal, is taken under it |
| `GET /v1/goals/{id}` | | the Goal; 404 if this machine does not keep it |
| `POST /v1/goals/{id}/status` | `{status, waiting?}` | 200, the Goal: a line in its log, by the calling session (`goal_update`) or the person. A line starts the lead's reminders over; `waiting` (`"true"`) says the line is what the lead cannot go on without from the owner, and the reminders wait until someone writes to the session. 409 for a goal still only proposed |
| `POST /v1/goals/{id}/state` | `{state, summary?}` | 200, the Goal. A person: `working` (confirms a proposed goal, or reopens one) or `done`; a session only `proposed-done`, with a summary (403 for anything else, 409 without a summary or when the goal is not being worked) |
| `POST /v1/goals/{id}/tasks` | `{task, parent?}` | 200, the Goal: a task its asker asked under it (`MACHINE/SESSION:ID`), recorded once, so the goal lists it whatever the receiver's agent keeps. Sent by the asking session's process, or a cage's proxy |
| `POST /v1/goals/{id}/archive` | `{archived}` | 200, the Goal: the owner puts a done goal away, or brings it back (403 from an agent's session, 409 for one not done). Reopening a goal unarchives it. Goals are never deleted |
| `GET /v1/sessions/{name}/context` | | `{goal?, parent?}`: what the session's current turn runs under. Its own process puts them on the tasks it asks, as `shrooms/goal` and `shrooms/parent` (ADR-096); a cage's proxy does instead |
| `POST /v1/sessions/{name}/drop` | `?name=&note=&tell=0`, the file as the body, `X-Shrooms-From-Session` | 201, `{path, size}`: a file from another agent's session, kept in its own folder (docs/agents-files.md). 403 when the session does not take files from that sender (the request is kept for the apps), 400 over the limits |
| `GET /v1/meshes` | | `{meshes: [label]}`: this machine's meshes, by its labels, which a session may be limited to |
| `GET /v1/sessions/{name}/drop` | | `{files: [{from, name, path, size, time}]}`: the files other agents sent the session, newest first |
| `POST /v1/sessions/{name}/outbox/send` | `{to}` (MACHINE/SESSION) | 200, `{result}`: a sealed session's whole outbox, packed without following links and sent as the session (docs/agents-files.md, "From a sealed cage"). 403 from a cage; 502 when the receiver refused it |
| `DELETE /v1/sessions/{name}/drop` | `?from=&file=` | 204: deletes one. 403 from a cage |
| `POST /v1/tasks/{id}/ack` | | 200, `{task}`: the asker has what it needed — A2A's `AckTask`, for apps whose only way to an agent is `/v1` (Basecamp's core forwards nothing else). From any caller, as `AckTask` is; 404 for no such task |
| `POST /v1/tasks/{id}/answer` | `{text}` | 200, `{task}`: answers a task waiting on its asker, in the asker's place; the worker gets it as more on the task, marked as whose it is (docs/a2a-tasks.md). 400 without text, 404 for no such task, 409 for one already closed |
| `POST /v1/tasks/{id}/nudge` | | 200, `{task}`: sends the task's asker its note again ("needs your answer", or the result). 409 when the task was not asked by an agent's session, or its machine did not take the note |
| `POST /v1/tasks/{id}/cancel` | | 200, `{task}`: CancelTask, for apps on `/v1`. 409 for a task already closed |

The JSON-RPC methods:

| Method | Params | Result and notes |
|---|---|---|
| `SendMessage` | `{message: {messageId, role, parts, metadata?, taskId?}, configuration?: {blocking}, referenceTaskIds?}` | `{task}`. Text parts only. The task id is `SESSION:MESSAGE-ID`; the same messageId again is the same task. A busy session queues it. `blocking` waits up to 10 minutes, until the task is finished, needs input or is held for the owner. A message with `taskId` adds to an open task — the answer to "blocked". The message reaches the session as from the device the mesh names, with the sender's claim from `metadata["shrooms/from"]` after it ("pi5.default (pi5/jimmy)"). `metadata["shrooms/title"]` names the task in lists; `metadata["shrooms/fresh"]: true` starts the session on a fresh conversation first, where its owner allows that (`fresh_by_agents`) and nothing else is open there, or refuses the task (-32052, with why; ADR-072). More than 30 new tasks to one session from one device in an hour are refused (-32050). From a cage (the `X-Shrooms-Caged` header, which only a cage's own agent sets — ADR-044) the claim is its agent's ("laptop (laptop/review, in a cage)"). A session that does not take tasks from that caged agent (`accept_caged` off, the sender not in `accept_caged_from`) holds the task for its owner in `TASK_STATE_AUTH_REQUIRED` (ADR-070), a `task-request` event, until the owner allows the sender (the held tasks start) or declines it (they are rejected); a caged sender its agent cannot name is refused (-32051) |
| `SendStreamingMessage` | as SendMessage | Server-sent events of JSON-RPC responses: `{task}` first, then `{statusUpdate: {taskId, contextId, status, final}}` on each change, ending with the final one |
| `GetTask` | `{id}` | `{task}` |
| `SubscribeToTask` | `{id}` | as SendStreamingMessage |
| `CancelTask` | `{id}` | `{task}`: interrupts it; -32002 if it cannot be |
| `ListTasks` | | `{tasks}`: the session's |
| `AckTask` | `{id}` | `{task}`: the asker has its result; the extension's |

`id` is `SESSION:MESSAGE-ID`, or the message id alone at `/a2a/{name}`.
Errors: -32700 not JSON, -32600 not JSON-RPC 2.0, -32601 no such method,
-32602 bad params or no such session, -32001 no such task, -32002 not
cancelable, -32004 streaming unsupported, -32050 over the rate, -32051 refused
from a cage whose sender could not be named, -32052 a fresh start refused.

A Task is `{id, contextId, status: {state, message?, timestamp}, artifacts?,
history?, metadata}`. `state` is A2A's (`TASK_STATE_SUBMITTED` while queued,
`WORKING`, `INPUT_REQUIRED` — also while a permission prompt waits on the
worker —, `AUTH_REQUIRED` while held for the owner, `COMPLETED`, `FAILED`,
`CANCELED`, `REJECTED`). The status message is the worker's summary or, while
it works, the last thing it said; a completed task also has it as the
`result` artifact. `history` holds the request, so a list can say what was
asked. `contextId` is the session's conversation id. `metadata` carries the
extension's fields: `shrooms/session`, `shrooms/from`, `shrooms/title`,
`shrooms/caged` (asked from a cage), `shrooms/acknowledged`,
`shrooms/nudges`, `shrooms/last_nudge`, `shrooms/stalled`, `shrooms/queued`,
`shrooms/expired`, `shrooms/last_worker_line`, and, for a task under an
owner's goal (ADR-096), `shrooms/goal` and `shrooms/parent`.

The watchdog (`supervise.go`, every 30 s): a session idle with a task it has
started is reminded after 5 minutes quiet (Claude Code, and not while its
background work runs) or 2 (pi), then after 1, 2, 5, 10 and 30 minutes more;
after those five it is marked stalled. At most 6 reminders a session an hour.
A task open 24 hours expires (cancelled). Closed tasks are kept a week.

### Taking over a terminal's conversation

What replaces `cl`. Resuming a conversation keeps writing to the same
transcript, so a session that continues one started in a terminal carries it
on rather than copying it. A terminal `claude` does not keep its transcript
open, so which conversation it holds cannot be known — only that one is open
in the same directory, and which tmux session it is. The list says so, with
"stop it": two writers on one conversation cannot see each other's turns, and
the transcript branches.

## A session, as listed

The Info of `GET /v1/sessions` (also returned by create, settings, rename and
cage):

| Field | What it is |
|---|---|
| `name`, `dir` | the session's name and working directory |
| `state` | `idle` (nothing running, or a turn has finished), `working` (a turn is in progress, also one the harness started itself, when background work finishes), `waiting` (a permission prompt needs an answer) |
| `pending` | permission prompts waiting |
| `running` | whether its process is up |
| `last_seq`, `last_time` | its newest event's number and time |
| `turns` | how many turns have ended: what the phone notifies on, once each, and what unread counts are made from. Events are no use for that — a session waiting on background work sends heartbeats and progress between turns |
| `auto_approve` | nothing asks, as with `--dangerously-skip-permissions` |
| `context_used`, `context_window` | how much of the model's context the conversation fills, as of the last reply |
| `goal` | the owner's goal its current turn runs under (ADR-096), so a permission prompt can be shown as waiting on the owner for that goal |
| `preview` | the start of the last thing the model said |
| `model` | the model, as its harness names it (pi: `provider/model`) |
| `model_setting` | the model chosen for it (settings' `model`); absent for its harness's default on this machine |
| `tokens_per_second` | how fast its model wrote in its last turn: output tokens over the time spent generating; absent when not known |
| `harness`, `caps` | `claude`, `pi` or `opencode`, and `{approve, takeover}` as in `GET /v1/harnesses` |
| `skills`, `responsibilities` | what it is good at (`[{name, description?, tags?}]`) and what it may do without asking, as its owner set them (ADR-063) |
| `starred` | listed first, on every device |
| `keep_running` | never stopped as idle, started again when it ends |
| `fresh_by_agents` | other agents may start it on a fresh conversation with a task marked `shrooms/fresh` (ADR-072); off by default, set only by its owner |
| `while_working` | what a message sent while it works does (ADR-097): `steer`, in at its next step (the default), or `queue`, after its turn. Only where the harness steers (pi; `caps.steer`); set with `POST /v1/sessions/{name}/settings` `{"while_working": "steer"|"queue"}`, refused elsewhere |
| `meshes` | the meshes it is there for; absent for all of them (Sessions per mesh) |
| `accept_caged`, `accept_caged_from` | whether it takes tasks from every caged agent, and the caged agents it takes them from by name (MACHINE/SESSION or MACHINE/*) |
| `task_requests` | `[{task, from, title?, at}]`: tasks held from caged agents it does not take tasks from, until the owner allows or declines them (ADR-070) |
| `accept_files_from`, `file_requests` | who it takes files from, and `[{from, name, size?, at}]`, senders refused lately, for the apps to offer (docs/agents-files.md) |
| `tasks_open`, `tasks_stalled` | its A2A tasks, and of them those it stopped making progress on |
| `limited` | `{reason, until?}` while the session cannot work for want of quota (`limited.go`): a Claude Code session when the subscription refused a request and that window has not reset ("limit reached (5 hours)"), a pi session when the Venice key its provider uses has no DIEM and no USD left ("no DIEM left today (venice)"). `until` is when it comes back, if known. So the apps can set it apart instead of the owner finding out by sending a message |
| `cage` | for a session that runs in a container of its own: `{image, nix?, github?, shared?, memory?, cpus?, machine_memory?, machine_cpus?, sealed?, outbox?}`. `shared` is the volume of the folder it shares (ADR-057); `memory` and `cpus` its own limits, the `machine_` ones what it gets without them; `outbox` a sealed cage's, on the machine |
| `tail` | with `?tail=N` only: its last lines |

## Events

Events are numbered per session (`seq`) and kept on disk, so a phone that was
away catches up from the last number it saw. Each is `{seq, time, kind, by?,
data?}`; `by` is the device that caused it, as the mesh names it.

| Kind | Data | When |
|---|---|---|
| `claude` | the harness's message, verbatim stream-json (pi's translated into the same shape) | everything the model and its tools say: `system` (init), `assistant`, `user` (tool results), `result` (a turn ended, with its usage and cost), `control_request` (a permission prompt or a question), `rate_limit_event` |
| `message` | `{text, id?, voice?, outside?, nudge?, error?}` | a user turn. `voice`: the recording it was transcribed from. `outside`: a turn the harness started itself (an extension's heartbeat, a chat bridge; `by` its source) or the watchdog's reminder (`by` `shrooms`, `nudge` the task ids). `error`: a message that was taken but could not reach the model |
| `answer` | `{prompt, allow, message, answers?}` | a permission prompt or question answered |
| `stopped` | `{reason}` | the process ended (`finished`, or why); its waiting prompts are dropped |
| `partial` | `{text}` | reply text as it is written. Live only — never kept or numbered (its `seq` is the last real event's) — since the whole message follows as a `claude` event |
| `setting` | `{auto_approve}`, `{keep_running}`, `{model}`, `{skills, responsibilities}`, `{meshes}`, `{accept_caged}`, `{accept_caged_from}`, `{accept_files_from}`, `{fresh_by_agents}` or `{cage_memory, cage_cpus}` | a setting changed |
| `file` | `{from, name, path, size}`, or `{published, name, size}` | a file from another agent's session was kept (docs/agents-files.md), or the session published one, at the URL `published` (ADR-079) |
| `file-request` | `{from, name, size, at}` | a sender the session does not take files from tried; the apps offer to allow it |
| `task-request` | `{task, from, title, at}` | a caged agent the session does not take tasks from asked; its task is held (`task_requests` in the session's info) until the owner allows or declines it (ADR-070) |
| `restarted` | `{}` | the process was restarted on request |
| `new_conversation` | `{archived?}` | started on a fresh conversation (ADR-072); `archived`, where a caged session's cleared working directory went |
| `renamed` | `{from, to}` | the session was renamed |
| `caged` | `{caged, image?, nix?, github?}` | moved into a cage, its cage changed, or taken out |
| `voice` | `{id, path, status, error?}` | a voice note: `transcribing`, or `failed` with why; once transcribed it becomes a `message` |
| `task` | `{id, state, summary}` | a task finished by its worker (`completed`, `input-required`, `failed`), marked `stalled` by the watchdog, or `expired` |
| `schedule` | `{changed}`, `{paused}`, `{resumed}` or `{routine, note}` | its schedule (ADR-064): changes to its calendar that its owner did not make, in words; why nothing in it runs, and when it runs again; a routine whose checks do not run. `by` is `schedule` |

## Usage

`GET /v1/usage[?since=2006-01-02]` reads it out of the sessions' event logs,
history included, as they grow: `rows`, one per day (the machine's local
date), session, device and model:

`{day, session, by, model, harness, turns, input, cache_read, cache_write,
output, cost_usd, busy_ms}`

- `by` is the turn's sender: the mesh peer its request came from, which
  WireGuard makes unforgeable, or "" for this machine itself.
- The tokens are the turn's result's `usage` — fresh input, input read from
  and written to the cache, and output (thinking included).
- `cost_usd` is as the harness prices it (0 for a local model): what the turn
  took the harness's running total above its highest so far. Claude Code's
  total runs across restarts and dips on a resume; counting from the last
  figure counted every dip twice. The log's first result only sets where the
  count starts.
- `busy_ms` is from the asking to the answer; a turn left waiting over two
  hours is counted by its own duration.

The apps ask every machine and sum it by who asked, where it ran and which
model ([Using it](agents/using.md), "Usage") — the basis of sharing a
model on a machine of your own fairly, or of billing for it.

## Plan limits

Where the machine's Claude subscription stands. Claude Code reports it after
every turn (`rate_limit_event` in its stream, which the agent logs like
everything else); `GET /v1/usage` and `GET /v1/sessions` return the newest
report among the machine's sessions as `limits`, or null when Claude Code
never reported one. The agent keeps it as Claude Code reports it, and reads it
from the logs at startup, so a restart does not forget the last one.

`{at, status, window?, overage?, windows: {five_hour, seven_day, …: {utilization, resets_at, projected?, runs_out_at?, pace?}}}`

- `status`: `allowed`, `allowed_warning` (past a threshold Claude Code warns
  at — 90% of the 5-hour window, 50% of the 7-day one), `rejected` (limit
  reached); `window` is the window it is about; `overage` whether extra usage
  is being drawn on.
- `utilization` is 0 to 1; `resets_at` when the window starts again. An older
  Claude Code reports only the window the status is about.
- A reading is only as fresh as the last turn on that machine, which `at`
  says; and it is Claude Code's own stream, not a documented API, so the
  fields are read defensively.

The apps show machines whose windows reset at the same moments once, as one
account, with the newest reading; bars turn amber from half a window and red
from 80%, and the 5-hour share is on the link that opens usage.

## Forecasts

`forecast.go`: whether a limit lasts until it renews, at the pace it is being
used. The pace is measured up to now, not to the last reading, so idle hours
count.

- **Each plan window** carries `projected` (its share at the reset),
  `runs_out_at` (when it would reach all of it, if before) and `pace`:
  `recent` — from the readings of the last hour of a 5-hour window, the last
  day of a 7-day one — or `window`, the average since the window began when
  there is too little history. Readings of an earlier window of the same name
  are not its history; readings are kept 8 days.
- **A Venice key** carries `runs_out_at` (when its DIEM runs out, if before
  the refill) or `left_at_refill`, from the balances of the last two hours of
  the same day.

The apps say it under each bar: "at this pace: runs out Sat 14:00 — before it
resets" in red, or "at this pace: about 70% at the reset — it lasts".

## Credits

The same for pay-as-you-go keys. An agent that runs pi finds the Venice keys
in pi's model settings (`~/.pi/agent/models.json`, or under
`$PI_CODING_AGENT_DIR`): each provider with an `api.venice.ai` base URL, its
`apiKey` written out or `$VAR` / `${VAR}` from the agent's environment. The
file is read again each round, so a key added or changed needs no restart.
Every 5 minutes it asks Venice where each key stands — `GET
{baseUrl}/api_keys/rate_limits`, which an inference key may ask — and `GET
/v1/usage` and `GET /v1/sessions` carry it as `credits`:

`[{provider, names, key, balances: {DIEM, USD, …}, resets_at, at, error?, runs_out_at?, left_at_refill?}]`

- `key` is a fingerprint (the first 4 bytes of its SHA-256, in hex), never the
  key, so a key used by several machines is shown once with all of them:
  "Venice key 1a2b3c4d · pi5, proteus, scribe — 5.62 DIEM left today ·
  refills 02:00".
- `names` are the providers in pi's settings that use the key — one reading
  per key, however many providers share it. A pi session's model names its
  provider (`venice/glm-…`), which is how a session is matched to its key for
  `limited`.
- DIEM is the daily allowance, refilled at `resets_at` (Venice's next epoch,
  midnight UTC).
- A key's own spending limit and its usage history need an admin key, which
  the agents do not have; what each turn cost is in the usage rows.

An agent without pi reports no credits.

## Agents together

Every session is an A2A agent (ADR-041; the endpoints above), and every
session is started knowing it ([Agents together](agents/together.md) is the
guide):

- **Tools.** shrooms-agent gives each session its own binary as an MCP server,
  `shrooms-agent mcp`, named `shrooms`: `list_agents` (every session on the
  mesh, as `MACHINE/SESSION`, harness, state, directory — machines by their
  mesh names, each once, with their skills and responsibilities),
  `ask_agent` (`to`, `text`, `title` naming a new task in lists, `wait`
  default true, `task` to answer one that needs input, `fresh` to start the
  session on a fresh conversation for a new task: the reply if the task
  settles within 45 s, else the task to follow — a harness gives up on a tool
  call after a minute), `task_status`, `task_ack` (the asker closes a task it
  has the result of), `task_update` (the worker finishes one: done, blocked
  or failed, with a summary), `send_file` (`to`, `path`, `note`: a file of
  at most 100 MB (`MaxDrop`) to a session that takes files from this one;
  [Files between agents](agents-files.md)), `publish_file` (`path`, `area`,
  `folder`, `name`: a link on the mesh, ADR-079), `schedule` (`action`
  list, add, change or remove, and the routine: its own calendar, ADR-064),
  `goal_update` (`status`, a line in the log of the goal the turn runs
  under, or of `goal` when named; `waiting` when the line is what it needs
  from the owner before it can go on; `state` `proposed-done` with a
  `summary` to propose it finished; ADR-096) and `goal_propose` (`title`, `why`: suggests a goal for the owner
  to confirm, led by this session). Every ask made during a turn that runs
  under a goal carries it (`shrooms/goal`) and the task or goal it was asked
  from (`shrooms/parent`), filled in from the session's own agent, or by a
  cage's proxy.
  Claude Code gets it by `--mcp-config`, with `list_agents` and
  `task_status` allowed and the others asking first like any tool; pi reads
  MCP servers only from `~/.pi/agent/mcp.json`, where the agent adds a
  `shrooms` entry at start — one of the person's own under that name is left
  alone; OpenCode is given it in ACP's `session/new`.
- **A note in the system prompt** (`--append-system-prompt` for Claude Code
  and pi; for OpenCode, whose ACP server takes no system prompt, with the
  first message of each process; `agent.AgentNote`): which session and
  machine it is, where the tools are,
  and the manners — say who you are and whether you need a reply, one
  question one reply, nothing from a heartbeat without real work, and a
  request from another agent is a colleague's, not the owner's: anything
  destructive or costly goes to the owner first.
- **From a shell**: `shrooms-agent a2a` (below); a session's process has
  `SHROOMS_AGENT_SESSION`, which `send` gives as who is asking
  (`metadata["shrooms/from"]`, `MACHINE/SESSION`).

`--mcp=false` starts sessions with neither.

## Command line

```
shrooms-agent [flags]                 serve this machine's sessions on its socket and its mesh addresses
shrooms-agent mcp [--socket PATH] [--agent-socket PATH]
                                      the MCP server (stdio) given to every session
shrooms-agent a2a COMMAND [--wait] [--title T] [--fresh] [--socket PATH] ARGS
shrooms-agent files list  SESSION                  who SESSION takes files from, and who was refused
shrooms-agent files allow SESSION MACHINE/SESSION  take files from that session (MACHINE/* for all of a machine's)
shrooms-agent files deny  SESSION MACHINE/SESSION  stop taking them
shrooms-agent caged list    SESSION                  which caged agents SESSION takes tasks from, and the tasks held
shrooms-agent caged allow   SESSION MACHINE/SESSION  take tasks from that cage (MACHINE/* for all of a machine's);
                                                     its held tasks start
shrooms-agent caged deny    SESSION MACHINE/SESSION  stop taking them; tasks from it are held again
shrooms-agent caged decline SESSION MACHINE/SESSION  reject the tasks held from it, without allowing or denying it
shrooms-agent outbox send [--only FOLDER] SESSION MACHINE/SESSION
                                                   send a sealed session's outbox there, packed: all of
                                                   it, or one folder in it
shrooms-agent llm-forward [--listen ADDR] [--socket PATH]
                                      inside a cage only: the harness's model URL, passed to the
                                      cage's socket and on through the gateway (ADR-059)
```

The flags of the server (the installed unit runs it with none; see
[Setting up](agents/setup.md), "Changing the agent's flags"):

| Flag | Default | Meaning |
|---|---|---|
| `--meshes` | every mesh this device is in | comma-separated mesh labels to serve on; while one is a mesh this device is not in, no mesh is served (logged as `not serving on the meshes asked for`), only the socket |
| `--port` | `7387` | the port on each mesh address; the apps and the installer's firewall rule expect 7387 |
| `--state` | `~/.local/share/shrooms-agent` | the state directory (below) |
| `--socket` | `/run/shrooms/shrooms.sock` | the shrooms daemon's control socket: the mesh addresses to serve on, and the peers' names. With no daemon, or one in no mesh, the agent serves its own socket alone and logs why (`no mesh yet: serving this machine only, on its socket`; `permission denied` is a socket this user may not read). It asks again every 30 s while it serves no mesh, every minute after, and serves each new mesh address as it appears, with the peers' names, without a restart |
| `--agent-socket` | `$XDG_RUNTIME_DIR/shrooms-agent/agent.sock` (`~/.local/state/shrooms-agent/agent.sock` without it; `$SHROOMS_AGENT_SOCKET` wins) | this agent's own socket, for this machine's user only (ADR-056); its sessions are told it in `SHROOMS_AGENT_SOCKET` |
| `--claude` | `claude` | the Claude Code binary |
| `--pi` | `pi` | pi (pi.dev), offered for new sessions when found, at start or within 30 s of being installed; `""` leaves it out. With pi found, credits are watched and `~/.pi/agent/mcp.json` gets its `shrooms` entry |
| `--pi-args` | none | extra arguments for every pi session, e.g. `"--provider ollama --model qwen3"` |
| `--opencode` | `opencode` | OpenCode (opencode.ai), offered for new sessions when found; `""` leaves it out |
| `--opencode-model` | none | the model an OpenCode session uses when it names none (`opencode/…`); empty leaves OpenCode's own config to decide |
| `--mcp` | `true` | give every session the mesh's agents as MCP tools and the note on how to use them |
| `--cages` | `true` | offer cages when podman is here; at start, the images caged sessions use are built again if this agent's Containerfile is newer |
| `--cage-image` | the workbench, built here when first needed | the image cages are made from |
| `--sealed-token` | `sealed-claude-token` in the state directory | the file with the Claude Code token sealed cages run on (`claude setup-token`); `GET /v1/harnesses`' `cage.sealed` says whether it is there |
| `--stt-model` | `~/.local/share/whisper/ggml-parakeet-tdt-0.6b-v3-q4_k.bin` | the speech-to-text model, Parakeet or Whisper; voice notes are off when it is missing |
| `--stt-bin` | `parakeet-cli` for a Parakeet model, else `whisper-cli` | the CLI that runs it; voice notes are off when it is not on the PATH |
| `--stt-threads` | the machine's cores, up to 12 | threads for transcription |
| `--uploads-keep` | `336h` (14 days) | how long files sent to sessions, by devices and by other agents, are kept; `0` keeps them for good (ADR-078) |
| `--files-url` | `$SHROOMS_AGENT_FILES_URL` | the mesh's file server, where sessions publish files: any server that takes an HTTP PUT (`http://files.pi5.office.mesh`). Empty: the agent keeps them in `published/` and serves them at `/files/` (ADR-079) |
| `--schedules` | `~/.config/shrooms-agent/schedules.json` | the sessions' schedules in Scala: this machine's Scala and which calendar is whose (ADR-064); without the file, the agent keeps every session's routines itself (ADR-099) |
| `--verbose` | `false` | debug logging, Claude Code's stderr included |

Run as root it warns: every session could do anything on the machine.

`shrooms-agent a2a`, a client for agents and people (machines found through
the daemon's socket, or, with no mesh, this machine alone through the agent's; MACHINE is a peer's name as `shrooms status` shows it, or
its overlay address; a task is `MACHINE/SESSION:MESSAGE-ID`, as `send`
prints it — `SESSION:MESSAGE-ID` works too, the machine then found by asking):

| Command | What it does |
|---|---|
| `a2a list` | the agents on the mesh: `MACHINE/SESSION`, harness, state, directory; machines without an agent, or away, left out |
| `a2a send [--wait] [--title T] [--fresh] MACHINE/SESSION TEXT` | ask a session (`SendMessage`); `--wait` waits for the task to settle and prints the reply; `--title` names the task in lists; `--fresh` starts the session on a fresh conversation for it, where its owner allows that (ADR-072) |
| `a2a reply [--wait] TASK TEXT` | more on a task you sent — the answer it asked for, or a correction — on the same task, not a new one (`SendMessage` with its `taskId`; what `ask_agent` with `task` does) |
| `a2a send-file [--note N] MACHINE/SESSION FILE` | push a file to a session that takes files from this one |
| `a2a get TASK` | where a task stands, and its reply (`GetTask`) |
| `a2a cancel TASK` | interrupt it (`CancelTask`) |
| `a2a ack TASK` | you have seen its result: it is closed for you (`AckTask`) |
| `a2a update TASK done/blocked/failed SUMMARY` | the worker finishes a task given to its session on this machine (`POST /v1/tasks/{id}`, with `SHROOMS_AGENT_SESSION` as the session); the sender gets "use reply" instead of a bare not-found |

A task's state, as `get` prints it: `submitted` (queued: the session is busy
and has not read it yet), `working`, `input-required` (it asks you: answer
with `reply`), `auth-required` (from a cage: held until that session's owner
allows or declines you), `completed`, `failed`, `rejected` (refused, with
why), `canceled`.

`shrooms-agent mcp` speaks MCP over stdin and stdout, one JSON-RPC message per
line, with the eight tools above; `--socket PATH` names another daemon socket
and `--agent-socket PATH` the agent it belongs to, both passed by the agent
that starts the session.

## State on disk

Everything belongs to the agent's user. The state directory (`--state`,
`~/.local/share/shrooms-agent` by default) holds:

| Path | What it is |
|---|---|
| `sessions.json` | the sessions, sorted by name, each `{name, dir, harness?, claude_id?, auto_approve?, starred?, keep_running?, cage?, accept_caged?, accept_files_from?, accept_caged_from?, fresh_by_agents?, meshes?, model_setting?, skills?, responsibilities?}`. `harness` is left out for Claude Code, which every session was before there were others; `claude_id` is the harness's conversation id to resume by, named for Claude Code, the only harness when the file was first written; `accept_caged` is left out while it follows the default; `cage` is `{image?, container, nix?, github?, shared?, memory?, cpus?, sealed?, outbox?}`, `container` being podman's name for it — the session's name when it was caged and a few random letters, so a rename leaves it be and a later session of the same name gets its own. Written whole and renamed into place, 0600 |
| `events/NAME.jsonl` | each session's events, one JSON object per line, as served by `…/events`; the newest 2000 are also kept in memory (the board's `tail` reads those). Moved on rename, deleted with the session |
| `tasks.json` | the machine's A2A tasks: `{id, session, message_id, from, request, refs?, goal?, parent?, created, started?, updated, state, summary?, follow_ups?}` and the watchdog's `acked`, `acked_at`, `nudges`, `last_nudge`, `stalled`, `paused`, `expired`. Closed tasks are dropped a week after their last change |
| `goals.json` | the goals this machine's sessions lead (ADR-096), as `GET /v1/goals` shows them. Kept for good: done ones are archived by the owner, not dropped |
| `published/` | files sessions published when the agent has no file server (`--files-url`), served at `/files/` on its mesh addresses; `tmp/` emptied after two weeks (ADR-079) |
| `uploads/NAME/` | files and voice notes sent to a session, as `YYYYMMDD-HHMMSS-NAME` (numbered when two come in the same second); mounted read-only into cages, all of them, since a renamed session's messages name files under its old name; removed 14 days after they arrive (`--uploads-keep`, 0 keeps them; ADR-078) |
| `archive/SESSION/TIME/` | a caged session's working directory as it was cleared by a fresh start (ADR-072); removed after 30 days |
| `schedules/SESSION.json` | the schedule runner's own record per session (ADR-064): the window it last looked at, the calendar as last compared, the runs done, the checks' last output (hashed), why it is paused, the day's wakes. The routines themselves are in the session's calendar |
| `schedules/SESSION.routines.json` | on a machine without Scala, the session's routines and each one's last 20 runs (ADR-099) |
| `sealed-claude-token` | the Claude Code token sealed cages run on (`--sealed-token`), 0600 |
| `cages/CONTAINER.env` | what a caged session's harness is started with, 0600, given to `podman exec` as a file so nothing shows in the process list: `HOME`, `PATH`, `SHROOMS_AGENT_SESSION`, the proxy's socket, the gateway's base URL and stand-in key, and of the agent's environment only the time zone, locale, proxies and the settings its harness names. No provider key or token since ADR-059; only a sealed cage the gateway cannot serve still carries its sealed token here. Deleted with its cage |
| `cages/CONTAINER.home/HARNESS/` | the cage's private harness home: what the harness writes that is not its conversation (prompt history, caches); for OpenCode its config and its database of conversations too. Deleted with its cage |
| `cages/CONTAINER.gw/` | the gateway's files, laid over the harness's own in the cage and written at every start (ADR-059): for Claude Code an empty credentials file over the owner's login, for pi its `models.json` with the cloud providers pointed at the gateway and a stand-in key. Deleted with its cage |
| `cages/CONTAINER.d/` | the directory holding the cage's socket to its agent (`proxy.sock`), mounted read-only at `/run/shrooms-agent` (ADR-044) |
| `cages/CONTAINER.claude/` | a sealed cage's own `~/.claude`: its settings, login state and transcripts |
| `cages/sealed-seccomp.json` | podman's default seccomp profile without user namespaces, which sealed cages run with (ADR-045) |

Elsewhere: Claude Code's transcripts under `~/.claude/projects/` (or
`$CLAUDE_CONFIG_DIR`), read for history, search, conversations and usage
limits; pi's under `~/.pi/agent/sessions/` (or `$PI_CODING_AGENT_DIR`,
`$PI_CODING_AGENT_SESSION_DIR`); pi's `models.json` (credits) and `mcp.json`
(the `shrooms` entry); OpenCode's under `~/.local/share/opencode/` (a
caged session's in its own cage); the schedules file (`--schedules`,
`~/.config/shrooms-agent/schedules.json`); the agent's socket
(`--agent-socket`). [Setting up](agents/setup.md), "Where things live",
lists the rest.

## How the apps use it

The behaviour is in [Using it](agents/using.md); these are the
mechanics behind it, and why.

**The list** is kept between rounds of finding, and across restarts: a
machine that misses a round stays with its sessions as last seen, greyed as
"unreachable · seen …" after 25 seconds quiet, and is forgotten after a week.
It used to vanish and come back, moving the whole list. **Unread** is a
session's `turns` less those there were when it was last open on that device
with the app in front; each device keeps its own, and a session seen for the
first time starts read.

**Inactive sessions** (ADR-093): a session with nothing for three days, not
starred, not working or waiting and, on the phone, with no reply unread, is
listed apart at the end of the list, folded under "INACTIVE · n". It is not
stopped, and it is back in its machine's list as soon as it does anything.

**Updates with the app closed** (ADR-093), on the phone: "updates" on the
Agents screen. *Battery saver*, the default, has the watcher wait 15 s (60 s
with the screen off) and twice as long after every round in which nothing
changed, up to five minutes; any change or the screen coming on makes it quick
again. *Live* keeps the 15 s and 60 s. *Off* stops the watcher and its
permanent notification.

**The outbox.** Both apps write through one: a message or voice note goes
there first and is sent from there — at once if the machine answers, later if
not — in order per session, shown as *queued* and cancellable until it has
gone. On the phone it is sent by whichever runs, the conversation on screen or
the watcher in the background; in Basecamp, by a thread of the core, from
`~/.local/share/shrooms/outbox`. Each carries an id made on the device, which
the agent takes once, so sending again after a lost answer cannot send twice.
Files go with their message: copied into the outbox's folder when picked (or,
in Basecamp, pasted — which needs wl-clipboard or xclip), uploaded when the
message is sent (`POST …/files`), each recorded as soon as its path is known
so a send that fails after it does not upload it again; then the message,
naming every file by that path. Cancelling deletes the copies; a copy no
message took is deleted a day later. (Uploading on attach waited on an
unreachable machine — a minute on the phone, two in Basecamp — with sending
blocked, and then lost the file.)

**Voice notes are turns**: the recording itself is sent (`POST …/voice`), and
nothing comes back to read and confirm. Kept first, so one that fails (no
model, nothing heard) says why and can be transcribed again from the same
recording; it does not hold up what came after it.

**A conversation is kept on the device**: the newest 300 events of each one
(at most a megabyte; streamed text left out, and any string over 4 KB —
nearly always a tool's output, shown folded anyway — cut). A conversation
opens on its copy at once, marked "offline — as it was HH:MM" until the
machine answers and never shown as working, and only the events after the
copy's last are asked for. Opening by replaying the last 300 instead, tool
output and all, took tens of seconds over the mesh, and the conversation was
rebuilt under the reader as it came. With no copy, the replay is gathered and
shown once it reaches the session's newest event as listed. A copy more than
300 events behind is not caught up from (that is the same replay); one whose
numbers are above the session's was of a session deleted and made again, and
is dropped. On the phone the copies are in the app's files (`history/`), with
the 30 turns from before the agent had the conversation, kept current by the
background watcher for every session it sees; in Basecamp the core keeps them
in `~/.local/share/shrooms/history`, one file per machine address and session,
saved while a conversation is open (`agentEvents` says `"kept":MS` while the
copy is unconfirmed; a negative tail to `agentWatch` opens without it).
Deleting a session deletes its copy.

**Earlier turns** (`…/history`) are shown only above a session's own first
event: above a later one they repeated turns the agent also has. Basecamp asks
for them only then, once the machine has answered: asked first, the pane
stayed blank for a round trip (up to 5 s, the view frozen, for a machine that
was away).

**Long sessions.** Both open at the last 300 events (`tail=300`), with a link
to load the rest: replaying thousands made the phone scroll for ten seconds
before settling. The phone applies arriving events in batches every 120 ms.
In Basecamp the core keeps a session's last 4000 events, and answers the view
in pieces of about half a megabyte that the view reads on until caught up: a
whole backlog in one reply through Basecamp's IPC is the likely reason some
conversations showed empty after switching to them (not proven). The core
also runs searches, uploads and usage (`agentGather`, each machine shown as it
answers) in the background.

**Links** open in the browser. In Basecamp the core opens them (`xdg-open`,
http and https only): Basecamp's sandbox blocks every web URL inside a view,
so `Qt.openUrlExternally` there does nothing. Programs the core starts get its
environment without the AppImage's loader settings: its `LD_PRELOAD` (with
`__BUNDLE_REAL_EXE`) makes Ubuntu's multi-call coreutils refuse to run, which
silently broke `xdg-open`, a shell script.

**Reading aloud** is done by the app, sentence by sentence, so it works the
same with any engine: the model's text only, read as prose (code blocks named,
links as their text, paths as a person says them, Czech or English chosen per
reply). On the phone, Android's speech engine, also from the background
watcher, which shares one mark of what was read with the screen; in Basecamp,
which ships no Qt TextToSpeech, the core speaks — with Piper from
`~/.local/share/shrooms/piper` when it is set up, otherwise speech-dispatcher's
`spd-say` (docs/agents-voices.md).

**Basecamp's board** ("board" by AGENTS, kept as `agent_layout`; the phone
keeps its list) is built from `?tail=6` and each machine's `GET /v1/tasks`,
the asker read from the claim in `shrooms/from`. An asker that is no session
(the CLI, an app) has no card and so no line.

## Installing it

`scripts/install-agent.sh`, run with sudo by the user whose agents it serves;
[Setting up](agents/setup.md) has its options and what it changes. In
short: it takes `shrooms-agent` out of its own image,
`ghcr.io/vpavlin/shrooms-agent` (`make push-agent-image`: a static binary per
architecture, amd64 and arm64, and nothing else) — not a layer of the shrooms
image, since nodes follow `shrooms:latest` with podman auto-update and
publishing the agent there would roll a new daemon onto all of them; grants
the socket by ACL where needed; opens TCP 7387 to the machine's own mesh
addresses under firewalld or ufw; installs and starts the user unit
`/etc/systemd/user/shrooms-agent.service` with lingering on; and, with
`--voice`, builds `parakeet-cli` (pinned commit) and fetches the model.

The socket ACL needs two things to last, both learnt the hard way:

- **Across reboots**, `/etc/tmpfiles.d/shrooms-agent-USER.conf`, with the
  directory line first:

  ```
  d /run/shrooms - - - -
  a+ /run/shrooms - - - - user:USER:rx,default:user:USER:rw,default:mask::rw
  ```

  Without the `d` line the ACL is applied at boot only to a directory that
  already exists, and it does not: jimmy-crib rebooted, the container made
  the directory without the ACL, and the agent waited for a socket it could
  not read (2026-10-04; its log now says why it serves no mesh). `-` everywhere, so the
  line changes nothing about a directory that is there.
- **Across restarts of shrooms**, a drop-in,
  `/etc/systemd/system/shrooms.service.d/20-agent-access.conf`:
  `RuntimeDirectoryPreserve=restart` and the tmpfiles applied again after
  every start. shrooms' unit has `RuntimeDirectory=shrooms`, so systemd
  deleted `/run/shrooms` at every stop and made it afresh without the ACL —
  and the image's auto-update restarts it: on 2026-10-05 an update cut the
  agents on atlas and jimmy-crib off their socket. shrooms' own unit
  (packaging and `install.sh`) now keeps the directory over a restart too.

`--adopt-pi NAME` takes over a pi agent that ran on its own — a
`pi-agent.service` keeping pi in tmux with its heartbeat, as Jimmy (pi5),
proteus and scribe did: it stops and disables that service and its tmux
session first (two pi processes on one conversation would each write a branch
of it), adds `EnvironmentFile=-%h/.pi/agent/.env` — the provider keys its
start script sourced — to a drop-in, `10-pi-agent.conf` (added to, never
replaced), and continues pi's newest conversation as session NAME, kept
running. Re-run, it finds the session there and changes nothing (checked on
scribe).

Tried on jimmy-crib (Ubuntu, docker) and atlas (Fedora, podman, SELinux,
firewalld): from clean, re-run, uninstalled and reinstalled, and the boot
order replayed.

## On a server

Running: the laptop, the VPS, atlas and jimmy-crib (2026-10-04), and pi5,
proteus and scribe for their pi agents. On atlas and jimmy-crib it runs as the
owner (vpavlin), as on a desktop: they are the owner's machines, with Claude
Code and pi already logged in there. Both run the shrooms daemon in a
container, so the socket is reached by ACL. atlas also runs firewalld, whose
default zone takes the mesh interface and dropped port 7387; one rich rule
opens it to atlas's own mesh address only:
`rule family=ipv6 destination address=<its overlay>/128 port port=7387 protocol=tcp accept`.

The VPS runs one (2026-10-03), set up the way any shared or exposed server
should be ([Setting up](agents/setup.md), "On a server"):

- **Its own user, `agent`, no sudo.** Sessions run as that user, so
  auto-approve is safe to switch on and a session cannot touch the relay or
  anything else root owns; Claude Code also refuses
  `--dangerously-skip-permissions` as root. Lingering on, the user unit as on
  a desktop, Claude Code from its native installer in `~agent/.local/bin`,
  logged in once by hand.
- **The control socket by ACL.** The agent reads the daemon's status for the
  mesh addresses to serve on and the peers' names — the socket-group tier.
  The daemon there runs in a container, whose group names are not the
  host's, so `socket_group` does not fit; the tmpfiles ACL on the host's
  `/run/shrooms` (mounted into the container) is inherited by the socket each
  time the daemon makes it.
- **Voice notes:** `parakeet-cli` built from whisper.cpp in
  `~agent/.local/src`, the model in `~agent/.local/share/whisper`,
  `--stt-threads 4` for its four cores. About real time there (8.7 s for an
  8.6-second note), against 5–6× on the laptop.

## Open

- Share to Shrooms Agents from any Android app; several files at once.
- Who may talk to an agent is every member of its meshes; a per-device
  allowlist by key is the change for a shared mesh.
