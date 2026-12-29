package disco

import (
	"crypto/ed25519"
	"encoding/hex"
	"net/netip"
	"sort"
	"sync"
	"time"
)

const (
	// ProbeInterval is how often we re-probe a peer's candidates while it has
	// no working path. Aggressive while searching, silent once settled.
	ProbeInterval = 3 * time.Second

	// PathFresh is how long a working path is trusted without a new pong.
	// Tailscale uses 6.5s for the equivalent; the NAT mapping lifetimes that
	// matter are 35-65s, so this is comfortably inside them.
	PathFresh = 15 * time.Second

	// PathRefresh is when a working path is re-probed. It must be comfortably
	// less than PathFresh.
	//
	// Refreshing only once a path has already expired leaves a gap, every
	// PathFresh, in which the peer has no usable path at all — it lasts until
	// the next probe's pong returns, which on a real link is a round trip and
	// not the ~0 it is in a container. During that gap endpoint selection falls
	// back, and a node using a relay drops it and re-acquires it seconds later.
	// Refreshing early means a path is renewed while it is still good, so the
	// state never lapses.
	PathRefresh = 5 * time.Second

	// SweepEvery is how often a peer with a working path still has every
	// candidate probed, to notice a better path (a LAN appearing beside a
	// relayed one). Between sweeps a refresh pings only the path in use.
	//
	// Refreshing every candidate every PathRefresh cost a phone about 36 UDP
	// packets a second with 12 peers at ~6 addresses each, once each way:
	// 39/s measured, about half of Shrooms' traffic on it (2026-12-07). The
	// path in use is the only one whose freshness anything depends on.
	SweepEvery = time.Minute

	// PathFreshIdle and PathRefreshIdle are the same two for a peer whose
	// tunnel carries nothing but keepalives (SetIdle). Nothing is waiting on
	// such a path, so it is renewed about as often as WireGuard's keepalive
	// goes out, not every PathRefresh: on a phone each renewal wakes the
	// radio, for every direct peer, all day. PathFreshIdle leaves room for
	// several lost renewals, which are retried every ProbeInterval once due.
	PathFreshIdle   = 45 * time.Second
	PathRefreshIdle = 25 * time.Second

	// PathWake is how long a path keeps its idle trust after traffic starts
	// again. The peer is re-probed at once; this covers the round trip, so
	// the first packets do not find the path expired and detour by the relay.
	PathWake = PathRefresh

	// ProbeTimeout discards an unanswered probe.
	ProbeTimeout = 10 * time.Second
	// PathForget is how long a path may go unanswered before it is dropped
	// from the record. Best ignores anything older than PathFresh already;
	// this is for what lists paths — a phone's Wi-Fi paths were still shown
	// hours after it had left for cellular.
	PathForget = time.Hour

	// SwitchMargin is how much better a challenger path must be before we move
	// to it, when the one in use is still working.
	//
	// Without it, two paths to the same peer with near-identical RTT trade
	// places on every probe — observed alternating every 3s between a host's
	// two bridge addresses. Each flip rewrites the peer's endpoint in
	// WireGuard, and endpoint churn is the most expensive kind of bug this
	// project has: a swap mid-handshake costs a full retry.
	//
	// Large enough to ignore jitter on a LAN, small enough that a genuinely
	// better route still wins.
	SwitchMargin = 15 * time.Millisecond

	// ProbeEagerRounds is how many rounds a peer with no working path is
	// probed every ProbeInterval before the interval starts doubling, and
	// ProbeBackoffMax the longest it grows to. Eager long enough for a punch
	// between two forgiving NATs, which meets within a few rounds.
	ProbeEagerRounds = 5
	ProbeBackoffMax  = 5 * time.Minute

	// MaxReflexive caps how many distinct self-addresses we remember. Under
	// endpoint-dependent (symmetric) NAT every peer observes a different port,
	// so this set grows with peers rather than converging — which is itself the
	// signal that punching will not work.
	MaxReflexive = 16
)

// probe is an outstanding ping.
type probe struct {
	peerID string
	addr   netip.AddrPort
	sentAt time.Time
}

