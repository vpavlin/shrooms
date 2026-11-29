package state

import (
	"strings"
	"testing"
)

// logos.test's current fleet comes after what the operator configured, once
// each; another preset gets nothing added (ADR-085).
func TestEntryNodesFor(t *testing.T) {
	mine := "/dns4/my.node/tcp/60000/p2p/16Uiu2HAmMine"
	cur := presetEntryNodes["logos.test"][0]
	got := EntryNodesFor(Config{Preset: "logos.test", EntryNodes: []string{mine, cur}})
	if len(got) != 1+len(presetEntryNodes["logos.test"]) || got[0] != mine || got[1] != cur {
		t.Fatalf("configured first, the fleet once each: %v", got)
	}
	if got := EntryNodesFor(Config{Preset: "logos.dev", EntryNodes: []string{mine}}); len(got) != 1 {
		t.Errorf("another preset got the logos.test fleet: %v", got)
	}
	if got := EntryNodesFor(Config{Preset: DefaultPreset}); len(got) != 12 {
		t.Errorf("the default preset has %d current entry nodes, want 12", len(got))
	}
	// The rotation that made this: none of the old IDs may come back.
	for _, e := range EntryNodesFor(Config{Preset: "logos.test"}) {
		if strings.Contains(e, "16Uiu2HAmQ9X2xDfPG3uL77V9piYDhjq14JhKCtcmNYsTMKNqrKCj") {
			t.Errorf("a key rotated out on 2026-11-27 is back: %s", e)
		}
	}
}
