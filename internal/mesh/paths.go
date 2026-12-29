package mesh

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"time"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/vpavlin/shrooms/internal/disco"
	"github.com/vpavlin/shrooms/internal/relay"
	"github.com/vpavlin/shrooms/internal/wg"
)

// handleControl dispatches a packet that arrived on the shared WireGuard socket
// carrying our magic prefix.
//
// Called on the receive path, so it must not block. Everything here is a
// bounded map operation plus at most one send.
func (m *Mesh) handleControl(sub wg.Sub, payload []byte, ep conn.Endpoint) ([]byte, conn.Endpoint, bool) {
	from, err := endpointAddrPort(ep)
	if err != nil {
		return nil, nil, false
	}

	if sub == wg.SubRelay {
		return m.handleRelayFrame(payload, from)
	}
	if sub != wg.SubDisco {
		return nil, nil, false
	}

	msg, err := disco.Decode(m.discoKey, payload)
	if err != nil {
		m.log.Debug("undecodable control packet", "from", from, "bytes", len(payload), "err", err)
		return nil, nil, false
	}

	// Anything decodable from a peer proves the door is open. Recorded before
	// the type switch so a pong counts as much as a ping.
	m.heardAnything = true

	switch msg.Type {
	case disco.TypePing:
		m.log.Debug("ping received", "from", from)
		m.prober.HandlePing(msg, from)

	case disco.TypePong:
		// The endpoint in use before this pong is recorded, so the resync below
		// happens only if it actually moves. The sender's identity is on the
		// message and is verified inside HandlePong, so it is safe to key on
		// here — a pong that fails that check simply yields ok=false.
		now := time.Now()
		sender := hex.EncodeToString(msg.SenderPub[:])
		before, _ := m.prober.Best(sender, now)

		peerID, ok := m.prober.HandlePong(msg, from, now)
		if !ok {
			m.log.Debug("pong for an unknown probe", "from", from)
			return nil, nil, false
		}
		if m.timing.mark(peerID, func(x *Milestones) *time.Time { return &x.PathConfirmed }, now) {
			m.log.Info("path confirmed", "peer", peerID[:8], "via", from,
				"observed_us_at", msg.Observed,
				"after", m.Timing(peerID).PathAfter.Round(time.Millisecond))
		} else {
			m.log.Debug("path confirmed", "peer", peerID[:8], "via", from, "observed_us_at", msg.Observed)
		}
		// Only when this actually changed the endpoint in use. Every pong used
		// to request a resync, and since a confirmed path is re-probed every
		// PathRefresh, that was a full roster rebuild plus a UAPI dump every
		// few seconds per peer, forever, to discover nothing had changed.
		//
		// Doing the work here rather than in the main loop would block the
		// receive path, so this only decides whether to ask.
		if best, ok := m.prober.Best(peerID, now); ok && best.Addr != before.Addr {
			m.requestResync()
		}
	}
	return nil, nil, false
}

