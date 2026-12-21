# 095. A message is ours by its topic before any key is tried

**Status:** accepted 2026-12-17; built. Raised as R11 by an outside audit of
88c8c30 (bosgame-ab27/local, edition 4), checked by laptop/shrooms against
the code.

## Context

Every event the delivery node receives reaches `Mesh.handle`, for every mesh
the daemon runs (`cmd/shrooms/daemon.go` hands each event to each instance).
Most of them are not ours: the shard carries other applications' traffic,
which is also how a deaf node is told from a dead one (`health.observe`), and a
daemon in two meshes sees the other mesh's messages too.

`handle` worked out whether a message was ours by trying to open it. Every kind
(announce, grant, service list, relay advice, LAN grant) is sealed under the
same epoch key, `epochKey(nk, epoch, gen)`, but each kind's `Open*` opened the
payload again: two keyrings (current and previous generation) times three
epochs times five kinds, then revocation and rekey at generation zero. A
message nobody here can read cost about 36 attempts, of which some 9 had
distinct keys. Each attempt is an HKDF for the key, an HChaCha20 subkey and a
Poly1305 pass over the payload; the tag is checked before anything is
decrypted, so it is a few microseconds each, not a full decryption, as the
audit first said.

## Decision

`handle` drops a message whose content topic is not one of this mesh's before
it tries any key: `ownTopic`, the topics `topic.Window` gives for the epochs a
peer's clock may be on. Every message a mesh sends goes out on its current
topic (`Mesh.send`), and the topic is an HMAC of the network key, so a message
on any other topic is one nobody in this mesh wrote. Invites have topics of
their own and are handled before this.

The audit's own fix, opening once per keyring and epoch and dispatching on
the envelope's kind, is not built. With the topic checked, only someone who
copies our topic off the wire reaches the opens, and each costs microseconds;
the refactor would touch every `Open*` in `internal/control`. If that ever
shows up in a profile it is the next step, with the epoch key cached per
(epoch, generation).

## Consequences

- Other applications' traffic, and a sibling mesh's, costs a string
  comparison per event instead of about 36 failed opens.
- A message of ours on a topic outside the window was already unreadable: the
  epochs tried are the same window, so nothing readable is lost.
- `health.observe` still runs first on every event, so foreign traffic keeps
  proving the subscription is alive.
- Test: `TestOnlyOurTopicsAreOpened` seals a valid message and shows that it is
  opened on our topic and not on another application's or another mesh's.