// Path is a candidate endpoint's state for one peer.
type Path struct {
	Addr     netip.AddrPort
	RTT      time.Duration
	LastPong time.Time
}

// freshWithin reports whether the path answered within trust. How long that
// is depends on its peer: see Prober.trustLocked.
func (p Path) freshWithin(now time.Time, trust time.Duration) bool {
	return !p.LastPong.IsZero() && now.Sub(p.LastPong) < trust
}

// Prober drives disco probing: it sprays pings at a peer's candidates, records
// which answer, and reports the best one.
//
// It never picks an endpoint from an announce alone. A candidate is only
// usable once it has answered a probe, which is what distinguishes "the peer
// says it is at this address" from "packets actually reach the peer there".
type Prober struct {
	key Key
	// selfPriv signs every probe and reply. The prober holds the private half
	// rather than the public one now: a packet that names a device without
	// proving it is what ADR-029 removed, so there is no path here that can
	// send an unsigned one.
	selfPriv ed25519.PrivateKey

	// send delivers a disco packet to a raw address over the shared socket.
	send func(pkt []byte, to netip.AddrPort) error

	mu        sync.Mutex
	pending   map[TxID]probe
	paths     map[string]map[netip.AddrPort]*Path // peerID -> addr -> path
	reflexive map[netip.AddrPort]*reflexObs       // self-addresses peers reported

	// selected is the path currently in use per peer, so Best can keep it
	// rather than re-racing near-equal candidates on every call.
	selected map[string]netip.AddrPort

	// lastSweep is when each peer last had all its candidates probed
	// (SweepEvery).
	lastSweep map[string]time.Time

	// heard is where each peer's packets have actually arrived from, which is
	// the only evidence available about a peer that announces no address at
	// all.
	//
	// A phone is the case that matters. Android restricts interface
	// enumeration for untrusted apps, so a phone frequently cannot list its own
	// addresses and announces none — and a peer with no announced endpoint used
	// to be undialable *forever*, even while it sat there sending us signed
	// pings from a perfectly good address on the same wifi. We answered every
	// one of them and threw the return address away.
	//
	// Kept as a candidate rather than a path: it goes through the ordinary
	// probe and pong like any other, so nothing is used before it is confirmed
	// working in both directions.
	heard   map[string]netip.AddrPort
	heardAt map[string]time.Time // when each was last heard from

	// selfAddrs are this machine's own addresses, so a candidate that is
	// really us can be recognised. Set by SetSelfAddrs as interfaces change.
	selfAddrs map[netip.Addr]bool

	// lastRound is when each peer was last probed (ProbeFloor), and pongs
	// what each source address may still be answered (bounds.go).
	lastRound map[string]time.Time
	pongs     map[netip.AddrPort]*pongBucket
	// misses counts a peer's probe rounds in a row with no working path to
	// it, for the backoff in NeedsProbe.
	misses map[string]int

	// idle holds the peers whose tunnels carry no traffic, and woke when a
	// peer last stopped being one (SetIdle).
	idle map[string]bool
	woke map[string]time.Time
}

// NewProber returns a prober that sends via the given function.
func NewProber(key Key, selfPriv ed25519.PrivateKey, send func([]byte, netip.AddrPort) error) *Prober {
	return &Prober{
		key:       key,
		selfPriv:  selfPriv,
		send:      send,
		pending:   make(map[TxID]probe),
		paths:     make(map[string]map[netip.AddrPort]*Path),
		selected:  make(map[string]netip.AddrPort),
		reflexive: make(map[netip.AddrPort]*reflexObs),
		selfAddrs: make(map[netip.Addr]bool),
	}
}

// SetSelfAddrs tells the prober which addresses belong to this machine.
//
// Kept current rather than sampled once: a laptop changes address whenever it
// moves network, and a stale set would let the case this exists for back in.
func (p *Prober) SetSelfAddrs(addrs []netip.Addr) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.selfAddrs = make(map[netip.Addr]bool, len(addrs))
	for _, a := range addrs {
		p.selfAddrs[a.Unmap()] = true
	}
}