// handleRelayFrame processes relayed traffic.
//
// Two roles share this path. If we are acting as a relay, we forward. If we are
// a client, an inbound frame is unwrapped and handed back to the caller so it
// can be injected into the batch as though WireGuard had received it directly.
func (m *Mesh) handleRelayFrame(payload []byte, from netip.AddrPort) ([]byte, conn.Endpoint, bool) {
	if m.relaySrv != nil {
		// Relay role: forward and consume.
		out, to, ok := m.relaySrv.Handle(payload, from, time.Now())
		if ok {
			if ep, err := m.dev.Bind.ParseEndpoint(to.String()); err == nil {
				_ = m.dev.Bind.SendControl(wg.SubRelay, out, ep)
			}
		}
		return nil, nil, false
	}

	// Client role.
	//
	// Which key reads this depends on which relay sent it: a member speaks the
	// mesh's own, a stranger its operator's token. A frame from an address we
	// never configured is decoded under the mesh key, which is what a relay
	// discovered from the roster uses.
	t, configured := m.targetFor(from)
	if !configured {
		t = relayTarget{addr: from, key: m.relayKey}
	}
	f, err := relay.Decode(t.key, payload)
	if err != nil {
		return nil, nil, false
	}

	// A blind relay installs nothing until we prove we receive at the address
	// we registered from, so answering this is not optional — without it a
	// registration is never completed and the relay looks like it is ignoring
	// us (docs/blind-relays.md).
	//
	// The nonce is echoed straight back. It is not a secret and proves nothing
	// on its own; what it proves is that it reached this socket, which is the
	// entire point and is why an attacker registering somebody else's address
	// cannot answer.
	if f.Type == relay.TypeChallenge {
		if configured {
			m.answerChallenge(t, f.Nonce)
		}
		return nil, nil, false
	}
	// Where the relay saw us. The one fact a node behind NAT cannot work out
	// for itself, and on a mesh whose every member is behind the same router
	// the only way it is ever learned (internal/relay/observed.go).
	//
	// Only from a relay we configured. An unsolicited frame from anywhere else
	// is somebody telling us we are somewhere we are not, and the address is
	// announced to peers — so it is exactly the thing not to take on trust.
	// Even from a configured one it is a candidate, not a fact: it is probed
	// like any other, and Reflexive weighs it against what peers report.
	if f.Type == relay.TypeObserved {
		if configured && relayObservationIsUseful(f.Observed) {
			m.prober.NoteReflexive(f.Observed, "relay:"+from.String(), time.Now())
		}
		return nil, nil, false
	}
	if f.Type != relay.TypeForward {
		return nil, nil, false
	}
	// f.Src is already the handle the sender registered under — a tag on a
	// blind relay — so it is exactly what we must address to reply.
	ep := wg.NewRelayEndpoint(t.key, from, m.handleFor(t, m.st.Identity.WGPub), f.Src)
	return f.Payload, ep, true
}

// answerChallenge completes a registration with a blind relay.
//
// Also the moment we learn a relay is alive: it answered, from the address we
// sent to, which is more than a registration ever tells us on its own. A relay
// that stops answering stops being chosen, which is what makes several
// configured relays useful rather than merely redundant.
func (m *Mesh) answerChallenge(t relayTarget, nonce [relay.NonceLen]byte) {
	ep, err := m.dev.Bind.ParseEndpoint(t.addr.String())
	if err != nil {
		return
	}
	frame := relay.EncodeConfirm(t.key, m.handleFor(t, m.st.Identity.WGPub),
		nonce, m.signerFor(t), time.Now())
	if err := m.dev.Bind.SendControl(wg.SubRelay, frame, ep); err != nil {
		m.log.Debug("could not answer a relay's routability challenge", "relay", t.addr, "err", err)
		return
	}
	m.relayMu.Lock()
	if m.relayLive == nil {
		m.relayLive = make(map[netip.AddrPort]time.Time)
	}
	m.relayLive[t.addr] = time.Now()
	m.relayMu.Unlock()
	m.log.Debug("answered a relay's routability challenge", "relay", t.addr)
}

// endpointAddrPort extracts the source address from a wireguard-go endpoint.
func endpointAddrPort(ep conn.Endpoint) (netip.AddrPort, error) {
	if ep == nil {
		return netip.AddrPort{}, fmt.Errorf("nil endpoint")
	}
	return netip.ParseAddrPort(ep.DstToString())
}

// sendDisco delivers a disco packet to a raw address over the shared socket.
func (m *Mesh) sendDisco(pkt []byte, to netip.AddrPort) error {
	ep, err := m.dev.Bind.ParseEndpoint(to.String())
	if err != nil {
		return fmt.Errorf("parse endpoint %s: %w", to, err)
	}
	if err := m.dev.Bind.SendControl(wg.SubDisco, pkt, ep); err != nil {
		// A probe that never leaves the host looks identical to one dropped in
		// transit, so this is worth surfacing.
		m.log.Debug("disco send failed", "to", to, "err", err)
		return err
	}
	return nil
}

// relayChoice is the relay this node routes through, if any.
type relayChoice struct {
	ok   bool
	id   string // hex device pub; empty when pinned by config
	addr netip.AddrPort
}

