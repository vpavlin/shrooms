package relaydisco

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Session calls libp2p_module in one Logos Core session through logosctl, as
// the RLN helper calls rln_module (ADR-089).
type Session struct {
	Bin string // the logosctl binary
	Dir string // LOGOSCTL_CONFIG_DIR of the session
}

// ErrNoDaemon means the session's daemon is not there to answer: the caller
// should start it again rather than retry the call.
var ErrNoDaemon = errors.New("logos core session is not running")

// moduleResult is libp2p_module's answer inside logosctl's reply.
type moduleResult struct {
	Success bool            `json:"success"`
	Value   json.RawMessage `json:"value"`
	Error   *string         `json:"error"`
}

// Call runs one method and returns its value.
//
// Every argument is passed as given; callers add the str:/json: prefixes,
// because logosctl turns anything numeric-looking into an integer otherwise
// (found 2026-12-02 with rln_module), which is right only where the method
// takes an integer.
func (s *Session) Call(ctx context.Context, method string, args ...string) (json.RawMessage, error) {
	argv := append([]string{"-j", "call", "libp2p_module", method}, args...)
	cmd := exec.CommandContext(ctx, s.Bin, argv...)
	cmd.Env = append(os.Environ(), "LOGOSCTL_CONFIG_DIR="+s.Dir)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	runErr := cmd.Run()
	return resultFrom(method, out.Bytes(), runErr, stderr.String())
}

func resultFrom(method string, out []byte, runErr error, stderr string) (json.RawMessage, error) {
	var r struct {
		Status  string          `json:"status"`
		Result  json.RawMessage `json:"result"`
		Code    string          `json:"code"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &r); err != nil {
		if runErr != nil {
			return nil, fmt.Errorf("%s: logosctl: %v: %s", method, runErr, firstLine(stderr))
		}
		return nil, fmt.Errorf("%s: logosctl printed no reply: %v", method, err)
	}
	if r.Status != "ok" {
		err := fmt.Errorf("%s: logosctl: %s: %s", method, r.Code, r.Message)
		if r.Code == "NO_DAEMON" || r.Code == "MODULE_NOT_LOADED" {
			err = fmt.Errorf("%w: %v", ErrNoDaemon, err)
		}
		return nil, err
	}
	// A few methods (version) answer with a bare value, not the result object.
	var probe map[string]json.RawMessage
	if json.Unmarshal(r.Result, &probe) != nil || probe["success"] == nil {
		return r.Result, nil
	}
	var m moduleResult
	if err := json.Unmarshal(r.Result, &m); err != nil {
		return nil, fmt.Errorf("%s: %v", method, err)
	}
	if !m.Success {
		msg := "failed with no error"
		if m.Error != nil && *m.Error != "" {
			msg = *m.Error
		}
		return nil, fmt.Errorf("%s: %s", method, msg)
	}
	return m.Value, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Str and JSON are logosctl's argument forms.
func Str(s string) string { return "str:" + s }

func JSON(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return "json:" + string(b), nil
}

// PeerID is the session's libp2p peer id.
func (s *Session) PeerID(ctx context.Context) (string, error) {
	v, err := s.Call(ctx, "peerInfo")
	if err != nil {
		return "", err
	}
	var info struct {
		PeerID string `json:"peerId"`
	}
	if err := json.Unmarshal(v, &info); err != nil || info.PeerID == "" {
		return "", fmt.Errorf("peerInfo: no peer id in %s", v)
	}
	return info.PeerID, nil
}

// CreateRecord signs a record carrying one relay endpoint and its service
// data. seq must grow every time a node makes a new record, or registrars
// keep the old one.
func (s *Session) CreateRecord(ctx context.Context, addr string, data []byte, seq uint64) (string, error) {
	addrs, err := JSON([]string{addr})
	if err != nil {
		return "", err
	}
	// Bytes go as {"_bytes": base64url}, which the module hands to the record
	// byte for byte.
	services, err := JSON(map[string]map[string]string{
		ServiceID: {"_bytes": base64.RawURLEncoding.EncodeToString(data)},
	})
	if err != nil {
		return "", err
	}
	// The sequence number is the one argument passed bare: createXpr takes it as
	// an integer, and given str: it fails with no error (2026-12-03).
	v, err := s.Call(ctx, "createXpr", addrs, services, strconv.FormatUint(seq, 10))
	if err != nil {
		return "", err
	}
	var rec string
	if err := json.Unmarshal(v, &rec); err != nil || rec == "" {
		return "", fmt.Errorf("createXpr: no record in %s", v)
	}
	return rec, nil
}

// Advertise registers a record under ServiceID.
func (s *Session) Advertise(ctx context.Context, data []byte, record string) error {
	_, err := s.Call(ctx, "discoStartAdvertising", Str(ServiceID), Str(string(data)), Str(record))
	return err
}

// Found is one relay a lookup returned.
type Found struct {
	PeerID string
	Addrs  []string
	Data   []byte
}

// Lookup asks the DHT for relays. A lookup that times out is an error, not
// an empty answer: for a service with few advertisers most of them do
// (logos-libp2p-module#136), and the caller retries.
func (s *Session) Lookup(ctx context.Context) ([]Found, error) {
	v, err := s.Call(ctx, "discoLookup", Str(ServiceID), Str(""))
	if err != nil {
		return nil, err
	}
	var records []string
	if err := json.Unmarshal(v, &records); err != nil {
		// Some builds hand the array back as a JSON string.
		var inner string
		if json.Unmarshal(v, &inner) != nil || json.Unmarshal([]byte(inner), &records) != nil {
			return nil, fmt.Errorf("discoLookup: unexpected value %s", v)
		}
	}
	var found []Found
	for _, rec := range records {
		f, err := s.decode(ctx, rec)
		if err != nil {
			continue
		}
		found = append(found, f)
	}
	return found, nil
}

func (s *Session) decode(ctx context.Context, record string) (Found, error) {
	v, err := s.Call(ctx, "decodeXpr", Str(record))
	if err != nil {
		return Found{}, err
	}
	return parseDecoded(v)
}

func parseDecoded(v json.RawMessage) (Found, error) {
	var inner string
	if json.Unmarshal(v, &inner) == nil {
		v = json.RawMessage(inner)
	}
	var d struct {
		PeerID   string   `json:"peerId"`
		Addrs    []string `json:"addrs"`
		Services []struct {
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		} `json:"services"`
	}
	if err := json.Unmarshal(v, &d); err != nil {
		return Found{}, fmt.Errorf("decodeXpr: %v", err)
	}
	f := Found{PeerID: d.PeerID, Addrs: d.Addrs}
	for _, svc := range d.Services {
		if svc.ID == ServiceID {
			f.Data = decodeBytes(svc.Data)
		}
	}
	return f, nil
}

// decodeBytes reads service data in whichever form the module prints it:
// {"_bytes": base64url}, a base64 string, or plain text.
func decodeBytes(raw json.RawMessage) []byte {
	var wrapped struct {
		B string `json:"_bytes"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.B != "" {
		if b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(wrapped.B, "=")); err == nil {
			return b
		}
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			return b
		}
		return []byte(s)
	}
	return nil
}
