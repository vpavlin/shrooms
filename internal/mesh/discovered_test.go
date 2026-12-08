package mesh

import (
	"log/slog"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/disco"
	"github.com/vpavlin/shrooms/internal/identity"
	"github.com/vpavlin/shrooms/internal/relay"
	"github.com/vpavlin/shrooms/internal/state"
	"github.com/vpavlin/shrooms/internal/wg"
)

// discoMesh is a mesh with an identity, a roster and no relays at all, in the
// given relay_discover mode.
func discoMesh(t *testing.T, mode string) *Mesh {
	t.Helper()
	nk, _ := identity.NewNetworkKey()
	self, _ := identity.New()
	m := &Mesh{
		nk:     nk,
		log:    slog.New(slog.DiscardHandler),
		st:     &state.State{Identity: self},
		roster: NewRoster(nk, self.DevicePub),
		prober: disco.NewProber(disco.DeriveKey(nk), self.DevicePriv,
			func([]byte, netip.AddrPort) error { return nil }),
		relayKey: relay.DeriveKey(nk),
	}
	m.cfg.RelayDiscover = mode
	return m
}

// A peer with a named relay and candidates, applied to m's roster.
func namingPeer(t *testing.T, m *Mesh, name string, relays ...string) PeerInfo {
	t.Helper()
	id, _ := identity.New()
	a := newAnnounce(t, id, name, nil, 1)
	a.BlindRelays = relays
	p, _ := m.roster.Apply(a, time.Now())
	return p
}