// selectRelay picks which relay to route through when no direct path exists.
//
// Relaying only works if BOTH ends pick the same relay: the relay forwards by
// destination WireGuard key and can only do so for a peer that has registered
// with it. So this must be a pure function of state both ends share. Lowest
// device ID wins — deliberately not lowest RTT, which each side measures
// differently and would therefore disagree on.
func (m *Mesh) selectRelay(now time.Time) relayChoice {
	// relay_discover = "only": none of the shared-list relays, so that what
	// carries traffic is what discovery found (discovered.go). For testing
	// discovery on a mesh that has other paths.
	if m.discoverMode() == discoverOnly {
		return relayChoice{}
	}
	// Configured relays override discovery.
	//
	// The first that has answered a routability challenge recently, falling
	// back to the first configured. Order is the operator's, so every device
	// given the same list agrees on a preference without negotiating one —
	// which matters because a relay can only forward between peers that have
	// both registered with it.
	//
	// Liveness only ever *promotes* the same ordering, never reshuffles it: a
	// relay that has gone quiet is skipped, and the rest keep their order.
	member, blind := m.liveConfigured(now)

	// 1. A live member relay named in the config. One of your own, chosen
	//    deliberately, and answering — nothing beats that.
	if member.ok {
		return member
	}

	// Being a relay does not mean being reachable.
	//
	// This used to skip discovery on any node with relay = true, because "a
	// relay is publicly reachable by definition". It is a setting, not a
	// measurement, and k11 was the counter-example: a relay for the home mesh
	// behind a NAT whose mapped port answered vps and not the laptop. It looked
	// for no relay, registered with nobody, and was unreachable from anyone
	// without a direct path, while still offering itself to others.
	//
	// Looking costs a public relay nothing. Paths are direct first, so a relay
	// it selects carries only traffic for peers it genuinely cannot reach — and
	// its own clients are reached where they registered, never through another
	// relay (see the relaySrv case in syncPeers). discoveredRelay never returns
	// this node: the roster does not contain it.
	discovered := m.discoveredRelay(now)

	// 2. A live member relay found by discovery, over
	// 3. a live blind relay from the config.
	//
	// Preferring our own to a stranger's is what the configured order already
	// says (see mesh.New: member relays are appended first). This extends the
	// same preference to the ones discovery finds, which it previously could
	// not reach at all.
	//
	// Taken IMMEDIATELY, and the first version of this was wrong about that.
	// It made the upgrade wait until the discovered relay had been usable for a
	// couple of minutes, to stop two devices switching at different moments —
	// a relay forwards only between peers registered with IT, so a
	// disagreement means they cannot reach each other.
	//
	// But that disagreement is TRANSIENT: both ends are moving to the same
	// relay, chosen by the same rule, and they converge within a probe cycle or
	// two. Waiting produced a permanent failure instead of a brief one — a
	// phone stayed on a blind relay that its peer was not registered with,
	// indefinitely, because a backgrounded VPN service loses a probed path for
	// longer than PathFresh often enough that the timer never ran out. The
	// thing being avoided cost seconds; the avoidance cost the connection.
	if discovered.ok {
		return discovered
	}
	// The hysteresis belongs on the way BACK. A discovered relay whose path has
	// just gone stale is not the same as one that was never there, and dropping
	// to a stranger's relay the instant a pong is late means alternating
	// between the two — which is the flapping the delay was meant to prevent,
	// in the direction where it actually happens.
	if held, ok := m.heldDiscovered(now); ok {
		return held
	}
	if blind.ok {
		return blind
	}

	// 4. Nothing is answering. Fall back to the first configured relay, which
	//    is where this function used to START — and the reason a stale relay
	//    could hide a working one for as long as it stayed in the config.
	if all := m.allRelays(); len(all) > 0 {
		return relayChoice{ok: true, addr: all[0].addr}
	}
	return relayChoice{}
}

// liveConfigured reports the first live member relay and the first live blind
// one, in the operator's order.
//
// Both, rather than "the first live one of either kind", because the choice
// between them is no longer decided by position once discovery is in the
// running.
func (m *Mesh) liveConfigured(now time.Time) (member, blind relayChoice) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	for _, t := range m.allRelays() {
		seen, ok := m.relayLive[t.addr]
		if !ok || now.Sub(seen) >= RelayLiveFor {
			continue
		}
		switch {
		case t.blind && !blind.ok:
			blind = relayChoice{ok: true, addr: t.addr}
		case !t.blind && !member.ok:
			member = relayChoice{ok: true, addr: t.addr}
		}
	}
	return member, blind
}

