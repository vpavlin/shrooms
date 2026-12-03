// Package rln answers the RLN questions of the delivery library's plugin
// (liblogosdelivery_rln.h) for the daemon, through a helper on the host
// (ADR-086, stage 2).
//
// The proofs come from Basecamp's rln_module, which is a Logos Core module: it
// runs in a logosctl session beside the daemon, not inside it, and owns the
// membership, the keystore and the registry. The daemon runs in a container,
// so it cannot drive that session itself; the helper does, on the host, as the
// user who owns it, and the daemon asks the helper over loopback TCP. (The
// container shares the host's network, and /run/shrooms, the one host
// directory it mounts, belongs to root, so a socket there is out of reach of
// a helper running as a user.)
//
// Every reply is in rln_module's own wire dialect and is forwarded verbatim,
// as logos-delivery-module's RlnBridge does: membership state is the module's
// compact JSON, with failures in band as {"error":{class,kind,message}}; the
// other three are its result envelope {"success","value","error"}, whose
// error is the typed object JSON-encoded into a string.
package rln

import (
	"encoding/json"
)

// The operations, as the helper's wire names them.
const (
	OpMembershipState = "membership_state"
	OpEpochQuota      = "epoch_quota"
	OpGenerateProof   = "generate_proof"
	OpValidateProof   = "validate_proof"
)

// Request is one line from the daemon to the helper.
type Request struct {
	Op        string `json:"op"`
	Signal    string `json:"signal,omitempty"`    // hex
	Timestamp uint64 `json:"timestamp,omitempty"` // Unix seconds
	Proof     string `json:"proof,omitempty"`     // the proof JSON, as the library gave it
}

// Response is the helper's one line back: the reply the library gets, or why
// there is none.
type Response struct {
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// The error classes the plugin header names. The library retries not_ready
// and transient; permanent ends the request.
const (
	classNotReady  = "not_ready"
	classTransient = "transient"
	classPermanent = "permanent"
)

// failure is a reply that carries no answer, shaped for op: membership state
// takes the error in band, the others in the result envelope, JSON-encoded.
func failure(op, class, kind, msg string) string {
	obj := map[string]string{"class": class, "kind": kind, "message": msg}
	if op == OpMembershipState {
		b, _ := json.Marshal(map[string]any{"error": obj})
		return string(b)
	}
	inner, _ := json.Marshal(obj)
	b, _ := json.Marshal(map[string]any{"success": false, "value": nil, "error": string(inner)})
	return string(b)
}
