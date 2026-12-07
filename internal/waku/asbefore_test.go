//go:build !legacy

package waku

import "testing"

// An Edge node comes up as it did on v0.38.1: no discv5 DHT and no rendezvous,
// which v0.41 would otherwise turn on from its kernel defaults. A phone running
// discv5 kept its radio awake all day (2026-12-07).
func TestEdgeNodeRunsNoDiscv5OrRendezvous(t *testing.T) {
	for _, mode := range []string{"Edge", "edge"} {
		got := asBefore(Config{"mode": mode})
		if got["maxConnections"] != edgeMaxConnections {
			t.Errorf("mode %s: maxConnections=%v, want %d", mode, got["maxConnections"], edgeMaxConnections)
		}
		if got["discv5Discovery"] != false || got["rendezvous"] != false {
			t.Errorf("mode %s: discv5Discovery=%v rendezvous=%v, want both false", mode, got["discv5Discovery"], got["rendezvous"])
		}
	}
}

// A Core node keeps the library's choice: discovery is part of serving the fleet.
func TestCoreNodeKeepsDiscovery(t *testing.T) {
	got := asBefore(Config{"mode": "Core"})
	if _, set := got["discv5Discovery"]; set {
		t.Errorf("Core got discv5Discovery=%v; it should be left to the library", got["discv5Discovery"])
	}
	if _, set := got["maxConnections"]; set {
		t.Errorf("Core got maxConnections=%v; it should be left to the library", got["maxConnections"])
	}
	if _, set := got["rendezvous"]; set {
		t.Errorf("Core got rendezvous=%v; it should be left to the library", got["rendezvous"])
	}
}

// What a caller says wins, for Edge as for the other defaults here.
func TestAsBeforeKeepsExplicitChoices(t *testing.T) {
	got := asBefore(Config{"mode": "Edge", "discv5Discovery": true, "tcpPort": 60000})
	if got["discv5Discovery"] != true || got["tcpPort"] != 60000 {
		t.Errorf("explicit settings overridden: %v", got)
	}
}