// discoveredRelay is the member relay the mesh has announced, lowest device ID
// first so every device agrees without negotiating.
func (m *Mesh) discoveredRelay(now time.Time) relayChoice {
	// A mesh assembled for a test of the configured path alone has neither.
	// Guarded rather than required, because discovery is now consulted on paths
	// that previously returned before either was touched.
	if m.roster == nil || m.prober == nil {
		return relayChoice{}
	}
	var best relayChoice
	for _, p := range m.roster.Peers() {
		// A relay is judged by whether it answers, not only by its announces:
		// see relayAnswers. A fresh probed path (below) is required either way.
		if !p.Relay {
			continue
		}
		// Only ever use a probed address. An unverified candidate would
		// blackhole every relayed packet with nothing to show for it, and
		// unlike a direct endpoint there is no second chance: WireGuard cannot
		// relearn a relay path from an inbound packet.
		path, ok := m.prober.Best(p.ID(), now)
		if !ok {
			continue
		}
		if !best.ok || p.ID() < best.id {
			best = relayChoice{ok: true, id: p.ID(), addr: path.Addr}
		}
	}
	m.noteDiscovered(best, now)
	return best
}

// relayAnswers reports a relay whose probed path is fresh: it answers us,
// whether or not its announces still reach us. Such a relay keeps being
// probed, and so stays usable, until it stops answering.
//
// Announces alone decided it before, and a phone that stopped receiving the
// relay's announces — every other peer's arrived; the VPS's, none in a whole
// run (2026-10-08) — called it offline three minutes after start, stopped
// probing it, let the path go stale and dropped the relay it was tunnelling
// through: "no relay available", then the watchdog's restart, again and
// again. A relay answering our probes is the better evidence: it is the very
// path the traffic takes.
func (m *Mesh) relayAnswers(p PeerInfo, now time.Time) bool {
	return p.Relay && m.answers(p, now)
}

// answers reports a fresh probed path to a peer: it answers our probes, which
// is evidence it is there whatever the bus says.
func (m *Mesh) answers(p PeerInfo, now time.Time) bool {
	if m.prober == nil {
		return false
	}
	_, ok := m.prober.Best(p.ID(), now)
	return ok
}

// worthProbing: a peer is probed when there is reason to think it is there —
// an announce, or a path that answers — or reason to look: it was remembered
// from the last run and this process has just started, or this device has
// just moved network.
//
// Only the first used to count (and, since 9f522db, a relay that answers).
// Every other way back to a peer went through an announce, so a phone whose
// delivery node had stopped bringing them reached the VPS and none of the
// machines on the office LAN it had just joined, until the app was killed
// (2026-10-08). The data plane must not need the bus (DESIGN §2).
//
// And the other side of it: a peer that has just probed us is looking for us
// — a phone that moved and lost its bus — so it is probed back, which is what
// gives it a path here and keeps it in the data plane (carry), so its
// handshake is not refused.
func (m *Mesh) worthProbing(p PeerInfo, now time.Time) bool {
	return p.Online(now) || m.answers(p, now) || m.provisional(p.ID(), now) || m.justMoved(now) ||
		m.prober.HeardSince(p.ID(), now.Add(-MoveWindow))
}

// RelayHold is how long a discovered member relay keeps being used after its
// probed path goes stale, before a configured relay takes over.
//
// Several times disco.PathFresh, because the thing being ridden out is a peer
// that has not answered a probe for a moment — a phone with its screen off, a
// laptop that just woke — and not a relay that has gone. Long enough that a
// missed pong does not move anything; short enough that a relay which really
// has vanished is abandoned in well under a minute.
const RelayHold = 45 * time.Second

// noteDiscovered remembers the discovered relay that was last usable, and when.
//
// Only ever updated on success: the whole point is to remember what worked, so
// a stale moment can be ridden out rather than acted on.
func (m *Mesh) noteDiscovered(c relayChoice, now time.Time) {
	if !c.ok {
		return
	}
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	m.relaySince = c.addr
	m.relaySinceAt = now
}

