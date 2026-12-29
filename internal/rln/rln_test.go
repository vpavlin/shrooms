package rln

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What logosctl 0.4.0 printed on jimmy-crib, 2026-12-02.
const (
	outQuota = `{"method":"get_epoch_quota","module":"rln_module","result":{"error":null,"success":true,"value":{"epoch_index":2993684,"rate_limit":100,"remaining":100}},"status":"ok"}`
	outState = `{"method":"get_membership_state","module":"rln_module","result":"{\"registry_id\":\"logos:testnet:e722\",\"state\":\"active\"}","status":"ok"}`
	outNoDae = `{"code":"NO_DAEMON","message":"No daemon running","status":"error"}`
)

func TestReplyFrom(t *testing.T) {
	got, err := replyFrom(OpEpochQuota, []byte(outQuota), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"error":null,"success":true,"value":{"epoch_index":2993684,"rate_limit":100,"remaining":100}}`; got != want {
		t.Errorf("envelope:\n got %s\nwant %s", got, want)
	}

	got, err = replyFrom(OpMembershipState, []byte(outState), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"registry_id":"logos:testnet:e722","state":"active"}`; got != want {
		t.Errorf("state:\n got %s\nwant %s", got, want)
	}

	if _, err := replyFrom(OpEpochQuota, []byte(outNoDae), errors.New("exit status 4"), ""); err == nil {
		t.Error("a session with no daemon must be an error, not a reply")
	}
	if _, err := replyFrom(OpEpochQuota, nil, errors.New("exit status 127"), "not found\n"); err == nil {
		t.Error("no output must be an error")
	}
}

// The library reads an envelope's error as a JSON-encoded object, and the
// membership state's in band; a failure has to arrive in the right one.
func TestFailureShapes(t *testing.T) {
	var env struct {
		Success bool    `json:"success"`
		Value   any     `json:"value"`
		Error   *string `json:"error"`
	}
	if err := json.Unmarshal([]byte(failure(OpGenerateProof, classTransient, "k", "m")), &env); err != nil {
		t.Fatal(err)
	}
	if env.Success || env.Error == nil {
		t.Fatalf("envelope failure: %+v", env)
	}
	var obj map[string]string
	if err := json.Unmarshal([]byte(*env.Error), &obj); err != nil || obj["class"] != "transient" {
		t.Errorf("envelope error is not a JSON-encoded object: %q (%v)", *env.Error, err)
	}

	var st struct {
		Error map[string]string `json:"error"`
	}
	if err := json.Unmarshal([]byte(failure(OpMembershipState, classNotReady, "k", "m")), &st); err != nil {
		t.Fatal(err)
	}
	if st.Error["class"] != "not_ready" {
		t.Errorf("membership state failure: %+v", st)
	}
}

type fakeBackend struct{ got chan Request }

func (f fakeBackend) Answer(_ context.Context, req Request) (string, error) {
	f.got <- req
	if req.Op == OpValidateProof {
		return "", errors.New("module not loaded")
	}
	return `{"error":null,"success":true,"value":{"remaining":99}}`, nil
}

func TestClientAndHelper(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	f := fakeBackend{got: make(chan Request, 4)}
	go Serve(ln, f, slog.New(slog.NewTextHandler(io.Discard, nil)))

	c := NewClient(ln.Addr().String())
	if got := c.EpochQuota(1764670000); got != `{"error":null,"success":true,"value":{"remaining":99}}` {
		t.Errorf("quota: %s", got)
	}
	if r := <-f.got; r.Op != OpEpochQuota || r.Timestamp != 1764670000 {
		t.Errorf("helper got %+v", r)
	}

	// A backend failure reaches the library as transient, in the envelope.
	got := c.ValidateProof("0102", 1764670000, `{"proof":"x"}`)
	if r := <-f.got; r.Proof != `{"proof":"x"}` || r.Signal != "0102" {
		t.Errorf("helper got %+v", r)
	}
	var env struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(got), &env); err != nil || env.Success || env.Error == "" {
		t.Errorf("backend failure: %s (%v)", got, err)
	}
}

func TestClientWithoutHelper(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	c := &Client{Addr: addr, Timeout: time.Second}
	var st struct {
		Error map[string]string `json:"error"`
	}
	if err := json.Unmarshal([]byte(c.MembershipState()), &st); err != nil || st.Error["class"] != "transient" {
		t.Errorf("no helper: %+v (%v)", st, err)
	}
}

// A session that lost rln_module (a reboot) is brought back by the up script,
// and the request that found it missing is answered, not failed.
func TestHealsALostModule(t *testing.T) {
	dir := t.TempDir()
	up := filepath.Join(dir, "up.sh")
	fake := filepath.Join(dir, "logosctl")
	loaded := filepath.Join(dir, "loaded")
	if err := os.WriteFile(up, []byte("#!/bin/sh\ntouch "+loaded+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
if [ -e `+loaded+` ]; then
  echo '`+outQuota+`'
else
  echo '{"code":"MODULE_NOT_LOADED","message":"Module rln_module is not loaded","status":"error"}'
fi
`), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &Logosctl{Bin: fake, SessionDir: dir, Registry: "r", Identifier: "i", UpScript: up}
	got, err := l.Answer(context.Background(), Request{Op: OpEpochQuota, Timestamp: 1})
	if err != nil {
		t.Fatalf("not healed: %v", err)
	}
	if !strings.Contains(got, `"remaining":100`) {
		t.Errorf("reply after healing: %s", got)
	}

	// Without an up script it stays an error, which the client reports as
	// transient.
	os.Remove(loaded)
	l2 := &Logosctl{Bin: fake, SessionDir: dir, Registry: "r", Identifier: "i"}
	if _, err := l2.Answer(context.Background(), Request{Op: OpEpochQuota, Timestamp: 1}); err == nil {
		t.Error("a missing module must be an error without an up script")
	}
}

// Status reads RLN from the replies the library got.
func TestStatsFollowReplies(t *testing.T) {
	var tr tracker
	now := time.Unix(1764670000, 0)
	tr.observe(OpMembershipState, `{"state":"active","leaf_index":4,"rate_limit":100}`, now)
	tr.observe(OpEpochQuota, `{"error":null,"success":true,"value":{"epoch_index":9,"rate_limit":100,"remaining":80}}`, now)
	tr.observe(OpGenerateProof, `{"error":null,"success":true,"value":{"proof_canonical":"ab"}}`, now)
	s := tr.snapshot()
	if s.State != "active" || s.LeafIndex != 4 || s.RateLimit != 100 || s.Remaining == nil || *s.Remaining != 80 || s.Proofs != 1 || !s.LastProof.Equal(now) {
		t.Errorf("after good replies: %+v", s)
	}
	later := now.Add(time.Minute)
	tr.observe(OpGenerateProof, failure(OpGenerateProof, classTransient, "rln_helper", "logosctl: MODULE_NOT_LOADED: gone"), later)
	s = tr.snapshot()
	if s.Failures != 1 || !s.LastFail.Equal(later) || !strings.Contains(s.LastError, "MODULE_NOT_LOADED") {
		t.Errorf("after a failure: %+v", s)
	}
}
