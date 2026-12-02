//go:build legacy

package waku

import "errors"

// RLN is the v0.41 binding's RLN handler (rln_ld040.go). The July library has
// no RLN plugin, so the legacy build, which only the phone uses, cannot take
// one.
type RLN interface {
	MembershipState() string
	EpochQuota(ts uint64) string
	GenerateProof(signalHex string, ts uint64) string
	ValidateProof(signalHex string, ts uint64, proofJSON string) string
}

// InstallRLN always fails on the legacy library.
func InstallRLN(RLN) error {
	return errors.New("rln: the legacy delivery library has no RLN plugin")
}