// heldDiscovered is the discovered relay we were using, while it is recent
// enough to keep trusting.
func (m *Mesh) heldDiscovered(now time.Time) (relayChoice, bool) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	if !m.relaySince.IsValid() || m.relaySinceAt.IsZero() {
		return relayChoice{}, false
	}
	if now.Sub(m.relaySinceAt) >= RelayHold {
		return relayChoice{}, false
	}
	return relayChoice{ok: true, addr: m.relaySince}, true
}

// RelayRefresh is how often a relay registration is renewed.
//
// Half the relay's RegistrationTTL, which is the standard way to refresh soft
// state: late enough to be cheap, early enough that one lost packet does not
// expire the mapping. It used to go out on every probe tick — every 3s against
// a 2 minute TTL, about 40x more often than the mapping needed, forever, even
// when every peer had a direct path and the relay carried nothing.
const RelayRefresh = relay.RegistrationTTL / 2

// relayObservationIsUseful reports whether an address a relay says it saw us at
// is one worth announcing.
//
// Globally routable only, which is stricter than the rule for a peer's pong —
// and deliberately. disco.usableReflexive keeps private addresses because a
// peer on the same LAN observing us at one is the single most useful candidate
// we ever collect. A relay is a different proposition: the reason to ask one is
// that it is OUTSIDE, so a private answer means the relay cannot see our real
// source and its observation describes the path to itself rather than us.
//
// Measured on 2026-09-16 against a blind relay deployed on Akash, which
// reported every device at 10.42.9.1 — the provider's own pod network, because
// inbound UDP is NAT'd before it reaches the container. Two devices, one
// address, different ports. Believing that would have had every node announce a
// private address shared with strangers, which is the failure that cost two
// days in September when a router handed out a carrier-NAT address and we
// announced it.
//
// So a relay behind its own NAT contributes nothing here, and says so by
// contributing nothing rather than by being believed.
func relayObservationIsUseful(ap netip.AddrPort) bool {
	if !ap.IsValid() || ap.Port() == 0 {
		return false
	}
	a := ap.Addr().Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() ||
		a.IsLinkLocalUnicast() || a.IsMulticast() {
		return false
	}
	// 100.64/10 is carrier shared space and netip does not call it private.
	return !netip.MustParsePrefix("100.64.0.0/10").Contains(a)
}

// registrationDue: register with the relay now when it is a different relay,
// when this node moved (NetworkChanged), or when the last registration is
// RelayRefresh old.
func registrationDue(relayChanged, moved bool, since time.Duration) bool {
	return relayChanged || moved || since >= RelayRefresh
}

