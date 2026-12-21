# 094. Agents started from Basecamp, on models through AI Gateway

**Status:** proposed 2026-12-15 by the owner: "can you do what we talked about:
making Shrooms Agents use it and start an agent through Basecamp directly",
once AI Gateway's next version is out (atlas/whisperbox is building it).
Steps 2a and 2b built 2026-12-15 and run end to end the night of 15-16
December, in a Basecamp 0.4.2 of its own (Xvfb), with AI Gateway core 0.2.13:
the Agents view's model dialog asked AI Gateway for this app's endpoint, AI
Gateway's banner asked the person to allow `shrooms_agents_core`, and once
allowed the agent held its token; a caged pi session on
`basecamp/custom/ThinkingCap-Qwen4-35B-A3B-GGUF-Q4_K_M` (k11's, through a
custom connector) ran `uname -a; date` into a file, read it back and
answered: 3 model calls, 7,681 tokens in and 233 out, 21 s in all, 6.7 s to
the first token. AI Gateway counted the 3 requests against the app.

How it is built: the core calls `ai_gateway_core.localEndpoint(reason)` by
name (`modules().dynamic`), with AI Gateway an *optional* dependency.
Basecamp 0.4's access policy refuses a call to a module a core does not
declare, and the builder takes an optional dependency only with its
contract, from a flake input of the module's name (pinned to AI Gateway
0.2.13). So both Agents packages moved to logos-module-builder 0.4.0
(`c1572d8`), AI Gateway's own: the one before (`9d3b7cc`) has no
`dynamic()`. That builder also wants a 256x256 icon.

Step 3 built 2026-12-16 and run as a fresh machine would: a Basecamp 0.4.2
with only AI Gateway and the two Agents packages, its own empty home (no
agent, no pi, no podman images), a PATH of /usr/local/bin:/usr/bin:/bin. Opening
Shrooms Agents wrote the agent out and started it; it offered pi as caged
only; "+ session" made the cage and built the workbench image (under two
minutes); connect, allow, connect; and a caged pi turn with two tool calls on
k11's Qwen4 through AI Gateway took 16 s. Closing Basecamp ended the agent.

- **The agent travels in the core** as a static Go binary, built in
  `basecamp-agents/agentbin` and linked as data in a static library (the
  builder links an external library per architecture; a file staged by a
  hook cannot name a per-system output). Not compiled into the core: a cage
  reaches its model by running the agent's own binary (`llm-forward`), so
  there has to be one.
- **The core writes it to `~/.local/share/shrooms-agents/bin/shrooms-agent`**,
  replaced in place when its content changes, and starts it when nothing
  answers on the user's agent socket; an installed agent is used as it is. A
  name per content broke every cage at the first update: a cage mounts the
  binary by its path.
- **It runs as the core's child** with `PR_SET_PDEATHSIG`, from the watching
  thread, which lives as long as the core: it ends with Basecamp, and a dead
  one is started again within 15 s. Its log is `agent.log` beside it.
- **pi not installed is offered caged only** (`caged_only` in
  `GET /v1/harnesses`): the cage image has its own. "+ session" ticks and
  locks the cage for it; an uncaged session of it is refused.
- Found by running it: `nft` is looked for in /usr/sbin and /sbin too (a
  minimal PATH has no sbin, and the first cage would not start); a cage left
  half-stopped by an agent that ended mid-stop is stopped properly and
  started again; and `$SHROOMS_SOCKET` names the daemon's socket, as
  `$SHROOMS_AGENT_SOCKET` names the agent's, for an agent started without
  arguments.
- **The cage image's build is shown** on the open caged session while it runs:
  the step podman is on and the time it has taken (`building_since`,
  `build_step` in `GET /v1/harnesses`). The first cage on a machine waits
  minutes for about 850 MB, most of it downloaded, and the session looked
  merely asleep meanwhile.
- **AI Gateway's app is not installed with Agents**, only its core (the
  optional dependency). Basecamp refuses an app's calls to its package manager
  and tells no app what else is installed, so the model dialog offers "open
  AI Gateway" (`basecamp.apps.launch`) and "install it" (`apps.install`, which
  shows it in Basecamp's App Manager for the person to install), and opens AI
  Gateway itself when it asks for approval. Found on the owner's new laptop,
  2026-12-16, where it otherwise worked end to end on Venice's Qwen4.
