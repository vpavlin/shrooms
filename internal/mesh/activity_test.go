package mesh

import (
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/wg"
)

// feed gives a tracker one reading per probe tick and returns what
// it said last. step returns the bytes and handshake to add on tick i.
func feed(a *activity, start time.Time, ticks int, step func(i int) (rx, tx uint64, handshake bool)) (idle bool, now time.Time) {
	st := wg.PeerStat{LastHandshake: start}
	now = start
	idle = a.observe("peer", st, now)
	for i := 1; i <= ticks; i++ {
		now = now.Add(3 * time.Second)
		rx, tx, hs := step(i)
		st.RxBytes += rx
		st.TxBytes += tx
		if hs {
			st.LastHandshake = now
		}
		idle = a.observe("peer", st, now)
	}
	return idle, now
}

func TestNewPeerStartsActive(t *testing.T) {
	a := newActivity()
	if a.observe("peer", wg.PeerStat{}, time.Now()) {
		t.Error("a peer seen for the first time was called idle")
	}
}

// Keepalives both ways and a rekey are what an unused tunnel sends.
func TestKeepalivesAndRekeysAreIdle(t *testing.T) {
	a := newActivity()
	idle, _ := feed(a, time.Now(), 80, func(i int) (uint64, uint64, bool) {
		switch {
		case i%40 == 0: // a handshake and the keepalive that confirms it
			return 92, 148 + 32, true
		case i%8 == 0: // a keepalive each way in one tick
			return 32, 32, false
		}
		return 0, 0, false
	})
	if !idle {
		t.Error("a tunnel carrying only keepalives and rekeys was called active")
	}
}

func TestIdleOnlyAfterIdleAfter(t *testing.T) {
	a := newActivity()
	quiet := func(int) (uint64, uint64, bool) { return 0, 0, false }
	if idle, _ := feed(a, time.Now(), int(IdleAfter/(3*time.Second))-1, quiet); idle {
		t.Errorf("idle before %s had passed", IdleAfter)
	}
	a = newActivity()
	if idle, _ := feed(a, time.Now(), int(IdleAfter/(3*time.Second)), quiet); !idle {
		t.Errorf("not idle after %s of nothing", IdleAfter)
	}
}

// One small packet is traffic: the smallest thing a person sends through a
// tunnel is bigger than both keepalives together.
func TestOnePacketWakesAnIdlePeer(t *testing.T) {
	a := newActivity()
	start := time.Now()
	idle, now := feed(a, start, 20, func(int) (uint64, uint64, bool) { return 0, 0, false })
	if !idle {
		t.Fatal("not idle after a minute of nothing")
	}
	st := wg.PeerStat{LastHandshake: start, TxBytes: 92} // one TCP SYN over IPv6
	if a.observe("peer", st, now.Add(3*time.Second)) {
		t.Error("a packet sent to an idle peer left it idle")
	}
}

// A reconfigured peer's counters start again from zero.
func TestCountersGoingBackwardsAreNotIdle(t *testing.T) {
	a := newActivity()
	start := time.Now()
	a.observe("peer", wg.PeerStat{RxBytes: 5000, TxBytes: 5000}, start)
	later := start.Add(2 * IdleAfter)
	if a.observe("peer", wg.PeerStat{}, later) {
		t.Error("counters that went backwards were read as an idle tunnel")
	}
}