// registerWithRelay tells our relay where to reach us.
//
// The relay's mapping is soft state with a TTL, and a NAT rebinding invalidates
// our address without either side noticing, so it is renewed rather than sent
// once. A changed relay re-registers immediately: waiting out the refresh
// interval there would leave us unreachable through it for up to a minute.
func (m *Mesh) registerWithRelay() {
	now := time.Now()
	rl := m.selectRelay(now)
	// Discovered relays are registered with apart from the shared list: our
	// named relay and those of peers reachable only through theirs (ADR-090).
	disc := m.discoveryTargets(now)
	m.refreshDiscKnown(now, disc)
	discChanged := targetsKey(disc) != m.discKey
	if discChanged {
		m.discKey = targetsKey(disc)
		if len(disc) > 0 {
			m.log.Info("registering with discovered relays", "relays", addrsOf(disc))
		}
		m.requestResync()
	}
	if !rl.ok {
		if m.relayNow.IsValid() {
			m.log.Info("no relay available", "was", m.relayNow)
			m.relayNow = netip.AddrPort{}
		}
		if len(disc) == 0 {
			return
		}
	}
	changed := rl.ok && rl.addr != m.relayNow
	if changed {
		m.log.Info("using relay", "addr", rl.addr, "discovered", rl.id != "")
		m.relayNow = rl.addr
		// The set of usable endpoints just changed, so the data plane is stale.
		m.requestResync()
	}
	if !registrationDue(changed || discChanged, m.reRegister.Load(), now.Sub(m.relayRegistered)) {
		return
	}
	m.reRegister.Store(false)
	m.relayRegistered = now

	var targets []relayTarget
	if rl.ok {
		targets = m.registerWith(now)
	}

	// The relay actually being used must be among them, however it was found.
	//
	// registerWith only knows the CONFIGURED relays, so this used to fall back
	// to the selected one only when nothing was configured at all. Once a
	// discovered relay could outrank a configured one, that made the two halves
	// disagree: selectRelay routed every peer through the discovered relay
	// while registerWith registered with the configured one and never with the
	// relay carrying the traffic.
	//
	// A relay forwards only between peers registered with IT, and checks the
	// SOURCE as well (internal/relay/server.go), so the result was silence in
	// both directions. Seen on a phone on 2026-09-09: it logged
	// "using relay addr=128.140.55.128:51821 discovered=true", held a tunnel to
	// that relay, discovered k11 through it, and never established a tunnel —
	// because its registration had gone to a blind relay nobody else used.
	if rl.ok && !hasRelay(targets, rl.addr) {
		t, ok := m.targetFor(rl.addr)
		if !ok {
			// Found by discovery, which is always a member of this mesh and so
			// speaks the mesh's own key.
			t = relayTarget{addr: rl.addr, key: m.relayKey}
		}
		targets = append(targets, t)
	}
	for _, t := range disc {
		if !hasRelay(targets, t.addr) {
			targets = append(targets, t)
		}
	}
	// One frame per relay, because the key and the handle both depend on which
	// relay it is going to: a member sees our tunnel key, a stranger sees a tag.
	for _, t := range targets {
		ep, err := m.dev.Bind.ParseEndpoint(t.addr.String())
		if err != nil {
			continue
		}
		frame := relay.EncodeRegister(t.key, m.handleFor(t, m.st.Identity.WGPub),
			m.signerFor(t), now)
		if err := m.dev.Bind.SendControl(wg.SubRelay, frame, ep); err != nil {
			m.log.Debug("relay registration failed", "relay", t.addr, "err", err)
		}
	}
}

// maxRelayRegistrations bounds how many relays one device occupies at once.
//
// A device has to be registered wherever a peer might send to it, and the naive
// answer — register with all of them — is antisocial once a list gets long.
// These are machines other people pay for, and a registration is a table slot
// plus a packet a minute on a relay carrying none of your traffic. Ten devices
// across ten relays is a hundred slots to move the traffic of ten.
//
// Two is enough because the choice is not free: every device works down the
// same operator-supplied list, so the one a sender picks is the first live one,
// and the first live one is in everybody's set. The second is a warm spare, so
// that a relay going away does not leave a window where the two ends have moved
// on at different moments and cannot find each other.
const maxRelayRegistrations = 2

// registerWith is where this device should be reachable: live relays first, in
// configured order, then untried ones to fill the quota.
//
// Untried are included because a device that has just started has no liveness
// information at all and would otherwise register nowhere.
// hasRelay reports whether a relay at addr is already in the list.
func hasRelay(ts []relayTarget, addr netip.AddrPort) bool {
	for _, t := range ts {
		if t.addr == addr {
			return true
		}
	}
	return false
}

func (m *Mesh) registerWith(now time.Time) []relayTarget {
	relays := m.allRelays()
	if len(relays) == 0 {
		return nil
	}
	m.relayMu.Lock()
	live := make(map[netip.AddrPort]bool, len(m.relayLive))
	for at, seen := range m.relayLive {
		live[at] = now.Sub(seen) < RelayLiveFor
	}
	m.relayMu.Unlock()

	out := make([]relayTarget, 0, maxRelayRegistrations)
	for _, t := range relays {
		if live[t.addr] {
			out = append(out, t)
		}
	}
	for _, t := range relays {
		if len(out) >= maxRelayRegistrations {
			break
		}
		if !live[t.addr] {
			out = append(out, t)
		}
	}
	if len(out) > maxRelayRegistrations {
		out = out[:maxRelayRegistrations]
	}
	return out
}