// isSelf reports whether an address is one of ours.
func (p *Prober) isSelf(ap netip.AddrPort) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.selfAddrs[ap.Addr().Unmap()]
}

// Probe sends a ping to every candidate for a peer.
//
// All candidates are probed every round rather than tried in sequence: a peer
// behind NAT may only be reachable on one of them, and which one is not
// predictable. This is also the punch — the outbound packet opens our NAT
// mapping so the peer's own probe can get back in.
//
// Bounded (bounds.go): unusable addresses are not probed, at most
// MaxCandidates plus one more (Heard) are, and a peer is probed at most once
// per ProbeFloor however often its announce changes.
func (p *Prober) Probe(peerID string, candidates []netip.AddrPort, now time.Time) {
	p.mu.Lock()
	if p.lastRound == nil {
		p.lastRound = make(map[string]time.Time)
	}
	if last, ok := p.lastRound[peerID]; ok && now.Sub(last) >= 0 && now.Sub(last) < ProbeFloor {
		p.mu.Unlock()
		return
	}
	p.lastRound[peerID] = now
	if !p.hasFreshLocked(peerID, now) {
		if p.misses == nil {
			p.misses = make(map[string]int)
		}
		p.misses[peerID]++
	}
	p.mu.Unlock()
	kept := candidates[:0:0]
	for _, c := range candidates {
		if usableTarget(c) {
			kept = append(kept, c)
		}
	}
	if len(kept) > MaxCandidates+1 {
		kept = kept[:MaxCandidates+1]
	}
	candidates = kept

	// A refresh of a working path pings that path alone; every candidate is
	// probed when there is no working path, and once per SweepEvery.
	p.mu.Lock()
	if p.lastSweep == nil {
		p.lastSweep = make(map[string]time.Time)
	}
	if sel, ok := p.selected[peerID]; ok && now.Sub(p.lastSweep[peerID]) < SweepEvery {
		if cur, ok := p.paths[peerID][sel]; ok && cur.freshWithin(now, p.trustLocked(peerID, now)) {
			candidates = []netip.AddrPort{sel}
		}
	}
	if len(candidates) != 1 || p.selected[peerID] != candidates[0] {
		p.lastSweep[peerID] = now
	}
	p.mu.Unlock()

	// Paths this peer has not answered on for PathForget are forgotten here,
	// on its next probe, so the record does not keep addresses from networks
	// it left long ago.
	p.mu.Lock()
	for addr, path := range p.paths[peerID] {
		if now.Sub(path.LastPong) >= PathForget {
			delete(p.paths[peerID], addr)
		}
	}
	p.mu.Unlock()

	for _, addr := range candidates {
		if !addr.IsValid() {
			continue
		}
		// Never probe ourselves. A peer can announce an address we also hold —
		// after a DHCP lease moves between machines, for instance — and
		// probing it means talking to our own socket. HandlePong rejects the
		// reply on identity, so this is belt and braces, but it also stops us
		// sending traffic to ourselves at all.
		if p.isSelf(addr) {
			continue
		}
		tx, err := NewTxID()
		if err != nil {
			continue
		}
		pkt, err := EncodePing(p.key, p.selfPriv, tx)
		if err != nil {
			continue
		}

		p.mu.Lock()
		p.pending[tx] = probe{peerID: peerID, addr: addr, sentAt: now}
		p.mu.Unlock()

		// A send failure is normal: a candidate may be an unroutable LAN
		// address from the peer's side of the world.
		_ = p.send(pkt, addr)
	}
	p.expire(now)
}

