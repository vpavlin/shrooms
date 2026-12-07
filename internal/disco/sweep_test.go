package disco

import (
	"crypto/ed25519"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// A working path is refreshed on its own; the other candidates are probed only
// when there is no working path, and once per SweepEvery. Every candidate on
// every refresh cost a phone about half its traffic (2026-12-07).
func TestRefreshPingsOnlyTheWorkingPath(t *testing.T) {
	key := testKey(t)
	f := newFakeNet()
	good := netip.MustParseAddrPort("10.0.0.2:51820")
	dead := []netip.AddrPort{
		netip.MustParseAddrPort("192.0.2.1:51820"),
		netip.MustParseAddrPort("192.0.2.2:51820"),
		netip.MustParseAddrPort("192.0.2.3:51820"),
	}
	for _, d := range dead {
		f.drops[d] = true
	}
	_, peerID := newTestProber(t, key, f, good)

	self := netip.MustParseAddrPort("10.0.0.1:51820")
	var mu sync.Mutex
	sent := map[netip.AddrPort]int{}
	forward := f.sendFrom(self)
	_, priv, _ := ed25519.GenerateKey(nil)
	p := NewProber(key, priv, func(pkt []byte, to netip.AddrPort) error {
		if m, err := Decode(key, pkt); err == nil && m.Type == TypePing {
			mu.Lock()
			sent[to]++
			mu.Unlock()
		}
		return forward(pkt, to)
	})
	f.mu.Lock()
	f.deliver[self] = func(pkt []byte, from netip.AddrPort) {
		if m, err := Decode(key, pkt); err == nil && m.Type == TypePong {
			p.HandlePong(m, from, time.Now())
		}
	}
	f.mu.Unlock()

	cands := append([]netip.AddrPort{good}, dead...)
	count := func() (g, d int) {
		mu.Lock()
		defer mu.Unlock()
		g = sent[good]
		for _, a := range dead {
			d += sent[a]
		}
		return
	}

	now := time.Now()
	p.Probe(peerID, cands, now)
	if _, ok := p.Best(peerID, time.Now()); !ok {
		t.Fatal("no working path after the first round")
	}
	if g, d := count(); g != 1 || d != 3 {
		t.Fatalf("first round pinged good %d, dead %d; want every candidate once", g, d)
	}

	// A refresh, well inside SweepEvery: the working path alone.
	p.Probe(peerID, cands, now.Add(PathRefresh+ProbeFloor))
	if g, d := count(); g != 2 || d != 3 {
		t.Errorf("refresh pinged good %d, dead %d; want only the working path", g, d)
	}

	// After SweepEvery every candidate again, to notice a better path.
	p.Probe(peerID, cands, now.Add(SweepEvery+ProbeFloor))
	if g, d := count(); d != 6 {
		t.Errorf("sweep pinged good %d, dead %d; want all candidates again", g, d)
	}
}
