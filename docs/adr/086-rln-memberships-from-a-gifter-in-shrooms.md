# 086. RLN memberships for every device, from a gifter Shrooms runs

**Status:** accepted 2026-11-30 by the owner ("sounds like a plan!", and "can we
make the gifter part of shrooms? And just surface which wallet to fund?");
being built, in stages. Amends [ADR-028](028-when-the-fleet-turns-on-rln.md),
whose "nothing to build" no longer holds.

## Context

ADR-028 (August) found Delivery not RLN-gated and recorded the shape we would
want when it was: every device its own membership (one shared membership leaks
its secret the second time two devices publish in an epoch), the device making
its own identity and keeping the secret, and a provider registering it and
paying (LIP-158), with our mesh credential as the proof of eligibility.

What is true on 2026-11-30, read from source and from the Bubble gifter that
jimmy-crib/vpavlin runs:

- **LIP-158 is built.** `membership_allocation_module` serves
  `/logos/paymaster/rln-membership/1.0.0`; a client sends its identity
  commitment and an auth payload, and the allocator checks the payload with a
  pluggable auth vector (`verify_auth`/`produce_auth`), registers the
  commitment and pays. The Bubble gifter on the vps (128.140.55.128:9101) has
  granted memberships for won games since 2026-11-25.
- **The registry is on the LEZ testnet** (`logos:testnet:fd322d32…`, the one
  Delivery's `logos.test` preset trusts): rate 100 messages per 600 s epoch,
  active 30 days plus 7 of grace, about 74M testnet units each (no faucet; the
  units come from atlas's mining, bridged), extendable for a fee.
- **logos.test attaches proofs and nobody validates them** (logos-delivery-module
  `enableValidation = false`); logos.dev dropped RLN on 2026-11-28. The one
  enforcing network is Waku's `twn`, on an EVM chain.
- **Delivery takes RLN through a host plugin** (`liblogosdelivery_rln.h`: four
  callbacks, `get_membership_state`, `get_epoch_quota`, `generate_proof`,
  `validate_proof`). Basecamp's `rln_module` is such a host. Our pinned
  library (logos-delivery 7a3a064b, July) predates the plugin, so our daemon
  cannot publish with a membership yet.
- Our traffic is about 14 messages per device per 600 s epoch: well inside 100.
- **The testnet is moving to LEZ v0.4** (noted the same day): its sequencer went
  dark on 2026-11-30 as `rln_lez_module` 6.2.2 listed only the `devnet-0.4-relay`
  registry (`GZFUHLEc…`: rate 100–600, 10000 per rate unit, 30 days plus 7 of
  grace). The v0.3.1 registry above, and perhaps the gifter payer's balance
  (estimated 20–30 memberships left, unchecked), go with it. We build on v0.4.

## Decision

- **Every device gets its own membership**, at join, without doing anything:
  `shrooms join` makes the device's RLN identity, keeps the secret, and asks
  the mesh's gifter for it with the device's mesh credential as the auth
  payload. Renewal is the gifter's, before the 30 days run out.
- **The gifter is part of Shrooms.** `shrooms gifter enable --mesh M` on an
  always-on member runs the allocator and the registry module beside the daemon,
  with one auth vector: a valid credential for that mesh. Checking one needs
  only the mesh's admin public keys, which every member already holds, so any
  member can host it.
- **The network's own allocators are the fallback** (owner, 2026-12-01:
  "delivery should also have its own allocator, so we can fallback to this").
  `rln_module` already asks them by default: allocators that advertise the
  registry with the open `peer-any` vector on the DHT of the `logos.test`
  fleet (its `kadBootstrapNodes`, port 30304, listed in its
  `allocator-networks.json`). A device asks its mesh's gifter first, and the
  network's allocators when there is no gifter, it is unfunded, or it does not
  answer. Ours stays first because the network's are a public service whose
  limits are not ours to set; the fallback means a device still gets a
  membership while the gifter is down or the mesh has none.
- **The admin funds a wallet and nothing else.** `shrooms status` on the gifter's
  host says which wallet, its balance, how many memberships that covers, and
  what is due for renewal.
- **logos.test first.** It is where Logos goes and the registry the gifter
  already pays into. Enforcement there is off, so the stage that proves rate
  limiting runs one relay of our own with validation on.
- **In stages:**
  1. Move to a logos-delivery with the RLN plugin: the v0.40 migration planned
     since October (new C ABI, metric names, QUIC, an Android build), which also
     ends ADR-085's stale entry nodes.
  2. A two-machine lab mesh: the daemon's plugin backed by Basecamp's RLN modules
     in a Logos Core process beside it; memberships from the Bubble gifter, moved
     to the v0.4 registry, through its built-in `peer-allowlist` vector (the
     libp2p IDs of the two allocation clients, which get fixed keys), and
     from the network's allocators until it is (its wallet is funded on
     2026-12-02).
  3. Proofs on announces, and one validating relay of ours dropping a device
     over its rate.
  4. The gifter in Shrooms with the credential vector, and join and renewal
     automatic.
  5. The phone, which must prove in-process: a light client attaches its own
     proof, and no Logos Core process runs beside an app.

## Consequences

- When the fleet turns validation on, our announces keep arriving: the silent
  failure ADR-028 was written to avoid.
- A second expiry clock per device beside the credential's, kept by the gifter,
  and a wallet to keep funded; a device whose membership lapses publishes
  without a proof, which is harmless until validation is on.
- The registry is a public, enumerable record that commitments publish on the
  shard. It names no mesh and no device address; the gifter learns which member
  asked, which is the admin's own mesh.
- Until stage 5 the phone publishes without proofs.
- A Logos Core process beside the daemon (stages 2–4) is a heavier dependency
  than the daemon has had; a native backend behind the plugin can replace it if
  it earns its keep.
- Until upstream ships a fix, `rln_lez_module` does not load on x86_64 CPUs
  without ADX (older than Broadwell or Zen): its `libcore_ffi.so` dies with
  SIGILL as it loads, so such a machine gets no membership. On 2026-12-01 that
  was scribe (Haswell) and proteus (Sandy Bridge). Two causes: rapidsnark's
  field assembly needs ADX (fix: logos-blockchain-rapidsnark#19, GNU IFUNC
  dispatch), and the GMP bundled with logos-blockchain-circuits v0.5.3 was not
  built fat (clean from v0.8.0-rc.2). Both together were verified on both
  machines; the bumps downstream are listed on logos-execution-zone#1177. The
  stage-2 lab runs on jimmy-crib meanwhile.