// HandlePing answers a probe.
//
// The reply goes to the address the packet ARRIVED FROM, never to anything the
// peer announced. Under endpoint-dependent mapping a peer that sprays at our
// several candidates creates a different external port per destination, so the
// only address that can reach it is the one we observed. Replying to an
// announced address silently breaks exactly the case punching exists for.
func (p *Prober) HandlePing(m *Message, from netip.AddrPort) {
	// Where this came from is worth keeping. The packet is signed by the device
	// it names (ADR-029), so this is not an address anybody can assert about
	// somebody else — it is where that device's own traffic demonstrably
	// arrives from.
	if from.IsValid() {
		p.mu.Lock()
		if p.heard == nil {
			p.heard = make(map[string]netip.AddrPort)
		}
		if p.heardAt == nil {
			p.heardAt = make(map[string]time.Time)
		}
		id := hex.EncodeToString(m.SenderPub[:])
		p.heard[id] = from
		p.heardAt[id] = time.Now()
		// It is probing us now: probing back now is what opens both NATs, so
		// a peer in backoff is searched for eagerly again.
		if p.misses[id] > 0 {
			delete(p.misses, id)
			delete(p.lastRound, id)
		}
		p.mu.Unlock()
	}

	// At most so many pongs to one source (bounds.go): a captured ping
	// replayed from a spoofed address would otherwise make us answer the
	// spoofed one as often as the replays came.
	p.mu.Lock()
	ok := p.allowPong(from, time.Now())
	p.mu.Unlock()
	if !ok {
		return
	}
	pkt, err := EncodePong(p.key, p.selfPriv, m.TxID, from)
	if err != nil {
		return
	}
	_ = p.send(pkt, from)
}

// Heard is where a peer's packets have arrived from, if anywhere.
//
// Offered alongside the addresses a peer announces, so a peer that announces
// none is still reachable once it has said anything at all.
func (p *Prober) Heard(peerID string) (netip.AddrPort, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.heard[peerID]
	return a, ok
}

// HeardSince reports a probe from a peer at or after t: it is out there
// looking for us, whatever the bus says.
func (p *Prober) HeardSince(peerID string, t time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	at, ok := p.heardAt[peerID]
	return ok && !at.Before(t)
}

// HandlePong records a working path and our reflexive address.
func (p *Prober) HandlePong(m *Message, from netip.AddrPort, now time.Time) (peerID string, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	pr, known := p.pending[m.TxID]
	if !known {
		// Unsolicited or already expired. Not an error — a late pong for a
		// probe we gave up on looks exactly like this.
		return "", false
	}

	// The pong must come from the device we probed.
	//
	// Matching on the transaction id alone is not enough, and the way it fails
	// is spectacular: probe one of our OWN addresses and our own responder
	// answers, in about a millisecond. That beats every real path, so it is
	// selected, and WireGuard then sends the peer's handshakes to this machine
	// — which reports them as "Received invalid initiation" and never connects.
	// Observed in the field: a peer sat at "no handshake" with 32 KB sent and
	// nothing received, its selected path a 1ms route to ourselves.
	//
	// SECURITY.md notes that disco authenticates mesh membership rather than
	// device identity. This closes that for path selection specifically: a
	// member can no longer answer for another member, by accident or design.
	if hex.EncodeToString(m.SenderPub[:]) != pr.peerID {
		return "", false
	}
	delete(p.pending, m.TxID)
	delete(p.misses, pr.peerID) // found: the next search starts eager

	// Record where the peer saw us. This is reflexive discovery: with several
	// peers we get several independent vantage points and need no STUN server.
	if usableReflexive(m.Observed) {
		if e := p.reflexive[m.Observed]; e != nil {
			e.last = now
			e.by[pr.peerID] = now
		} else if len(p.reflexive) < MaxReflexive {
			// Who saw it, not just when. Two peers agreeing on an address means
			// the NAT maps this socket the same way for everybody, so the
			// address is worth announcing. Two peers disagreeing means it does
			// not, and neither address generalises — see Reflexive.
			p.reflexive[m.Observed] = &reflexObs{
				last: now,
				by:   map[string]time.Time{pr.peerID: now},
			}
		}
	}

	// Credit the address the pong arrived from, which may differ from the one
	// we probed if the peer is behind a NAT that rewrote it.
	byAddr := p.paths[pr.peerID]
	if byAddr == nil {
		byAddr = make(map[netip.AddrPort]*Path)
		p.paths[pr.peerID] = byAddr
	}
	path := byAddr[from]
	if path == nil {
		path = &Path{Addr: from}
		byAddr[from] = path
	}
	path.RTT = now.Sub(pr.sentAt)
	path.LastPong = now

	return pr.peerID, true
}

