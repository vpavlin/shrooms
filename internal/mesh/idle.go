package mesh

import "time"

// An idle phone (ADR-092).
//
// With the screen off and nothing using the mesh, almost everything a node
// does on its own is for nobody: per-peer keepalives every 25 s, probing every
// 3 s, an announce every 45 s. On a phone each of those wakes the cellular
// radio for seconds, and measured on 2026-12-10 Shrooms still kept it awake for
// 2 h 54 min of 13 h on battery, more than any other app.
//
// Idle stops them. What stays:
//   - the relay registration, renewed every RelayRefresh. It keeps a pinhole
//     open to the relay, so the phone stays reachable through it;
//   - an announce every IdleAnnounceInterval, so peers keep the phone's
//     entry (they forget it only after ForgetAfter) and see it is alive;
//   - receiving: the rendezvous node is not touched here.
//
// The caller decides when (mobile's idle watcher); the mesh only obeys.
// Waking restores everything at once: keepalives through a resync, an
// announce, and probing on the next tick.

// IdleAnnounceInterval is how often an idle node announces. Well inside
// ForgetAfter, so peers keep it configured, and long enough that the radio
// mostly sleeps.
const IdleAnnounceInterval = 10 * time.Minute

// SetIdle puts the mesh into idle or takes it out. Safe from any goroutine.
func (m *Mesh) SetIdle(on bool) {
	if m.idle.Swap(on) == on {
		return
	}
	m.log.Info("idle", "on", on)
	// Keepalives are part of each peer's WireGuard config.
	m.requestResync()
	if !on {
		m.requestAnnounce()
	}
}

// Idle reports whether the mesh is idle.
func (m *Mesh) Idle() bool { return m.idle.Load() }

// keepalive is the persistent keepalive to configure for each peer now.
func (m *Mesh) keepalive() int {
	if m.idle.Load() {
		return 0
	}
	return Keepalive
}
