package rln

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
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