// usableReflexive reports whether an address a peer claims to have observed us
// at is worth remembering.
//
// Whatever a pong says used to be stored and then advertised to every other
// peer as somewhere we can be reached. The pong is authenticated as coming from
// a mesh member, which is all disco can currently prove (Phase 4), so a hostile
// member could seed us with addresses of its choosing: at best our announces
// then advertise places we are not, at worst they name a third party and every
// honest peer probes it — a small reflector aimed by somebody else.
//
// This does not make the value trustworthy; it makes it plausible. An address
// that could not be an external view of this device is refused, which is cheap
// and removes the arbitrary-target case. Believing the rest is what Phase 4's
// per-device disco authentication is for.
func usableReflexive(ap netip.AddrPort) bool {
	if !ap.IsValid() || ap.Port() == 0 {
		return false
	}
	a := ap.Addr().Unmap()
	switch {
	case a.IsUnspecified(), a.IsLoopback(), a.IsMulticast(),
		a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		// None of these can be how anybody outside reaches us, and loopback
		// would aim a probe at the prober.
		return false
	}
	// Private and CGNAT addresses are kept deliberately: a peer on the same LAN
	// observes us at a private address, and that is the single most useful
	// candidate we ever collect (see candidates()).
	return true
}

// NeedsProbe reports whether a peer should be probed now: either it has no
// working path, or its best one is due for renewal before it expires.
//
// A peer with no working path is searched for every ProbeInterval at first,
// then less and less often while nothing answers (searchEvery), down to one
// round every ProbeBackoffMax. It used to be every 3 s for as long as the peer
// stayed relayed: on 2026-11-08 a phone on a carrier that maps a new port per
// destination was probed, and probed back, every 3 s all day for paths that
// could never form, which on a phone is the radio woken every 3 s.
//
// A working path to an idle peer is renewed every PathRefreshIdle instead.
func (p *Prober) NeedsProbe(peerID string, now time.Time) bool {
	best, ok := p.Best(peerID, now)
	p.mu.Lock()
	defer p.mu.Unlock()
	if ok {
		if p.idle[peerID] {
			return now.Sub(best.LastPong) >= PathRefreshIdle
		}
		return now.Sub(best.LastPong) >= PathRefresh
	}
	last, probed := p.lastRound[peerID]
	return !probed || now.Sub(last) >= searchEvery(p.misses[peerID])
}

// searchEvery is how long to wait between rounds for a peer that has not
// answered misses rounds in a row: ProbeInterval for the first
// ProbeEagerRounds, then doubling, up to ProbeBackoffMax.
func searchEvery(misses int) time.Duration {
	if misses < ProbeEagerRounds {
		return ProbeInterval
	}
	d := ProbeInterval
	for i := ProbeEagerRounds; i <= misses && d < ProbeBackoffMax; i++ {
		d *= 2
	}
	return min(d, ProbeBackoffMax)
}

// ResetSearch makes the next round for a peer immediate and eager again:
// something changed that could make a path work where it did not (it
// announced new endpoints, its probes reached us, we moved). Every peer when
// peerID is "".
func (p *Prober) ResetSearch(peerID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if peerID == "" {
		p.misses = nil
		p.lastRound = nil
		return
	}
	delete(p.misses, peerID)
	delete(p.lastRound, peerID)
}

// SetIdle says whether a peer's tunnel is carrying traffic. An idle peer's
// working path is trusted for PathFreshIdle and renewed every PathRefreshIdle.
// When traffic starts again the path is due at once, and keeps the longer
// trust for PathWake while that probe is out.
func (p *Prober) SetIdle(peerID string, idle bool, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if idle == p.idle[peerID] {
		return
	}
	if p.idle == nil {
		p.idle = make(map[string]bool)
		p.woke = make(map[string]time.Time)
	}
	if idle {
		p.idle[peerID] = true
		delete(p.woke, peerID)
		return
	}
	delete(p.idle, peerID)
	p.woke[peerID] = now
}

// trustLocked is how long a pong from a peer is believed. Caller holds p.mu.
func (p *Prober) trustLocked(peerID string, now time.Time) time.Duration {
	if p.idle[peerID] {
		return PathFreshIdle
	}
	if at, ok := p.woke[peerID]; ok && now.Sub(at) < PathWake {
		return PathFreshIdle
	}
	return PathFresh
}