// What a member names is filtered: literal public addresses only, three at
// most. The first is registered with on its say-so.
func TestParseBlindRelaysRefusesWhatIsNotPublic(t *testing.T) {
	got := parseBlindRelays([]string{
		"192.168.1.10:51820", "127.0.0.1:51820", "100.64.1.1:51820", "relay.example.org:51820",
		"203.0.113.10:51820", "203.0.113.10:51820", "198.51.100.7:0",
		"198.51.100.7:51820", "[2a01:4f8::1]:51820", "203.0.113.11:51820",
	})
	want := []netip.AddrPort{
		netip.MustParseAddrPort("203.0.113.10:51820"),
		netip.MustParseAddrPort("198.51.100.7:51820"),
		netip.MustParseAddrPort("[2a01:4f8::1]:51820"),
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// relay_discover = "only" takes the shared list out of the running, so what
// carries traffic is what discovery found.
func TestOnlyModeSelectsNoSharedRelay(t *testing.T) {
	f := newRelayFixture(t)
	if !f.m.selectRelay(f.now).ok {
		t.Fatal("fixture has a live member relay; expected it selected")
	}
	f.m.cfg.RelayDiscover = discoverOnly
	if got := f.m.selectRelay(f.now); got.ok {
		t.Errorf("only mode selected %v", got.addr)
	}
}

// A device names a relay only once it answers, keeps it while it does, and a
// later lookup ranking another first does not move it.
func TestNamedRelayIsKeptWhileLive(t *testing.T) {
	m := discoMesh(t, discoverAuto)
	now := time.Now()
	a := netip.MustParseAddrPort("203.0.113.10:51820")
	b := netip.MustParseAddrPort("198.51.100.7:51820")

	m.SetFoundRelays([]netip.AddrPort{a, b})
	if got := m.AnnouncedBlindRelays(now); got != nil {
		t.Errorf("announced %v before any relay answered", got)
	}
	first, answering := m.namedRelay(now)
	if answering || !first.IsValid() {
		t.Fatalf("named %v live=%v; want an untried one to register with", first, answering)
	}

	live(m, first, now)
	if got, ok := m.namedRelay(now); !ok || got != first {
		t.Fatalf("named %v live=%v; want %v", got, ok, first)
	}
	// Both answer now; whichever ranks first, the named one stays.
	other := a
	if first == a {
		other = b
	}
	live(m, other, now)
	m.SetFoundRelays([]netip.AddrPort{other, first})
	if got, _ := m.namedRelay(now); got != first {
		t.Errorf("moved to %v while %v answered", got, first)
	}
	if got := m.AnnouncedBlindRelays(now); len(got) != 2 || got[0] != first.String() {
		t.Errorf("announced %v; want the named relay first, then the other live one", got)
	}
}

// What a peer shares becomes a candidate: a device that never looked anything
// up (a phone) still finds a relay to name.
func TestPeersCandidatesAreUsable(t *testing.T) {
	m := discoMesh(t, discoverAuto)
	namingPeer(t, m, "laptop", "203.0.113.10:51820", "198.51.100.7:51820")
	got := m.candidateRelays(time.Now())
	if len(got) != 2 {
		t.Fatalf("candidates %v; want the peer's two", got)
	}
	if named, _ := m.namedRelay(time.Now()); !slices.Contains(got, named) {
		t.Errorf("named %v, not one of %v", named, got)
	}
}

// A peer with no direct path that names a relay is reached there, ahead of the
// shared list, and we register there too: its answers come back to our handle
// on that relay, which exists only once we are registered.
func TestPeerNamedRelayIsRegisteredWithAndUsed(t *testing.T) {
	f := newRelayFixture(t)
	m := f.m
	self, _ := identity.New()
	m.st = &state.State{Identity: self}
	m.log = slog.New(slog.DiscardHandler)
	p := namingPeer(t, m, "laptop", "203.0.113.10:51820")
	r := netip.MustParseAddrPort("203.0.113.10:51820")

	if !hasRelay(m.discoveryTargets(f.now), r) {
		t.Errorf("not registering at the relay the peer named")
	}
	var peer wg.Peer
	if !m.viaDiscoveredRelay(p, f.now, false, &peer) {
		t.Fatal("not routed through the relay the peer named")
	}
	if peer.RelayVia == nil || peer.RelayVia.DstToString() == "" {
		t.Fatalf("no relay endpoint set")
	}
	// Off means off: neither registered nor used.
	m.cfg.RelayDiscover = discoverOff
	if len(m.discoveryTargets(f.now)) != 0 || m.viaDiscoveredRelay(p, f.now, true, &wg.Peer{}) {
		t.Error("relay_discover = off still used a discovered relay")
	}
}

// Our own named relay carries a peer that names none only when nothing else
// would: with a shared relay available, the shared list stays in charge.
func TestOwnNamedRelayOnlyWhenNothingElse(t *testing.T) {
	m := discoMesh(t, discoverOnly)
	now := time.Now()
	r := netip.MustParseAddrPort("203.0.113.10:51820")
	m.SetFoundRelays([]netip.AddrPort{r})
	live(m, r, now)
	p := namingPeer(t, m, "k11")
	if m.viaDiscoveredRelay(p, now, false, &wg.Peer{}) {
		t.Error("used our relay although the caller had another")
	}
	if !m.viaDiscoveredRelay(p, now, true, &wg.Peer{}) {
		t.Error("did not use our live named relay for a peer naming none")
	}
}

// Lookups are wanted only when this mesh has nothing else, or is told to use
// discovery alone, and stop once a named relay answers.
func TestWantsRelayLookup(t *testing.T) {
	f := newRelayFixture(t) // a live member relay in the roster
	self, _ := identity.New()
	f.m.st = &state.State{Identity: self}
	if f.m.WantsRelayLookup(f.now) {
		t.Error("auto mode looks up while a member relay is available")
	}
	f.m.cfg.RelayDiscover = discoverOnly
	if !f.m.WantsRelayLookup(f.now) {
		t.Error("only mode does not look up")
	}
	r := netip.MustParseAddrPort("203.0.113.10:51820")
	f.m.log = slog.New(slog.DiscardHandler)
	f.m.SetFoundRelays([]netip.AddrPort{r})
	live(f.m, r, f.now)
	if f.m.WantsRelayLookup(f.now) {
		t.Error("still looking up with a live named relay")
	}
}