// RelayLiveFor is how long a relay counts as answering.
//
// Comfortably more than one refresh interval, so a single lost challenge does
// not demote a relay that is fine.
const RelayLiveFor = 3 * RelayRefresh

// liveRelay is the first configured relay that has answered recently.
func (m *Mesh) liveRelay(now time.Time) (relayTarget, bool) {
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	for _, t := range m.allRelays() {
		if seen, ok := m.relayLive[t.addr]; ok && now.Sub(seen) < RelayLiveFor {
			return t, true
		}
	}
	return relayTarget{}, false
}

// targetFor is the configured relay at this address, if it is one of ours.
//
// A frame arriving from somewhere we never configured is not something to
// answer: it would mean signing a registration for a relay nobody chose.
func (m *Mesh) targetFor(addr netip.AddrPort) (relayTarget, bool) {
	for _, t := range m.allRelays() {
		if t.addr == addr {
			return t, true
		}
	}
	return m.discoveredTarget(addr)
}

// probeAll probes every known peer's candidates.
//
// Peers whose best path is not yet due for renewal are skipped. Probing is not
// only for finding a path: a path that is never re-probed expires, and the peer
// then has no usable endpoint until the next probe completes. See PathRefresh.
func (m *Mesh) probeAll(now time.Time) {
	// Refreshed each round: this machine's addresses change when it moves
	// network, and the prober uses them to recognise a candidate that is
	// really us.
	m.prober.SetSelfAddrs(localAddrs())

	for _, p := range m.roster.Peers() {
		if !m.worthProbing(p, now) {
			continue
		}
		if !m.prober.NeedsProbe(p.ID(), now) {
			continue
		}
		// Bounded: what a member announces is not a list of addresses for the
		// whole mesh to probe (disco.Candidates).
		cands := disco.Candidates(parseCandidates(p.Endpoints))
		// Where this peer's own packets have arrived from, which is all we have
		// about one that announces nothing — a phone whose OS will not let it
		// list its own addresses, most often. Appended rather than preferred:
		// an announced address is a peer's considered answer, this is an
		// observation, and both are confirmed by probing before use.
		if a, ok := m.prober.Heard(p.ID()); ok {
			seen := false
			for _, c := range cands {
				if c == a {
					seen = true
					break
				}
			}
			if !seen {
				cands = append(cands, a)
			}
		}
		m.log.Debug("probing", "peer", p.Name, "candidates", p.Endpoints,
			"parsed", len(cands))
		m.prober.Probe(p.ID(), cands, now)
	}
}

// parseCandidates converts announced endpoint strings to addresses.
func parseCandidates(eps []string) []netip.AddrPort {
	out := make([]netip.AddrPort, 0, len(eps))
	for _, e := range eps {
		if ap, err := netip.ParseAddrPort(e); err == nil {
			out = append(out, ap)
		}
	}
	return out
}

// SetMapped records an address the router handed us (ADR-024), or clears it
// when passed the zero value.
//
// Kept separate from cfg.Advertise even though both end up in the same list,
// because they answer to different things: advertise is what a person
// configured and stays until they change it, this is a lease that expires and
// may come back different after the router reboots.
func (m *Mesh) SetMapped(ap netip.AddrPort) {
	m.mu.Lock()
	m.mapped = ap
	m.mu.Unlock()
	// Say so now rather than at the next tick. The whole value of a mapping is
	// that peers can dial it, and they cannot until they have been told.
	m.requestAnnounce()
}

