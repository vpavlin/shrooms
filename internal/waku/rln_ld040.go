//go:build !legacy

package waku

/*
#include <stdint.h>
#include <stdlib.h>
#include "liblogosdelivery_rln.h"

// Defined in rln_export.go via //export.
extern void goRlnMembershipState(uint64_t req);
extern void goRlnEpochQuota(uint64_t req, uint64_t ts);
extern void goRlnGenerateProof(uint64_t req, char *signal, uint64_t ts);
extern void goRlnValidateProof(uint64_t req, char *signal, uint64_t ts, char *proof);

// The plugin's callbacks, with the user data dropped: there is one plugin per
// process, so the Go side keeps its handler in a package variable instead.
static void rln_state(uint64_t req, void *ud) { goRlnMembershipState(req); }
static void rln_quota(uint64_t req, uint64_t ts, void *ud) { goRlnEpochQuota(req, ts); }
static void rln_generate(uint64_t req, const char *signal, uint64_t ts, void *ud) {
    goRlnGenerateProof(req, (char *)signal, ts);
}
static void rln_validate(uint64_t req, const char *signal, uint64_t ts, const char *proof, void *ud) {
    goRlnValidateProof(req, (char *)signal, ts, (char *)proof);
}

// Static, because the library keeps the pointer for as long as the plugin is
// installed.
static const LogosDeliveryRlnPlugin rln_plugin = { rln_state, rln_quota, rln_generate, rln_validate };

static int rln_install(void) { return logosdelivery_rln_set_plugin(&rln_plugin, NULL); }
static int rln_respond(uint64_t req, const char *result) { return logosdelivery_rln_response(req, result); }
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

// RLN answers the delivery library's RLN questions (ADR-086). Each method
// returns the reply in rln_module's wire dialect (internal/rln); it may block,
// since it runs on a goroutine of its own, never on the library's thread.
type RLN interface {
	MembershipState() string
	EpochQuota(ts uint64) string
	GenerateProof(signalHex string, ts uint64) string
	ValidateProof(signalHex string, ts uint64, proofJSON string) string
}

var rlnHandler atomic.Pointer[RLN]

// InstallRLN gives the library its RLN plugin, which is what turns RLN on: the
// node's messages then carry proofs from r, and with validation on it checks
// others' with r. It must come before New, and only once per process.
func InstallRLN(r RLN) error {
	if r == nil {
		return errors.New("rln: no handler")
	}
	if !rlnHandler.CompareAndSwap(nil, &r) {
		return errors.New("rln: already installed")
	}
	if rc := C.rln_install(); rc != 0 {
		rlnHandler.Store(nil)
		return fmt.Errorf("rln: logosdelivery_rln_set_plugin returned %d", int(rc))
	}
	return nil
}

type rlnReply struct {
	req   uint64
	reply string
}

var (
	rlnReplies     = make(chan rlnReply, 64)
	rlnRepliesOnce sync.Once
)

// respondFromOneThread hands every reply to the library from one OS thread.
// Called from goroutines, which run on whichever thread is free, the daemon
// died with SIGSEGV in the library's rawAlloc within a second of its first
// reply, every start (scribe, 2026-12-02); logos-delivery-module replies from
// its own worker threads, and nothing it does says how many.
func respondFromOneThread() {
	go func() {
		runtime.LockOSThread()
		for r := range rlnReplies {
			cs := C.CString(r.reply)
			C.rln_respond(C.uint64_t(r.req), cs)
			C.free(unsafe.Pointer(cs))
		}
	}()
}

// answer runs one question off the library's thread and hands the reply back.
// A request always gets a reply: the library holds it open until one comes.
func answer(req uint64, ask func(RLN) string) {
	rlnRepliesOnce.Do(respondFromOneThread)
	h := rlnHandler.Load()
	go func() {
		reply := `{"success":false,"value":null,"error":"{\"class\":\"permanent\",\"kind\":\"rln_not_installed\",\"message\":\"no RLN handler\"}"}`
		if h != nil {
			reply = ask(*h)
		}
		rlnReplies <- rlnReply{req, reply}
	}()
}
