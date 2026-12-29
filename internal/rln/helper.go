package rln

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// Backend turns one request into the reply the library gets.
type Backend interface {
	Answer(ctx context.Context, req Request) (string, error)
}

// Serve answers requests on ln, one per connection, until ln is closed.
func Serve(ln net.Listener, b Backend, log *slog.Logger) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go serveOne(conn, b, log)
	}
}

func serveOne(conn net.Conn, b Backend, log *slog.Logger) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return
	}
	var req Request
	var resp Response
	if err := json.Unmarshal(line, &req); err != nil {
		resp.Error = "bad request: " + err.Error()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		start := time.Now()
		resp.Result, err = b.Answer(ctx, req)
		cancel()
		if err != nil {
			resp.Error = err.Error()
			log.Warn("rln request failed", "op", req.Op, "err", err)
		} else {
			log.Debug("rln request", "op", req.Op, "took", time.Since(start))
		}
	}
	_ = json.NewEncoder(conn).Encode(resp)
}

// Logosctl answers through `logosctl call rln_module …` in one session: the
// one where rln_module runs with its keystore unlocked and its registry
// started.
type Logosctl struct {
	Bin        string // the logosctl binary
	SessionDir string // LOGOSCTL_CONFIG_DIR of the session
	Registry   string // CAIP-10, logos:<network>:<config account>
	Identifier string // the application scope, 64 hex
	// UpScript, when set, brings the session's RLN back: loads the modules,
	// unlocks the keystore, starts rln_module. It runs when a call finds no
	// session or no rln_module, then the call is tried once more. A session
	// loads no module by itself, so after a reboot (scribe, 2026-12-03 03:30)
	// every request failed until someone loaded them by hand, and the
	// daemon's messages, held for proofs, stopped reaching Edge peers.
	UpScript string

	healMu   sync.Mutex
	lastHeal time.Time
}

// healEvery bounds how often UpScript runs: a session that stays broken gets
// one attempt per interval, not one per request.
const healEvery = 30 * time.Second

// sessionDown is a call that never reached rln_module.
type sessionDown struct{ code, msg string }

func (e *sessionDown) Error() string { return "logosctl: " + e.code + ": " + e.msg }

// Answer runs one call. Every argument is passed as str:…, because logosctl
// turns a numeric argument into an integer, and rln_module's methods take
// strings: given an integer, a call fails with success false and no error at
// all (found 2026-12-02, a timestamp and a hex signal of digits).
func (l *Logosctl) Answer(ctx context.Context, req Request) (string, error) {
	args := []string{"-j", "call", "rln_module"}
	ts := strconv.FormatUint(req.Timestamp, 10)
	switch req.Op {
	case OpMembershipState:
		args = append(args, "get_membership_state", str(l.Registry), str(l.Identifier))
	case OpEpochQuota:
		args = append(args, "get_epoch_quota", str(l.Registry), str(l.Identifier), str(ts))
	case OpGenerateProof:
		args = append(args, "generate_proof", str(l.Registry), str(l.Identifier), str(req.Signal), str(ts))
	case OpValidateProof:
		args = append(args, "validate_proof", str(l.Registry), str(l.Identifier), str(req.Signal), str(ts), str(req.Proof))
	default:
		return failure(req.Op, classPermanent, "rln_helper_op", "unknown op "+strconv.Quote(req.Op)), nil
	}
	reply, err := l.call(ctx, req.Op, args)
	var down *sessionDown
	if errors.As(err, &down) && l.heal(ctx) {
		reply, err = l.call(ctx, req.Op, args)
	}
	return reply, err
}

func (l *Logosctl) call(ctx context.Context, op string, args []string) (string, error) {
	cmd := exec.CommandContext(ctx, l.Bin, args...)
	cmd.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+l.SessionDir)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	runErr := cmd.Run()
	return replyFrom(op, out.Bytes(), runErr, stderr.String())
}

// heal runs UpScript, at most once per healEvery; true if it ran and
// succeeded, so the caller tries again.
func (l *Logosctl) heal(ctx context.Context) bool {
	if l.UpScript == "" {
		return false
	}
	l.healMu.Lock()
	defer l.healMu.Unlock()
	if time.Since(l.lastHeal) < healEvery {
		return false
	}
	l.lastHeal = time.Now()
	cmd := exec.CommandContext(ctx, l.UpScript)
	cmd.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+l.SessionDir)
	return cmd.Run() == nil
}

func str(s string) string { return "str:" + s }

// logosctlReply is what `logosctl -j call` prints.
type logosctlReply struct {
	Status  string          `json:"status"`
	Result  json.RawMessage `json:"result"`
	Code    string          `json:"code"`
	Message string          `json:"message"`
}

// replyFrom turns logosctl's output into the library's reply. A call that
// reached the module is the module's answer, whatever it says; one that did
// not (no daemon, module not loaded, a timeout) is an error, which the
// client reports to the library as transient.
func replyFrom(op string, out []byte, runErr error, stderr string) (string, error) {
	var r logosctlReply
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		if runErr != nil {
			return "", fmt.Errorf("logosctl: %v: %s", runErr, firstLine(stderr))
		}
		return "", fmt.Errorf("logosctl printed no reply: %v", err)
	}
	if r.Status != "ok" {
		switch r.Code {
		case "NO_DAEMON", "MODULE_NOT_LOADED":
			return "", &sessionDown{r.Code, r.Message}
		}
		return "", fmt.Errorf("logosctl: %s: %s", r.Code, r.Message)
	}
	// Membership state is a string holding JSON; the envelope methods come
	// back as the object itself.
	var s string
	if err := json.Unmarshal(r.Result, &s); err == nil {
		return s, nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, r.Result); err != nil {
		return "", fmt.Errorf("logosctl result: %v", err)
	}
	return buf.String(), nil
}

func firstLine(s string) string {
	if i := bytes.IndexByte([]byte(s), '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