// candidates returns the endpoints we advertise, most useful first.
//
// Order matters: reflexive addresses (what peers actually observed) come first
// because they are the only ones that work from outside a NAT. A port mapping
// from the router follows — it is a claim rather than an observation, but it is
// a claim about the outside, which is more than a LAN address ever is, and on a
// mesh with no publicly reachable member it is the only such claim available.
// Configured advertise entries follow, then local addresses, which help peers
// on the same LAN and are harmless elsewhere.
func (m *Mesh) candidates() []string {
	seen := map[string]bool{}
	var out []string

	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	// Addresses a peer is already announcing are not ours to announce.
	//
	// Two nodes cannot both be behind one address and port, so if a peer claims
	// one of ours, at most one of us is right and neither knows which. Saying
	// it anyway is worse than saying nothing: peers probe it, whichever node is
	// not behind it answers with the wrong device signature, the probe is
	// correctly rejected, and the path flaps between direct and relayed.
	//
	// Not hypothetical. A home router granted the same NAT-PMP external port to
	// two machines on 2026-08-22 — one asked for 51820 and was handed 51821,
	// which the other already held — and both then advertised it
	// (docs/two-nodes-one-address.md). A mapping is a promise from the router,
	// and this is what it looks like when the router breaks one.
	claimed := m.claimedByPeers()

	for _, ap := range m.prober.Reflexive(time.Now()) {
		if !claimed[ap.String()] {
			add(ap.String())
		}
	}
	m.mu.Lock()
	mapped := m.mapped
	m.mu.Unlock()
	if mapped.IsValid() && !claimed[mapped.String()] {
		add(mapped.String())
	}
	for _, a := range m.cfg.Advertise {
		add(a)
	}
	for _, ip := range localAddrs() {
		add(net.JoinHostPort(ip.String(), strconv.Itoa(int(m.ListenPort()))))
	}

	// Keep the announce inside its fixed padding. Four is the real ceiling for
	// a typical name; announceWith trims further if a longer one needs it, so
	// this is a cheap first cut rather than the guarantee.
	out = reserveLocal(out)
	if len(out) > 4 {
		out = out[:4]
	}
	return out
}

// MappedIsContested reports whether a peer is announcing the address the router
// gave us.
//
// Two nodes cannot both be behind one address and port, so this means the
// router made a promise it could not keep — observed on 2026-08-22, when one
// machine asked to map 51820 and was handed 51821, which another already held.
//
// The mesh cannot resolve that; the router can, if asked for a different port.
// So this exists to be checked by whoever is renewing the mapping.
func (m *Mesh) MappedIsContested() bool {
	m.mu.Lock()
	mapped := m.mapped
	m.mu.Unlock()
	if !mapped.IsValid() {
		return false
	}
	return m.claimedByPeers()[mapped.String()]
}

// claimedByPeers is every endpoint the roster says somebody else is at.
//
// Only public ones matter and only those are compared: two nodes on one LAN
// legitimately share nothing, but they do share the network their private
// addresses come from, and 192.168.0.209:51820 belonging to a peer says nothing
// about whether we may announce our own 192.168.0.151:51821.
func (m *Mesh) claimedByPeers() map[string]bool {
	out := map[string]bool{}
	for _, p := range m.roster.Peers() {
		for _, e := range p.Endpoints {
			ap, err := netip.ParseAddrPort(e)
			if err != nil || !ap.Addr().IsGlobalUnicast() || ap.Addr().IsPrivate() {
				continue
			}
			out[e] = true
		}
	}
	return out
}

// reserveLocal makes sure a LAN address survives truncation.
//
// Both cuts above drop from the end, and local addresses are ordered last, so
// on a node with several reflexive addresses the LAN address is the first thing
// discarded. That is exactly backwards: a node with many reflexive addresses is
// behind endpoint-dependent NAT, which is the case where its public addresses
// are least likely to work — and it takes the LAN address away from peers in
// the same building, who then reach it by hairpinning through the router, or
// through a relay on another continent, for traffic that never had to leave the
// house.
//
// So one place is held for the best private address, at index 1 rather than 0:
// a peer that cannot reach us at all is worse off than one paying for a
// hairpin, so the first slot stays with an address that works from outside.
func reserveLocal(in []string) []string {
	for i, s := range in {
		if !isPrivate(s) {
			continue
		}
		if i < 2 {
			return in // already safe
		}
		out := make([]string, 0, len(in))
		out = append(out, in[0], s)
		out = append(out, in[1:i]...)
		return append(out, in[i+1:]...)
	}
	return in
}

// isPrivate reports whether an announced endpoint is on a private network.
//
// Classified by the address rather than by where it came from, because a peer
// on the same LAN observes us at a private address and reports it — so a
// reflexive address is not necessarily an outside one.
func isPrivate(s string) bool {
	ap, err := netip.ParseAddrPort(s)
	return err == nil && ap.Addr().IsPrivate()
}
