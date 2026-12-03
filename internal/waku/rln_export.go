//go:build !legacy

package waku

// The RLN plugin's //export'd callbacks. cgo forbids C definitions in the
// preamble of a file with //export, so the trampolines are in rln_ld040.go.

/*
#include <stdint.h>
*/
import "C"

// Each copies its borrowed strings before returning, as the plugin header
// requires, and answers on a goroutine.

//export goRlnMembershipState
func goRlnMembershipState(req C.uint64_t) {
	answer(uint64(req), func(r RLN) string { return r.MembershipState() })
}

//export goRlnEpochQuota
func goRlnEpochQuota(req C.uint64_t, ts C.uint64_t) {
	t := uint64(ts)
	answer(uint64(req), func(r RLN) string { return r.EpochQuota(t) })
}

//export goRlnGenerateProof
func goRlnGenerateProof(req C.uint64_t, signal *C.char, ts C.uint64_t) {
	s, t := C.GoString(signal), uint64(ts)
	answer(uint64(req), func(r RLN) string { return r.GenerateProof(s, t) })
}

//export goRlnValidateProof
func goRlnValidateProof(req C.uint64_t, signal *C.char, ts C.uint64_t, proof *C.char) {
	s, t, p := C.GoString(signal), uint64(ts), C.GoString(proof)
	answer(uint64(req), func(r RLN) string { return r.ValidateProof(s, t, p) })
}