// Fresh reports whether a path to a peer has answered recently enough to
// trust.
func (p *Prober) Fresh(peerID string, path Path, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return path.freshWithin(now, p.trustLocked(peerID, now))
}

// Best returns the preferred working path for a peer.
//
// Sticky: once a path is in use it is kept while it still works, unless a
// challenger is decisively better. Re-racing every call makes near-equal paths
// alternate, and every alternation rewrites WireGuard's endpoint for that peer.
func (p *Prober) Best(peerID string, now time.Time) (Path, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	trust := p.trustLocked(peerID, now)
	var cand Path
	found := false
	for _, path := range p.paths[peerID] {
		if !path.freshWithin(now, trust) {
			continue
		}
		if !found || better(*path, cand) {
			cand, found = *path, true
		}
	}
	if !found {
		delete(p.selected, peerID)
		return Path{}, false
	}

	// Stay where we are unless the challenger clearly beats it.
	if cur, ok := p.paths[peerID][p.selected[peerID]]; ok && cur.freshWithin(now, trust) {
		if !decisivelyBetter(cand, *cur) {
			return *cur, true
		}
	}
	p.selected[peerID] = cand.Addr
	return cand, true
}

// decisivelyBetter reports whether a challenger justifies abandoning a working
// path.
//
// A change of address family always does: IPv6 means no NAT to traverse, which
// is worth more than any latency difference. Within a family, the challenger
// must beat the incumbent by SwitchMargin rather than merely by a hair.
func decisivelyBetter(cand, cur Path) bool {
	c6 := cand.Addr.Addr().Is6() && !cand.Addr.Addr().Is4In6()
	u6 := cur.Addr.Addr().Is6() && !cur.Addr.Addr().Is4In6()
	if c6 != u6 {
		return c6
	}
	return cand.RTT+SwitchMargin < cur.RTT
}

// Paths returns every known path for a peer, for diagnostics.
func (p *Prober) Paths(peerID string) []Path {
	p.mu.Lock()
	defer p.mu.Unlock()

	out := make([]Path, 0, len(p.paths[peerID]))
	for _, path := range p.paths[peerID] {
		out = append(out, *path)
	}
	return out
}

// NoteReflexive records an address something outside reported seeing us at,
// when it did not arrive on a pong.
//
// A relay is the case this exists for. It is outside the NAT by definition and
// has `from` on every frame, and a device can talk to a blind one without being
// a member of anything — so this is how a mesh whose every member sits behind
// one router learns its own external address at all. See internal/relay/
// observed.go.
//
// observer names who said it, and is kept for the same reason a peer id is: two
// vantage points agreeing is what distinguishes an address that generalises
// from one that is only true for whoever reported it. A relay counts as one
// vantage point, no more — see Reflexive, which keeps a single uncorroborated
// observation rather than discarding it.
func (p *Prober) NoteReflexive(ap netip.AddrPort, observer string, now time.Time) {
	if !usableReflexive(ap) || observer == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.reflexive[ap]; e != nil {
		e.last = now
		e.by[observer] = now
		return
	}
	if len(p.reflexive) >= MaxReflexive {
		return
	}
	p.reflexive[ap] = &reflexObs{last: now, by: map[string]time.Time{observer: now}}
}

// reflexObs is one reflexive address and the peers that reported it.
type reflexObs struct {
	last time.Time
	by   map[string]time.Time
}

// reflexiveTTL is how long a peer's observation of our address counts.
const reflexiveTTL = 10 * time.Minute

// ForgetReflexive drops every address peers have reported for us.
//
// For when our own socket moved to a new port: what peers observed was the
// old one, and announcing it would send them to a translation that no longer
// leads here. They report the new one at their next probe.
func (p *Prober) ForgetReflexive() {
	p.mu.Lock()
	p.reflexive = map[netip.AddrPort]*reflexObs{}
	p.mu.Unlock()
}

