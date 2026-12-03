package mesh

import (
	"bytes"
	"crypto/sha256"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/vpavlin/shrooms/internal/relay"
	"github.com/vpavlin/shrooms/internal/wg"
)

// Blind relays found through service discovery (ADR-090).
//
// Configured and advised relays are on a list every member shares, so both ends
// of a pair work down the same list and meet at the same relay without saying
// so. A discovered relay is on nobody's list: lookups return different subsets
// to different devices, and most of them return nothing. So here the receiver
// decides. A device that needs a relay names one in its announce; a peer with
// no direct path to it registers at that relay too and tunnels to the device's
// handle there. To reach a peer that names none, a device uses its own named
// relay, where that peer registers because the device named it.

// Discover modes, from relay_discover.
const (
	discoverAuto = ""     // when nothing else gives this mesh a relay
	discoverOnly = "only" // discovered relays and nothing else, for testing
	discoverOff  = "off"
)

// maxDiscoveryRegistrations bounds the relays this device occupies for
// discovery: its own named relay and the ones named by peers it can only reach
// through theirs. Counted apart from maxRelayRegistrations, which is about a
// shared list.
const maxDiscoveryRegistrations = 4

func (m *Mesh) discoverMode() string { return m.cfg.RelayDiscover }

// DiscoverMode is relay_discover for this mesh, for status.
func (m *Mesh) DiscoverMode() string { return m.discoverMode() }

// NamedRelay is the relay this device tells its peers to reach it through,
// and whether it answers, for status.
func (m *Mesh) NamedRelay(now time.Time) (netip.AddrPort, bool) { return m.namedRelay(now) }

// RelaysNamedByPeers lists, as "peer relay", the relays this mesh's peers
// named, for status: where a peer without a direct path is reached.
func (m *Mesh) RelaysNamedByPeers(now time.Time) []string {
	if m.roster == nil {
		return nil
	}
	var out []string
	for _, p := range m.roster.Current(now) {
		if len(p.BlindRelays) > 0 {
			out = append(out, p.Name+" "+p.BlindRelays[0].String())
		}
	}
	return out
}

// SetFoundRelays records the relays this device's own lookups returned, most
// recent first. Called by the daemon's lookup loop; an empty list keeps what is
// held, because a lookup that finds nothing says nothing about the relays it
// found before (most lookups for a sparse service find nothing).
func (m *Mesh) SetFoundRelays(addrs []netip.AddrPort) {
	if len(addrs) == 0 {
		return
	}
	targets := make([]relayTarget, 0, len(addrs))
	for _, ap := range addrs {
		if !publicAddr(ap.Addr()) || hasRelay(targets, ap) {
			continue
		}
		targets = append(targets, m.openTarget(ap))
	}
	prev := m.found.Load()
	if prev != nil && slices.EqualFunc(*prev, targets, func(a, b relayTarget) bool { return a.addr == b.addr }) {
		return
	}
	m.found.Store(&targets)
	m.log.Info("relays found through service discovery", "relays", addrsOf(targets))
	m.requestResync()
}

// FoundRelays are the relays this device's own lookups returned.
func (m *Mesh) FoundRelays() []netip.AddrPort {
	f := m.found.Load()
	if f == nil {
		return nil
	}
	return addrsOf(*f)
}

// WantsRelayLookup reports whether this mesh should look relays up now: it
// allows discovery and has no relay it could use otherwise, and its own named
// relay is not answering.
func (m *Mesh) WantsRelayLookup(now time.Time) bool {
	switch m.discoverMode() {
	case discoverOff:
		return false
	case discoverAuto:
		if len(m.allRelays()) > 0 || m.discoveredRelay(now).ok {
			return false
		}
	}
	_, live := m.namedRelay(now)
	return !live
}

// openTarget is how to speak to a discovered relay: as a stranger's, open,
// with tags for handles. Only open relays advertise (relaydisco.Data.Open).
func (m *Mesh) openTarget(ap netip.AddrPort) relayTarget {
	t := relayTarget{addr: ap, key: relay.OpenKey(), blind: true}
	// ParseEndpoint rebuilds relay endpoints from strings, and needs to know
	// how to speak to this one; without it the relay's frames are dropped.
	if m.dev != nil {
		m.dev.Bind.SetRelayIdentityFor(ap, t.key, m.handleFor(t, m.st.Identity.WGPub))
	}
	return t
}

// candidateRelays are the discovered relays this device could name: its own
// lookups first, then the ones its peers announce, so a device that never
// looked anything up (a phone) still has some.
func (m *Mesh) candidateRelays(now time.Time) []netip.AddrPort {
	if m.discoverMode() == discoverOff {
		return nil
	}
	out := m.FoundRelays()
	if m.roster == nil {
		return out
	}
	for _, p := range m.roster.Current(now) {
		for _, ap := range p.BlindRelays {
			if !slices.Contains(out, ap) {
				out = append(out, ap)
			}
		}
	}
	return out
}

