package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/vpavlin/shrooms/internal/rln"
)

// A healthy RLN is one quiet line; a failure newer than the last proof is
// called out, because it is what stops Edge peers seeing this node.
func TestPrintRLN(t *testing.T) {
	now := time.Unix(1764670000, 0)
	left := int64(80)
	var b bytes.Buffer
	printRLN(&b, &rln.Stats{State: "active", LeafIndex: 4, RateLimit: 100, Remaining: &left, Proofs: 3, LastProof: now.Add(-12 * time.Second)}, now)
	if got := b.String(); !strings.Contains(got, "rln: active (leaf 4, rate 100), 80 left this epoch, last proof 12s ago") || strings.Contains(got, "!!") {
		t.Errorf("healthy: %q", got)
	}
	b.Reset()
	printRLN(&b, &rln.Stats{State: "active", Proofs: 3, LastProof: now.Add(-time.Hour), Failures: 7, LastError: "generate_proof: logosctl: MODULE_NOT_LOADED", LastFail: now.Add(-time.Minute)}, now)
	if got := b.String(); !strings.Contains(got, "!! rln: generate_proof: logosctl: MODULE_NOT_LOADED (1m0s ago, 7 failures since start)") {
		t.Errorf("failing: %q", got)
	}
	b.Reset()
	printRLN(&b, nil, now)
	if b.Len() != 0 {
		t.Errorf("RLN off printed %q", b.String())
	}
}
