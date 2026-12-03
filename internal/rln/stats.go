package rln

import (
	"encoding/json"
	"sync"
	"time"
)

// Stats is what the daemon can tell about its RLN from the replies it passed
// to the library, for `shrooms status`. It exists because RLN fails quietly:
// on 2026-12-03 the session lost rln_module at a reboot, every proof failed
// for hours, and the first sign was a phone that could no longer see the
// machine.
type Stats struct {
	State     string    `json:"state,omitempty"` // active, grace_period, pending, unknown, ...
	LeafIndex int64     `json:"leaf_index,omitempty"`
	RateLimit int64     `json:"rate_limit,omitempty"`
	Remaining *int64    `json:"remaining,omitempty"` // proofs left in the epoch, at the last quota reply
	Proofs    int64     `json:"proofs"`              // proofs generated since the daemon started
	LastProof time.Time `json:"last_proof,omitzero"`
	Failures  int64     `json:"failures"`
	LastError string    `json:"last_error,omitempty"`
	LastFail  time.Time `json:"last_failure,omitzero"`
}

type tracker struct {
	mu sync.Mutex
	s  Stats
}

func (t *tracker) snapshot() Stats {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.s
	if s.Remaining != nil {
		v := *s.Remaining
		s.Remaining = &v
	}
	return s
}

// observe reads one reply as it goes back to the library.
func (t *tracker) observe(op, reply string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if op == OpMembershipState {
		var r struct {
			State     string                    `json:"state"`
			LeafIndex int64                     `json:"leaf_index"`
			RateLimit int64                     `json:"rate_limit"`
			Error     *struct{ Message string } `json:"error"`
		}
		if json.Unmarshal([]byte(reply), &r) != nil {
			return
		}
		if r.Error != nil {
			t.fail(r.Error.Message, now)
			return
		}
		t.s.State, t.s.LeafIndex, t.s.RateLimit = r.State, r.LeafIndex, r.RateLimit
		return
	}
	var env struct {
		Success bool            `json:"success"`
		Value   json.RawMessage `json:"value"`
		Error   *string         `json:"error"`
	}
	if json.Unmarshal([]byte(reply), &env) != nil {
		return
	}
	if !env.Success {
		msg := "failed"
		if env.Error != nil {
			var e struct{ Message string }
			if json.Unmarshal([]byte(*env.Error), &e) == nil && e.Message != "" {
				msg = e.Message
			} else {
				msg = *env.Error
			}
		}
		t.fail(op+": "+msg, now)
		return
	}
	switch op {
	case OpGenerateProof:
		t.s.Proofs++
		t.s.LastProof = now
	case OpEpochQuota:
		var q struct {
			Remaining int64 `json:"remaining"`
			RateLimit int64 `json:"rate_limit"`
		}
		if json.Unmarshal(env.Value, &q) == nil {
			t.s.Remaining = &q.Remaining
			if q.RateLimit != 0 {
				t.s.RateLimit = q.RateLimit
			}
		}
	}
}

func (t *tracker) fail(msg string, now time.Time) {
	t.s.Failures++
	t.s.LastError = msg
	t.s.LastFail = now
}