// namedRelay is the relay this device is reachable through, and whether it
// has answered a challenge recently.
//
// Kept while it answers, whatever later lookups rank first: moving costs every
// peer a re-registration. Otherwise the live candidate that ranks first by
// H(device id ‖ relay), which spreads devices across the relays there are
// (each relay limits what it carries per mesh); with none live, the untried one
// that ranks first, so that registering there can make it live.
func (m *Mesh) namedRelay(now time.Time) (netip.AddrPort, bool) {
	cands := m.candidateRelays(now)
	if len(cands) == 0 {
		return netip.AddrPort{}, false
	}
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	isLive := func(ap netip.AddrPort) bool {
		seen, ok := m.relayLive[ap]
		return ok && now.Sub(seen) < RelayLiveFor
	}
	if m.named.IsValid() && slices.Contains(cands, m.named) && isLive(m.named) {
		return m.named, true
	}
	self := m.st.Identity.DevicePub
	rank := func(ap netip.AddrPort) []byte {
		h := sha256.New()
		h.Write(self)
		h.Write([]byte(ap.String()))
		return h.Sum(nil)
	}
	slices.SortFunc(cands, func(a, b netip.AddrPort) int { return bytes.Compare(rank(a), rank(b)) })
	for _, ap := range cands {
		if isLive(ap) {
			m.named = ap
			return ap, true
		}
	}
	m.named = cands[0]
	return cands[0], false
}

// AnnouncedBlindRelays is what goes in this device's announce: its named relay,
// then up to two other candidates that answered us, so the mesh can use them.
// Only live relays: a peer registers with the first on our say-so.
func (m *Mesh) AnnouncedBlindRelays(now time.Time) []string {
	named, live := m.namedRelay(now)
	if !live {
		return nil
	}
	out := []string{named.String()}
	m.relayMu.Lock()
	defer m.relayMu.Unlock()
	for _, ap := range m.candidateRelays(now) {
		if len(out) == maxNamedRelays {
			break
		}
		if seen, ok := m.relayLive[ap]; ok && now.Sub(seen) < RelayLiveFor && ap != named {
			out = append(out, ap.String())
		}
	}
	return out
}

// discoveryTargets are the discovered relays to be registered with: our named
// relay, and the first relay named by each peer we have no direct path to.
func (m *Mesh) discoveryTargets(now time.Time) []relayTarget {
	if m.discoverMode() == discoverOff {
		return nil
	}
	var out []relayTarget
	if named, _ := m.namedRelay(now); named.IsValid() {
		out = append(out, m.openTarget(named))
	}
	if m.roster == nil {
		return out
	}
	for _, p := range m.roster.Current(now) {
		if len(out) >= maxDiscoveryRegistrations {
			break
		}
		if len(p.BlindRelays) == 0 || hasBest(m, p.ID(), now) || hasRelay(out, p.BlindRelays[0]) {
			continue
		}
		out = append(out, m.openTarget(p.BlindRelays[0]))
	}
	return out
}

// discoveredTarget is a discovered relay at addr, if this device has any
// reason to speak to it: one it found, one a peer named or shared. Frames from
// anywhere else are not answered, as for targetFor.
//
// Read from discKnown, which registerWithRelay refreshes every probe tick:
// this runs for every frame a relay sends, and walking the roster there would
// cost a lock and a copy per packet.
func (m *Mesh) discoveredTarget(addr netip.AddrPort) (relayTarget, bool) {
	if known := m.discKnown.Load(); known != nil && slices.Contains(*known, addr) {
		return relayTarget{addr: addr, key: relay.OpenKey(), blind: true}, true
	}
	return relayTarget{}, false
}

// refreshDiscKnown records every discovered relay this device may speak to.
func (m *Mesh) refreshDiscKnown(now time.Time, disc []relayTarget) {
	known := m.candidateRelays(now)
	for _, t := range disc {
		if !slices.Contains(known, t.addr) {
			known = append(known, t.addr)
		}
	}
	m.discKnown.Store(&known)
}

// viaDiscoveredRelay routes to a peer with no direct path through a discovered
// relay, and reports whether it did.
//
// The relay the peer named comes first, ahead of any relay on the shared list:
// the receiver decides, because it is registered there and maybe nowhere
// else (with relay_discover = "only", deliberately so). Our own named relay is
// used only when nothing else would carry the peer (useOurs); the peer
// registers there because we named it.
func (m *Mesh) viaDiscoveredRelay(p PeerInfo, now time.Time, useOurs bool, peer *wg.Peer) bool {
	if m.discoverMode() == discoverOff {
		return false
	}
	var t relayTarget
	switch named, live := m.namedRelay(now); {
	case len(p.BlindRelays) > 0:
		t = m.openTarget(p.BlindRelays[0])
	case useOurs && live:
		t = m.openTarget(named)
	default:
		return false
	}
	peer.RelayVia = wg.NewRelayEndpoint(t.key, t.addr,
		m.handleFor(t, m.st.Identity.WGPub), m.handleFor(t, p.WGPub))
	return true
}

func addrsOf(ts []relayTarget) []netip.AddrPort {
	out := make([]netip.AddrPort, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.addr)
	}
	return out
}

func targetsKey(ts []relayTarget) string {
	var b strings.Builder
	for _, t := range ts {
		b.WriteString(t.addr.String())
		b.WriteByte(',')
	}
	return b.String()
}