- Not yet: Claude Code is offered where it is not installed, and fails; the
  core is built for linux-amd64 only so far (the agent builds for arm64 too);
  macOS has no PR_SET_PDEATHSIG.

## Context

AI Gateway (github.com/vpavlin/ai-gateway-basecamp, atlas/whisperbox) is
Basecamp's way to models: connectors for local runtimes, keyed providers,
Private AI (an attested TEE, end to end encrypted, over Tor) and Routstr,
paid from the Cashu wallet with grants the user approves. Shrooms Agents
already answers Basecamp's AI intents beside it (ADR-084), but its agents
get their models elsewhere, and running one needs the agent installed on
the machine.

The owner's aim is a person who installs only Basecamp, sets up AI Gateway
and its wallet, then opens Shrooms Agents and starts a session that runs an
agent, caged, on the models AI Gateway routes to, with nothing else to
install. Agents' view already does the chat a gateway alone lacks (streaming,
tools, files, sessions), so no second chat gets built.

What exists for it (2026-12-15):
- AI Gateway serves an OpenAI-compatible endpoint, off by default, on
  127.0.0.1:11500 with a bearer token: `/v1/models` and
  `/v1/chat/completions`, streamed. No Anthropic API, so Claude Code cannot
  use it; pi and OpenCode can.
- Cages already get their models through the agent and hold no keys
  (ADR-059): the agent forwards `/llm/<upstream>/` and adds the credentials.
- The agent runs alone, without Shrooms or a mesh (ADR-056).

What does not:
- A request with tools is answered whole even when it asks to stream, and
  harnesses send tools and stream on every step.
- Private AI and Routstr refuse tools: the tool definitions would travel
  unencrypted on Private AI, and Routstr's are not built.
- A cage is rootless podman and an 848 MB image built on the machine. Neither
  podman nor the image comes with a desktop as installed.

## Decision (proposed)

1. **AI Gateway is one more upstream of the agent (ADR-059).** It is named
   `basecamp`, and its base URL and token are those of the local endpoint.
   `shrooms_agents_core` fetches them from `ai_gateway_core` by callModule
   and hands them to the agent, so the user never copies the token. The
   token stays with the agent, as every upstream's key does.
2. **A session in Basecamp can choose it.** "+ session" offers models from
   AI Gateway's `/v1/models` that do tool calling (the gateway says which,
   per model). The harness is pi, or OpenCode, which speak the OpenAI API.
   Their privacy is reported as the gateway reports the route's (ADR-084's
   honesty rule).
3. **The cage reaches nothing but the gateway**: no internet and no files of
   the machine. Nothing leaves the machine except through the route the
   person chose, and the gateway does not route below the privacy floor
   asked. Web search is there only where the route provides it.
4. **Started from Basecamp.** The agent binary ships inside the Agents
   package, and Basecamp starts it when the module loads (it runs alone on
   its socket, ADR-056). Its sessions then live while Basecamp runs. Running
   it as a service of its own stays the step up, as Shrooms is.
5. **The cage without podman** is a later step, built only if steps 1–3
   prove worth it: bubblewrap and Landlock on Linux, with the harness as a
   single downloaded binary. Until then a machine without podman gets no
   cage, and is told so.

## Order

1. AI Gateway's next version (atlas/whisperbox): tool calls answered as a
   stream when one is asked for; tools on Private AI (encrypted) and on
   Routstr; and the endpoint's address and token readable by another core.
2. The `basecamp` upstream and the session choice (1–3), measured on the
   owner's laptop with podman: calls, tokens, time and cost of a real agent
   turn on each route. That decides whether the private routes are usable
   for agents at all.
3. The agent inside the package (4).
4. The podman-free cage (5).

## Consequences

- One chat for agents in Basecamp, the existing one; no second one.
- An agent turn is many model calls with a growing context. On Private AI
  each call takes 5–17 s, and the weekly grants (1000 credit, 1000 sat) last
  tens of turns, not hundreds. Spend has to be visible per session before
  this is offered to anyone but the owner.
- The models behind the private routes decide whether an agent is good
  enough there. That is measured in step 2, not assumed.
