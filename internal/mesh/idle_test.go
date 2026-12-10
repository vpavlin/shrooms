package mesh

import (
	"io"
	"log/slog"
	"testing"
)

// ADR-092: idle turns the per-peer keepalive off, and waking turns it back on.
func TestIdleKeepalive(t *testing.T) {
	m := &Mesh{log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		resync: make(chan struct{}, 1), reannounce: make(chan struct{}, 1)}
	if m.keepalive() != Keepalive {
		t.Fatalf("awake keepalive %d", m.keepalive())
	}
	m.SetIdle(true)
	if m.keepalive() != 0 || !m.Idle() {
		t.Fatalf("idle keepalive %d", m.keepalive())
	}
	if len(m.resync) != 1 {
		t.Fatal("going idle did not ask for a resync")
	}
	<-m.resync
	m.SetIdle(false)
	if m.keepalive() != Keepalive {
		t.Fatal("waking did not restore the keepalive")
	}
	if len(m.resync) != 1 || len(m.reannounce) != 1 {
		t.Fatal("waking must resync and announce")
	}
}