// Reflexive returns the self-addresses peers have reported, best corroborated
// first, and drops addresses that peers disagree about.
//
// Actually sorted, which it was not: it returned them in map order, so the set
// arrived in a different order every call. The caller announces the first few
// and drops the rest, which turned "which of our addresses do peers learn" into
// a coin flip re-tossed every announce — a peer could see an address once and
// never again while nothing had changed.
func (p *Prober) Reflexive(now time.Time) []netip.AddrPort {
	p.mu.Lock()
	defer p.mu.Unlock()

	type entry struct {
		addr netip.AddrPort
		seen time.Time
		by   int
	}
	found := make([]entry, 0, len(p.reflexive))
	observers := map[string]bool{}
	for addr, e := range p.reflexive {
		if now.Sub(e.last) >= reflexiveTTL {
			continue
		}
		fresh := 0
		for peer, at := range e.by {
			if now.Sub(at) < reflexiveTTL {
				fresh++
				observers[peer] = true
			}
		}
		if fresh > 0 {
			found = append(found, entry{addr, e.last, fresh})
		}
	}

	// Do the peers agree about where we are?
	//
	// On a NAT that maps this socket the same way for every destination, they
	// do, and the address is genuinely public — announce it. On one that maps
	// per destination, each peer reports a different port, and *none* of those
	// addresses works for anybody but its observer. Announcing them anyway is
	// how a node comes to advertise an address that is not reliably its own,
	// which is worse than advertising nothing: peers probe it, something else
	// answers or nothing does, and the path flaps.
	//
	// Observed in the field — two machines behind one home NAT announcing the
	// same external address, only one of them ever actually behind it, and a
	// phone alternating between a direct path and a relay every few minutes
	// (docs/two-nodes-one-address.md).
	//
	// Disagreement needs at least two vantage points to detect. With one peer
	// there is nothing to compare against, so a single observation is kept:
	// unverified, but no worse than having no candidate at all.
	if len(observers) > 1 && len(found) > 1 {
		corroborated := found[:0]
		for _, e := range found {
			if e.by > 1 {
				corroborated = append(corroborated, e)
			}
		}
		found = corroborated
	}

	// Ties broken on the address so the order is total: several peers observing
	// us at the same moment is normal, and two addresses that swap places are
	// the thing this is here to stop.
	sort.Slice(found, func(i, j int) bool {
		if found[i].by != found[j].by {
			return found[i].by > found[j].by // best corroborated first
		}
		if !found[i].seen.Equal(found[j].seen) {
			return found[i].seen.After(found[j].seen)
		}
		return found[i].addr.String() < found[j].addr.String()
	})

	out := make([]netip.AddrPort, 0, len(found))
	for _, e := range found {
		out = append(out, e.addr)
	}
	return out
}

// Forget drops a peer's path state, e.g. on revocation.
func (p *Prober) Forget(peerID string) {
	p.mu.Lock()
	delete(p.paths, peerID)
	delete(p.selected, peerID)
	delete(p.idle, peerID)
	delete(p.woke, peerID)
	p.mu.Unlock()
}

// expire discards probes that were never answered.
func (p *Prober) expire(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for tx, pr := range p.pending {
		if now.Sub(pr.sentAt) > ProbeTimeout {
			delete(p.pending, tx)
		}
	}
}

// better ranks two working paths.
//
// Prefer IPv6: where both ends have global v6 there is no NAT at all, only
// filtering, which a single outbound packet solves. Otherwise prefer lower RTT.
// Tailscale scores this way for the same reason.
func better(a, b Path) bool {
	a6, b6 := a.Addr.Addr().Is6() && !a.Addr.Addr().Is4In6(), b.Addr.Addr().Is6() && !b.Addr.Addr().Is4In6()
	if a6 != b6 {
		return a6
	}
	return a.RTT < b.RTT
}

// hasFreshLocked reports a fresh path to a peer. Caller holds p.mu.
func (p *Prober) hasFreshLocked(peerID string, now time.Time) bool {
	trust := p.trustLocked(peerID, now)
	for _, path := range p.paths[peerID] {
		if path.freshWithin(now, trust) {
			return true
		}
	}
	return false
}
