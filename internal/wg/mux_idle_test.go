package wg

import (
	"sync/atomic"
	"testing"
	"time"
)

// ADR-092: a sleeping mux wakes on the first packet, once, and records it.
func TestMuxWakesOnceOnTraffic(t *testing.T) {
	m := &Mux{done: make(chan struct{})}
	if !m.LastActive().IsZero() {
		t.Fatal("a new mux has activity")
	}
	var woke atomic.Int32
	m.Sleep(func() { woke.Add(1) })
	m.touch()
	m.touch()
	deadline := time.Now().Add(time.Second)
	for woke.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if n := woke.Load(); n != 1 {
		t.Fatalf("woke %d times, want 1", n)
	}
	if time.Since(m.LastActive()) > time.Second {
		t.Fatal("activity not recorded")
	}
	// Awake disarms without waking.
	m.Sleep(func() { woke.Add(1) })
	m.Awake()
	m.touch()
	time.Sleep(20 * time.Millisecond)
	if n := woke.Load(); n != 1 {
		t.Fatalf("woke after Awake: %d", n)
	}
}
