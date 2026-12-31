package mesh

import (
	"sync"
	"time"

	"github.com/vpavlin/shrooms/internal/wg"
)

// IdleAfter is how long a tunnel must carry nothing but its own upkeep before
// its peer counts as idle, and its path is renewed at the idle pace
// (disco.PathRefreshIdle).
const IdleAfter = 30 * time.Second

// What a tunnel sends with nobody using it, in WireGuard's byte counters: a
// keepalive each way, and every two minutes a handshake with the keepalive
// that confirms it. Anything more in one tick is somebody's traffic.
const (
	upkeepBytes    = 2 * 32
	handshakeBytes = 148 + 92 + 32
)

// activity tells idle tunnels from used ones, from the byte counters the probe
// tick already reads.
type activity struct {
	mu   sync.Mutex
	seen map[string]*activitySample
}

type activitySample struct {
	rx, tx    uint64
	handshake time.Time
	active    time.Time // the last tick that carried traffic
}

func newActivity() *activity { return &activity{seen: make(map[string]*activitySample)} }

// observe records a reading and reports whether the peer is idle.
//
// A peer starts out active: a tunnel just configured is about to be used, or
// is still being found, and both want the eager pace.
func (a *activity) observe(id string, st wg.PeerStat, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()

	s, ok := a.seen[id]
	if !ok {
		a.seen[id] = &activitySample{rx: st.RxBytes, tx: st.TxBytes, handshake: st.LastHandshake, active: now}
		return false
	}
	allowed := uint64(upkeepBytes)
	if st.LastHandshake.After(s.handshake) {
		allowed += handshakeBytes
	}
	// Counters that went backwards are a reconfigured peer: not idle.
	if st.RxBytes < s.rx || st.TxBytes < s.tx ||
		(st.RxBytes-s.rx)+(st.TxBytes-s.tx) > allowed {
		s.active = now
	}
	s.rx, s.tx, s.handshake = st.RxBytes, st.TxBytes, st.LastHandshake
	return now.Sub(s.active) >= IdleAfter
}

func (a *activity) forget(id string) {
	if a == nil {
		return // a Mesh built by a test, without New
	}
	a.mu.Lock()
	delete(a.seen, id)
	a.mu.Unlock()
}

// noteActivity tells the prober which peers' tunnels are idle, from the tick's
// read of the data plane.
//
// A member relay is idle only when every peer is: what it carries for us is
// counted on the peers it carries it to, not on its own tunnel, and a relay in
// use must be found dead at the eager pace.
func (m *Mesh) noteActivity(stats map[string]wg.PeerStat, now time.Time) {
	peers := m.roster.Peers()
	idle := make(map[string]bool, len(peers))
	anyActive := false
	for _, p := range peers {
		st, ok := stats[p.WGPub.String()]
		if !ok {
			// Not in the data plane: nothing to renew, and nothing to count.
			m.activity.forget(p.ID())
			continue
		}
		idle[p.ID()] = m.activity.observe(p.ID(), st, now)
		if !idle[p.ID()] {
			anyActive = true
		}
	}
	for _, p := range peers {
		is, ok := idle[p.ID()]
		m.prober.SetIdle(p.ID(), ok && is && !(p.Relay && anyActive), now)
	}
}
